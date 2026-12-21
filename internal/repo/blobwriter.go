package repo

import (
	"context"
	"encoding/json"
	"errors"
	"runtime"
	"sync"
	"time"

	"github.com/klauspost/compress/zstd"
)

// DefaultWriteWorkers is the number of blobs a BlobWriter compresses at
// once when it is created with workers <= 0: the CPUs Go may use, at most 4,
// so that a backup leaves room for the machine it runs on.
func DefaultWriteWorkers() int { return min(runtime.GOMAXPROCS(0), 4) }

// BlobWriter saves blobs like Repository.SaveBlob but compresses (and
// encrypts) them on several goroutines.
//
// The result is the same as calling SaveBlob for each blob in the order
// of the Save calls: blobs reach the pack in that order, deduplication
// decisions and statistics are the same, and for an unencrypted repository
// packs and indexes are byte-identical. In an encrypted repository each
// sealed blob has a random nonce, as with SaveBlob, so only the decrypted
// content is identical.
//
// Save returns the blob ID at once (it is the hash of the plain data); the
// blob is in the repository's current pack only after Close. Close must be
// called before Repository.Flush and before saving anything that refers
// to the blobs. A pack upload error stops the writer: Save and Close then
// return it. With one worker Save is SaveBlob, the sequential reference.
type BlobWriter struct {
	r       *Repository
	ctx     context.Context // for pack uploads
	cancel  context.CancelFunc
	workers int
	// lostAtOpen is the repository's loss sequence when the writer opened:
	// Close reports the packs lost after it.
	lostAtOpen uint64

	enc        *zstd.Encoder
	noCompress bool

	submitMu sync.Mutex // keeps queue order equal to dedup order
	closed   bool       // guarded by submitMu
	order    chan *blobJob
	jobs     chan *blobJob
	wg       sync.WaitGroup
	done     chan struct{} // closed when the committer ends

	errMu sync.Mutex
	err   error

	closeOnce sync.Once
	closeErr  error
}

type blobJob struct {
	h      BlobHandle
	data   []byte
	stored []byte
	rawLen int
	// packed is the blob in the form it is stored in before sealing (zstd
	// frame of rawLen bytes, or the data itself when rawLen is 0): set by
	// SavePacked, so that the worker only seals it.
	packed []byte
	size   int // plain bytes counted in the statistics when packed is set
	guest  uint64
	ready  chan struct{}
}

// NewBlobWriter returns a writer with the given number of compression
// workers (<= 0: DefaultWriteWorkers). At most twice that many blobs are
// held in memory, compressed or not, at any time. ctx bounds the writer's
// pack uploads; cancelling it stops the writer.
func NewBlobWriter(ctx context.Context, r *Repository, workers int) (*BlobWriter, error) {
	if workers <= 0 {
		workers = DefaultWriteWorkers()
	}
	w := &BlobWriter{r: r, workers: workers}
	r.mu.Lock()
	lvl, off := r.encLevel, r.noCompress
	w.lostAtOpen = r.lostSeq
	r.mu.Unlock()
	if workers == 1 {
		return w, nil
	}
	if lvl == 0 {
		lvl = zstd.SpeedDefault
	}
	w.noCompress = off
	if !off {
		// EncodeAll is safe for concurrent use, but runs at most
		// "concurrency" calls at once; the output does not depend on it.
		enc, err := zstd.NewWriter(nil, zstd.WithEncoderLevel(lvl), zstd.WithEncoderConcurrency(workers))
		if err != nil {
			return nil, err
		}
		w.enc = enc
	}
	window := 2 * workers
	w.ctx, w.cancel = context.WithCancel(ctx)
	// Save puts a job in order before jobs, and the committer holds at most
	// one job out of order, so jobs never holds more than window+1 jobs and
	// sending to it never blocks.
	w.order = make(chan *blobJob, window-1)
	w.jobs = make(chan *blobJob, window+1)
	w.done = make(chan struct{})
	w.wg.Add(workers)
	for range workers {
		go w.work()
	}
	go w.commit()
	return w, nil
}

// Workers returns the number of compression workers.
func (w *BlobWriter) Workers() int { return w.workers }

func (w *BlobWriter) fail(err error) {
	w.errMu.Lock()
	if w.err == nil {
		w.err = err
	}
	w.errMu.Unlock()
	w.cancel()
}

