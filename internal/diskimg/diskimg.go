// Package diskimg stores whole virtual disks in a repository as fixed-size
// blocks (unchanged blocks are deduplicated, empty ones not stored) and
// writes them back. It is shared by the hypervisor integrations.
package diskimg

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/max-zit/backupzit/internal/repo"
)

// BlockSize is the historical default and maximum VM block size.
// New images use the session setting; readers use the image metadata.
const BlockSize = 1 << 20

var zeroBlock = make([]byte, BlockSize)

// Store reads a disk of the given size and saves it as a DiskImage with one
// whole-disk partition. All-zero blocks are recorded as null IDs.
func Store(ctx context.Context, r *repo.Repository, f io.ReaderAt, size uint64, number int, model, source string, progress func(uint64)) (repo.DiskImage, error) {
	img, err := StoreAreas(ctx, r, f, size, []Area{{Offset: 0, Length: size}}, nil, number, model, source, progress)
	if err == nil {
		img.Partitions[0].Method = "full"
	}
	return img, err
}

// Write writes a disk image saved by Store to w. Null blocks are skipped
// unless writeZeros is set (targets that may hold old data).
func Write(ctx context.Context, r *repo.Repository, img *repo.DiskImage, w io.WriterAt, writeZeros bool, progress func(uint64)) error {
	if len(img.Partitions) != 1 {
		return errors.New("not a whole-disk image")
	}
	if progress == nil {
		progress = func(uint64) {}
	}
	p := &img.Partitions[0]
	ids, err := r.LoadBlockMap(ctx, p)
	if err != nil {
		return err
	}
	ra := r.ReadAhead(ctx, ids, func(i int) bool { return !ids[i].IsNull() })
	defer ra.Close()
	rw := newRunWriter(w)
	for i, id := range ids {
		if err := ctx.Err(); err != nil {
			return err
		}
		off := uint64(i) * uint64(p.BlockSize)
		n := min(uint64(p.BlockSize), p.Length-off)
		if id.IsNull() {
			if writeZeros {
				if err := rw.add(zeroBlock[:n], off); err != nil {
					return err
				}
			}
			progress(n)
			continue
		}
		b, err := ra.Get(i)
		if err != nil {
			return fmt.Errorf("block %d: %w", i, err)
		}
		if uint64(len(b)) != n {
			return fmt.Errorf("block %d has %d bytes, expected %d", i, len(b), n)
		}
		if err := rw.add(b, off); err != nil {
			return fmt.Errorf("write block %d: %w", i, err)
		}
		progress(n)
	}
	return rw.flush()
}

// coalesceBytes is the most a runWriter collects before it writes.
const coalesceBytes = 8 << 20

// runWriter joins consecutive blocks into one WriteAt: far fewer calls into
// the virtual disk driver than one per block. Blocks must be added in
// increasing offset order; a gap (a skipped block) flushes the run.
type runWriter struct {
	w    io.WriterAt
	buf  []byte
	off  uint64 // offset of buf[0]
	pend int
}

func newRunWriter(w io.WriterAt) *runWriter {
	return &runWriter{w: w, buf: make([]byte, coalesceBytes)}
}

func (rw *runWriter) add(b []byte, off uint64) error {
	if rw.pend > 0 && (rw.off+uint64(rw.pend) != off || rw.pend+len(b) > len(rw.buf)) { // #nosec G115 -- small
		if err := rw.flush(); err != nil {
			return err
		}
	}
	if len(b) >= len(rw.buf) { // too big to collect
		_, err := rw.w.WriteAt(b, int64(off)) // #nosec G115 -- disk offsets are below 2^63
		return err
	}
	if rw.pend == 0 {
		rw.off = off
	}
	rw.pend += copy(rw.buf[rw.pend:], b)
	return nil
}

func (rw *runWriter) flush() error {
	if rw.pend == 0 {
		return nil
	}
	n := rw.pend
	rw.pend = 0
	_, err := rw.w.WriteAt(rw.buf[:n], int64(rw.off)) // #nosec G115 -- disk offsets are below 2^63
	return err
}

// Area is a byte range of a disk.
type Area struct{ Offset, Length uint64 }

// StoreAreas saves a disk like Store but reads only the blocks that overlap
// areas (the allocated or changed regions reported by changed block
// tracking). Blocks outside the areas are taken from prev, the image of the
// same disk in an earlier backup, or are empty when prev is nil. It reads
// one run ahead; see StoreAreasOpt for sources that take several reads at
// once.
func StoreAreas(ctx context.Context, r *repo.Repository, f io.ReaderAt, size uint64, areas []Area, prev *repo.DiskImage,
	number int, model, source string, progress func(uint64)) (repo.DiskImage, error) {
	return StoreAreasOpt(ctx, r, f, size, areas, prev, number, model, source, Options{Progress: progress, Readers: 1})
}

// Options tune StoreAreasOpt.
type Options struct {
	// Progress is called with the bytes of each run once it is saved.
	Progress func(uint64)
	// Planned is called once, before the first read, with the bytes that
	// will be read: with changed block tracking far less than the disk.
	Planned func(uint64)
	// Readers is how many runs are read at once (<= 0: the session setting,
	// repo.Repository.DiskReaders). f.ReadAt must be safe for that many
	// calls at once.
	Readers int
	// Timing, if set, receives where the time went.
	Timing *Timing
	// Fallback, if set, is told when the earlier image cannot be used and
	// the whole disk is read: "block_size_changed" (the job's VM block
	// size differs from the earlier image's: nothing of it deduplicates
	// either, so the disk is stored anew) or "previous_block_map_unreadable".
	Fallback func(reason string)
}

// Timing tells where the time of a StoreAreasOpt call went, to see what
// held a backup up: the disk (ReadWait high), the processor (Hash) or
// compression and storage (Save high: the writer takes blocks only as fast
// as they are compressed and the packs uploaded).
type Timing struct {
	Readers int    // runs read at once
	Runs    int    // reads
	Bytes   uint64 // bytes read
	// Read is the time inside ReadAt, summed over the readers (it exceeds
	// the wall time when several reads overlap).
	Read time.Duration
	// ReadWait is how long the pipeline had nothing to do but wait for the
	// disk.
	ReadWait time.Duration
	// Hash is the zero check and hashing of the blocks read.
	Hash time.Duration
	// Save is the deduplication lookup and handing new blocks to the
	// compressing writer, including waiting for it.
	Save time.Duration
	// Total is the wall time of the call.
	Total time.Duration
}

// smallRunBlocks is the longest run that counts as scattered: such runs
// are read Readers at once into small buffers. Longer runs are sequential
// reads, where two at once are enough and their buffers are large.
const smallRunBlocks = 4