func (w *BlobWriter) failed() error {
	w.errMu.Lock()
	defer w.errMu.Unlock()
	return w.err
}

// Save stores data unless an identical blob exists, like SaveBlob. data
// may be reused by the caller as soon as Save returns.
func (w *BlobWriter) Save(ctx context.Context, t BlobType, data []byte) (ID, bool, error) {
	if w.workers == 1 {
		return w.r.SaveBlob(ctx, t, data)
	}
	return w.SaveHashed(ctx, t, Hash(data), data)
}

// SaveHashed is Save for data the caller hashed already (id must be
// Hash(data)), so that callers can hash several blocks at once.
func (w *BlobWriter) SaveHashed(ctx context.Context, t BlobType, id ID, data []byte) (ID, bool, error) {
	if w.workers == 1 {
		return w.r.SaveBlob(ctx, t, data)
	}
	if err := blobSizeOK(t, len(data)); err != nil {
		return ID{}, false, err
	}
	if err := w.failed(); err != nil {
		return ID{}, false, err
	}
	if err := ctx.Err(); err != nil {
		return ID{}, false, err
	}
	h := BlobHandle{Type: t, ID: id}
	r := w.r

	w.submitMu.Lock()
	defer w.submitMu.Unlock()
	if w.closed {
		return id, false, errors.New("blob writer closed")
	}
	r.mu.Lock()
	if _, ok := r.pending[h]; ok || r.idx.Reusable(h) {
		r.stats.DupBlobs++
		r.mu.Unlock()
		return id, false, nil
	}
	r.pending[h] = struct{}{}
	r.stats.NewBlobs++
	r.stats.RawBytes += uint64(len(data))
	guest := r.curGuest
	r.mu.Unlock()

	j := &blobJob{h: h, data: append([]byte(nil), data...), guest: guest, ready: make(chan struct{})}
	select {
	case w.order <- j:
		w.jobs <- j // never blocks, see NewBlobWriter
		return id, true, nil
	case <-ctx.Done():
		w.unreserve(j)
		return id, false, ctx.Err()
	case <-w.ctx.Done():
		w.unreserve(j)
		if err := w.failed(); err != nil {
			return id, false, err
		}
		return id, false, w.ctx.Err()
	}
}

// SavePacked is SaveHashed for a blob that is already in its stored form
// (before sealing): data is the blob, packed is a zstd frame of the blob's data, which is rawLen
// bytes long, or the data itself with rawLen 0. The caller has verified that
// it matches id (a copy does, as it reads the blob). The data is not
// compressed again, which is most of the cost of a copy. Without
// compression in the repository the blob is stored as it came, which the
// reader handles by the raw length the index gives.
func (w *BlobWriter) SavePacked(ctx context.Context, t BlobType, id ID, data, packed []byte, rawLen int) (bool, error) {
	if w.workers == 1 {
		_, added, err := w.r.SaveBlob(ctx, t, data)
		return added, err
	}
	if err := blobSizeOK(t, max(rawLen, len(packed))); err != nil {
		return false, err
	}
	if err := w.failed(); err != nil {
		return false, err
	}
	if err := ctx.Err(); err != nil {
		return false, err
	}
	h := BlobHandle{Type: t, ID: id}
	r := w.r

	w.submitMu.Lock()
	defer w.submitMu.Unlock()
	if w.closed {
		return false, errors.New("blob writer closed")
	}
	r.mu.Lock()
	if _, ok := r.pending[h]; ok || r.idx.Reusable(h) {
		r.stats.DupBlobs++
		r.mu.Unlock()
		return false, nil
	}
	r.pending[h] = struct{}{}
	r.stats.NewBlobs++
	size := rawLen
	if rawLen == 0 {
		size = len(packed)
	}
	r.stats.RawBytes += uint64(size) // #nosec G115 -- a blob size, never negative
	guest := r.curGuest
	r.mu.Unlock()

	j := &blobJob{h: h, packed: append([]byte(nil), packed...), rawLen: rawLen, size: size, guest: guest, ready: make(chan struct{})}
	select {
	case w.order <- j:
		w.jobs <- j // never blocks, see NewBlobWriter
		return true, nil
	case <-ctx.Done():
		w.unreserveSize(j, size)
		return false, ctx.Err()
	case <-w.ctx.Done():
		w.unreserveSize(j, size)
		if err := w.failed(); err != nil {
			return false, err
		}
		return false, w.ctx.Err()
	}
}