// StoreAreasOpt is StoreAreas with options. Runs of blocks are read by
// several goroutines at once and processed in disk order, so block
// boundaries, deduplication and the order of blobs in the packs are the
// same for every number of readers.
func StoreAreasOpt(ctx context.Context, r *repo.Repository, f io.ReaderAt, size uint64, areas []Area, prev *repo.DiskImage,
	number int, model, source string, opt Options) (repo.DiskImage, error) {
	began := time.Now()
	progress := opt.Progress
	if size == 0 {
		return repo.DiskImage{}, errors.New("disk is empty")
	}
	blockSize := uint64(r.VMBlockSizeKiB()) << 10 // #nosec G115 -- validated: 256, 512 or 1024 KiB
	// A changed-block map is only meaningful with its original block size.
	// Re-read the whole disk once when the job switches size, even if the
	// hypervisor supplied only dirty ranges. Never treat the rest as zeros.
	reblocked := false
	if prev != nil {
		// A grown disk (an expanded VHDX) keeps the earlier blocks; a shrunk
		// one does not fit.
		if prev.Size > size || len(prev.Partitions) != 1 {
			return repo.DiskImage{}, errors.New("the earlier backup of this disk has a different size")
		}
		if uint64(prev.Partitions[0].BlockSize) != blockSize {
			prev = nil
			areas = []Area{{Offset: 0, Length: size}}
			reblocked = true
			if opt.Fallback != nil {
				opt.Fallback("block_size_changed")
			}
		}
	}
	var old []repo.ID
	if prev != nil {
		var err error
		if old, err = r.LoadBlockMap(ctx, &prev.Partitions[0]); err != nil {
			// The earlier backup's block map is gone (a damaged pack that
			// repair took out of the index) or unreadable: read the whole
			// disk once instead of failing every later backup.
			prev = nil
			areas = []Area{{Offset: 0, Length: size}}
			reblocked = true
			if opt.Fallback != nil {
				opt.Fallback("previous_block_map_unreadable")
			}
		}
	}
	if progress == nil {
		progress = func(uint64) {}
	}
	img := repo.DiskImage{Number: number, Model: model, Size: size, SectorSize: 512, Style: "raw"}
	p := repo.PartitionImage{Number: 1, Offset: 0, Length: size, Included: true, Method: "changed-blocks", Source: source,
		BlockSize: uint32(blockSize), Blocks: (size + blockSize - 1) / blockSize} // #nosec G115 -- validated session setting is at most 1 MiB
	ids := make([]repo.ID, p.Blocks)
	read := make([]bool, p.Blocks)
	if prev != nil {
		copy(ids, old)
		img.Head = prev.Head
		// Blocks whose data is no longer in the repository (a damaged pack
		// that repair took out of the index) are read again, not reused:
		// otherwise every later backup would keep the lost data.
		idx := r.Index()
		for b, id := range ids {
			if !id.IsNull() && !idx.Reusable(repo.BlobHandle{Type: repo.DataBlob, ID: id}) {
				read[b] = true
			}
		}
		if !img.Head.IsNull() && !idx.Reusable(repo.BlobHandle{Type: repo.DataBlob, ID: img.Head}) {
			img.Head = repo.ID{}
		}
		// Everything from the block that held the earlier end (it may have
		// been short) onwards is read, whatever the areas say.
		for b := prev.Size / blockSize; prev.Size < size && b < p.Blocks; b++ {
			read[b] = true
		}
	} else {
		p.Method = "used-blocks"
		if reblocked {
			p.Method = "full"
		}
	}
	for _, a := range areas {
		if a.Length == 0 || a.Offset >= size {
			continue
		}
		end := min(a.Offset+min(a.Length, size-a.Offset), size)
		for b := a.Offset / blockSize; b*blockSize < end; b++ {
			read[b] = true
		}
	}
	// Keep Head as the first MiB, as in existing repositories, even when
	// the data map uses smaller blocks. Refresh it if any of that region
	// changes, not only when block zero changes.
	headSize := min(uint64(BlockSize), size)
	headBlocks := (headSize + blockSize - 1) / blockSize
	refreshHead := img.Head.IsNull()
	for b := uint64(0); b < headBlocks; b++ {
		refreshHead = refreshHead || read[b]
	}
	if refreshHead {
		for b := uint64(0); b < headBlocks; b++ {
			read[b] = true
		}
	}
	// Blocks are compressed in parallel; they reach the packs in disk order,
	// exactly as with sequential SaveBlob calls.
	bw, err := repo.NewBlobWriter(ctx, r, 0)
	if err != nil {
		return img, err
	}
	defer func() { _ = bw.Close() }()
	runSize := uint64(32) * blockSize
	type run struct{ i, j, n uint64 }
	var runs []run
	for i := uint64(0); i < p.Blocks; {
		if !read[i] {
			i++
			continue
		}
		// A run of consecutive blocks is read at once.
		j := i
		for j < p.Blocks && read[j] && (j-i+1)*blockSize <= runSize {
			j++
		}
		runs = append(runs, run{i, j, min(j*blockSize, size) - i*blockSize})
		i = j
	}
	var toRead uint64
	for _, rn := range runs {
		toRead += rn.n
	}
	if opt.Planned != nil {
		opt.Planned(toRead)
	}
	// Readers goroutines read the runs, each into a buffer of its own, and
	// the loop below takes them in disk order: the disk works on the next
	// runs while this one is checked for zeros and hashed (#71). Scattered
	// changes are many short runs far apart, where one read at a time left
	// the disk idle most of the time.
	readers := opt.Readers
	if readers <= 0 {
		readers = r.DiskReaders()
	}
	readers = max(1, min(readers, len(runs)))
	smallSize := smallRunBlocks * blockSize
	// Buffers are made when first used: a nil entry is a buffer not made yet.
	smallFree := make(chan []byte, readers+1)
	for range cap(smallFree) {
		smallFree <- nil
	}
	bigFree := make(chan []byte, min(readers, 2)+1)
	for range cap(bigFree) {
		bigFree <- nil
	}
	type filled struct {
		run
		buf  []byte
		free chan []byte // where buf returns to
		err  error
	}
	type job struct {
		run
		buf  []byte
		free chan []byte
		res  chan filled
	}
	var readNanos atomic.Int64
	rctx, stopReading := context.WithCancel(ctx)
	jobs := make(chan job)
	order := make(chan chan filled, readers) // results in disk order
	var rg sync.WaitGroup
	defer func() { // on every return the readers have stopped: the caller may close f
		stopReading()
		rg.Wait()
	}()
	rg.Add(1 + readers)
	go func() { // hands out the runs in disk order
		defer rg.Done()
		defer close(order)
		defer close(jobs)
		for _, rn := range runs {
			free, bufSize := bigFree, runSize
			if rn.n <= smallSize {
				free, bufSize = smallFree, smallSize
			}
			var buf []byte
			select {
			case buf = <-free:
			case <-rctx.Done():
				return
			}
			if buf == nil {
				buf = make([]byte, bufSize)
			}
			res := make(chan filled, 1)
			select {
			case jobs <- job{rn, buf, free, res}:
			case <-rctx.Done():
				return
			}
			select {
			case order <- res:
			case <-rctx.Done():
				return
			}
		}
	}()
	for range readers {
		go func() {
			defer rg.Done()
			for j := range jobs {
				if err := rctx.Err(); err != nil {
					j.res <- filled{j.run, j.buf, j.free, err}
					continue
				}
				rn, buf := j.run, j.buf
				start := rn.i * blockSize
				t := time.Now()
				got, err := f.ReadAt(buf[:rn.n], int64(start)) // #nosec G115 -- disk sizes are below 2^63
				readNanos.Add(int64(time.Since(t)))
				got = max(0, min(got, int(rn.n))) // #nosec G115 -- a run is 32 blocks
				switch {
				case got == int(rn.n): // #nosec G115 -- a run is 32 blocks
					err = nil
				case err == io.EOF && rn.j == p.Blocks:
					// The disk ends early: zeros, not bytes of an earlier run.
					// Only a plain io.EOF says so: a wrapped one is a connection
					// that was cut off.
					clear(buf[got:rn.n])
					err = nil
				default:
					if err == nil {
						err = io.ErrUnexpectedEOF
					}
					err = fmt.Errorf("read at %d: %w", start, err)
				}
				j.res <- filled{rn, buf, j.free, err} // never blocks: res holds one
			}
		}()
	}
	var readWait, hashTime, saveTime time.Duration
	if opt.Timing != nil {
		defer func() {
			*opt.Timing = Timing{Readers: readers, Runs: len(runs), Bytes: toRead, Read: time.Duration(readNanos.Load()),
				ReadWait: readWait, Hash: hashTime, Save: saveTime, Total: time.Since(began)}
		}()
	}
	for {
		t := time.Now()
		res, ok := <-order
		if !ok {
			break
		}
		fr := <-res
		readWait += time.Since(t)
		if fr.err != nil {
			return img, fr.err
		}
		if err := ctx.Err(); err != nil {
			return img, err
		}
		i, j, n, buf := fr.i, fr.j, fr.n, fr.buf
		if i == 0 && refreshHead {
			var err error
			if img.Head, _, err = bw.Save(ctx, repo.DataBlob, buf[:headSize]); err != nil {
				return img, err
			}
		}
		// The blocks of the run are checked for zeros and hashed on several
		// goroutines (one core hashed about 400 MB/s on a CPU without SHA
		// extensions, #71), then saved in disk order.
		blk := func(b uint64) []byte { return buf[(b-i)*blockSize : min((b-i+1)*blockSize, n)] }
		t = time.Now()
		hashed := make([]repo.ID, j-i) // null: a block of zeros
		var next atomic.Uint64
		next.Store(i)
		var wg sync.WaitGroup
		for w := uint64(0); w < min(uint64(bw.Workers()), j-i); w++ { // #nosec G115 -- Workers is at least 1
			wg.Add(1)
			go func() {
				defer wg.Done()
				for b := next.Add(1) - 1; b < j; b = next.Add(1) - 1 {
					if d := blk(b); !bytes.Equal(d, zeroBlock[:len(d)]) {
						hashed[b-i] = repo.Hash(d)
					}
				}
			}()
		}
		wg.Wait()
		hashTime += time.Since(t)
		t = time.Now()
		for b := i; b < j; b++ {
			if hashed[b-i].IsNull() {
				ids[b] = repo.ID{}
				continue
			}
			id, _, err := bw.SaveHashed(ctx, repo.DataBlob, hashed[b-i], blk(b))
			if err != nil {
				return img, err
			}
			ids[b] = id
		}
		saveTime += time.Since(t)
		progress(n)
		fr.free <- buf // SaveHashed copied what it keeps
	}
	if err := ctx.Err(); err != nil { // the reader stops early on a cancel
		return img, err
	}
	if err := bw.Close(); err != nil {
		return img, err
	}
	for i, id := range ids {
		if !id.IsNull() {
			p.StoredBytes += min(blockSize, size-uint64(i)*blockSize)
		}
	}
	p.StoredBytes = min(p.StoredBytes, size)
	if p.Maps, err = r.SaveBlockMap(ctx, ids); err != nil {
		return img, err
	}
	img.Partitions = []repo.PartitionImage{p}
	return img, nil
}

// Previous is the newest backup of a VM disk that recorded a change
// tracking position, for changed-block backups.
type Previous struct {
	Image    *repo.DiskImage
	ChangeID string
}

// PreviousDisks finds, per VM ID and disk key ("<id>/<key>", lower case),
// the newest backup of each disk of the platform's guests in r. Snapshot
// files that cannot be read are left out and named in skipped (0.71 S2):
// one garbage file in snapshots/ must not fail every VM backup of the
// repository. A disk whose newest backup is among them is compared with an
// older one (changes since then, a superset) or read whole.
func PreviousDisks(ctx context.Context, r *repo.Repository, platform string) (prev map[string]Previous, skipped []string, err error) {
	prev, _, skipped, err = PreviousDisksAndGuests(ctx, r, platform)
	return prev, skipped, err
}

// PreviousDisksAndGuests is PreviousDisks that also returns the newest
// backed up guest of the platform, by its ID in lower case.
func PreviousDisksAndGuests(ctx context.Context, r *repo.Repository, platform string) (prev map[string]Previous, guests map[string]repo.Guest, skipped []string, err error) {
	snaps, skipped, err := r.ListReadableSnapshots(ctx)
	if err != nil {
		return nil, nil, nil, err
	}
	out := map[string]Previous{}
	guests = map[string]repo.Guest{}
	for i := len(snaps) - 1; i >= 0; i-- { // newest first
		sn := snaps[i]
		for _, g := range sn.Guests {
			if g.Platform != platform {
				continue
			}
			if id := strings.ToLower(g.ID); id != "" {
				if _, seen := guests[id]; !seen {
					guests[id] = g
				}
			}
			for _, d := range g.Disks {
				k := PreviousKey(g.ID, d.Key)
				if _, seen := out[k]; seen || d.ChangeID == "" || d.Image < 0 || d.Image >= len(sn.Images) {
					continue
				}
				img := sn.Images[d.Image]
				out[k] = Previous{Image: &img, ChangeID: d.ChangeID}
			}
		}
	}
	return out, guests, skipped, nil
}