// SaveTree stores a directory tree like Repository.SaveTree.
func (w *BlobWriter) SaveTree(ctx context.Context, t *Tree) (ID, error) {
	b, err := json.Marshal(t)
	if err != nil {
		return ID{}, err
	}
	id, _, err := w.Save(ctx, TreeBlob, b)
	return id, err
}

// unreserve undoes Save's bookkeeping for a blob that never reached a pack,
// so that a later save of the same data stores it.
func (w *BlobWriter) unreserve(j *blobJob) {
	size := len(j.data)
	if j.size > 0 {
		size = j.size
	}
	w.unreserveSize(j, size)
}

func (w *BlobWriter) unreserveSize(j *blobJob, size int) {
	r := w.r
	r.mu.Lock()
	delete(r.pending, j.h)
	r.stats.NewBlobs--
	r.stats.RawBytes -= uint64(size) // #nosec G115 -- a blob size, never negative
	r.mu.Unlock()
}

// work compresses and seals blobs, as SaveBlob does under the lock.
func (w *BlobWriter) work() {
	defer w.wg.Done()
	for j := range w.jobs {
		began := time.Now()
		if w.ctx.Err() == nil && j.packed != nil {
			j.stored = w.r.sealObject(blobAADKind(j.h.Type), j.h.ID.String(), j.packed)
			j.packed = nil
		} else if w.ctx.Err() == nil {
			var stored []byte
			skip := w.noCompress || looksIncompressible(j.data)
			if !skip {
				// Room for the whole blob up front: growing the output cost
				// as much as compressing (0.65 profile); a blob that does not
				// shrink is stored as it is anyway.
				stored = w.enc.EncodeAll(j.data, make([]byte, 0, len(j.data)))
			}
			rawLen := len(j.data)
			if skip || len(stored) >= len(j.data) {
				stored, rawLen = j.data, 0
			}
			j.stored, j.rawLen = w.r.sealObject(blobAADKind(j.h.Type), j.h.ID.String(), stored), rawLen
		}
		w.r.compressNanos.Add(int64(time.Since(began)))
		close(j.ready)
	}
}

// commit adds blobs to the pack in the order of the Save calls.
func (w *BlobWriter) commit() {
	defer close(w.done)
	r := w.r
	for j := range w.order {
		if w.ctx.Err() == nil {
			select {
			case <-j.ready:
			case <-w.ctx.Done():
			}
		}
		if err := w.ctx.Err(); err != nil {
			w.fail(err)
			w.unreserve(j)
			continue
		}
		r.mu.Lock()
		r.pack.add(j.h.Type, j.h.ID, j.stored, j.rawLen, j.guest)
		r.stats.StoredBytes += uint64(len(j.stored))
		var err error
		if r.pack.len() >= r.cfg.PackSize {
			err = r.flushPackLocked(w.ctx)
		}
		r.mu.Unlock()
		j.data, j.stored = nil, nil
		if err != nil {
			w.fail(err)
		}
	}
}

// Close waits until every saved blob is in the repository's current pack
// (or an uploaded pack) and stops the writer's goroutines. It returns the
// first error, including a pack lost after the writer opened (*IncompleteError,
// on the sequential path too). It does not flush the repository.
func (w *BlobWriter) Close() error {
	w.closeOnce.Do(func() {
		if w.workers == 1 {
			w.r.mu.Lock()
			_ = w.r.waitUploadsLocked()
			w.closeErr = w.r.incompleteSinceLocked(w.lostAtOpen)
			w.r.mu.Unlock()
			return
		}
		w.submitMu.Lock()
		close(w.order)
		close(w.jobs)
		w.closed = true
		w.submitMu.Unlock()
		<-w.done
		w.wg.Wait()
		if w.enc != nil {
			_ = w.enc.Close()
		}
		w.closeErr = w.failed()
		// Packs the commit loop handed to background uploads use w.ctx:
		// they must finish before it is cancelled.
		w.r.mu.Lock()
		if err := w.r.waitUploadsLocked(); err != nil && w.closeErr == nil {
			w.closeErr = err
		}
		if lerr := w.r.incompleteSinceLocked(w.lostAtOpen); lerr != nil && w.closeErr == nil {
			w.closeErr = lerr
		}
		w.r.mu.Unlock()
		w.cancel()
	})
	return w.closeErr
}