// PreviousKey is the key of PreviousDisks.
func PreviousKey(vmID, diskKey string) string { return strings.ToLower(vmID + "/" + diskKey) }

// WriteChanges updates a disk that holds image prev so that it holds img:
// only blocks whose content differs between the two are written (blocks
// that became empty are zeroed). Without a usable prev it writes every
// block, zeros included.
func WriteChanges(ctx context.Context, r *repo.Repository, img, prev *repo.DiskImage, w io.WriterAt, progress func(uint64)) (written uint64, err error) {
	if len(img.Partitions) != 1 {
		return 0, errors.New("not a whole-disk image")
	}
	if progress == nil {
		progress = func(uint64) {}
	}
	p := &img.Partitions[0]
	ids, err := r.LoadBlockMap(ctx, p)
	if err != nil {
		return 0, err
	}
	var old []repo.ID
	if prev != nil && len(prev.Partitions) == 1 && prev.Partitions[0].BlockSize == p.BlockSize {
		if old, err = r.LoadBlockMap(ctx, &prev.Partitions[0]); err != nil {
			old = nil // e.g. removed by retention: write everything
		}
	}
	ra := r.ReadAhead(ctx, ids, func(i int) bool { return !ids[i].IsNull() && !(i < len(old) && old[i] == ids[i]) })
	defer ra.Close()
	rw := newRunWriter(w)
	for i, id := range ids {
		if err := ctx.Err(); err != nil {
			return written, err
		}
		off := uint64(i) * uint64(p.BlockSize)
		n := min(uint64(p.BlockSize), p.Length-off)
		if i < len(old) && old[i] == id {
			progress(n)
			continue
		}
		var b []byte
		if id.IsNull() {
			b = zeroBlock[:n]
		} else {
			if b, err = ra.Get(i); err != nil {
				return written, fmt.Errorf("block %d: %w", i, err)
			}
			if uint64(len(b)) != n {
				return written, fmt.Errorf("block %d has %d bytes, expected %d", i, len(b), n)
			}
		}
		if err := rw.add(b, off); err != nil {
			return written, fmt.Errorf("write block %d: %w", i, err)
		}
		written += n
		progress(n)
	}
	if err := rw.flush(); err != nil {
		return written, err
	}
	return written, nil
}
