package diskimg

import "io"

// ReaderPool reads one disk through several handles, one read per handle
// at a time. Windows runs the reads on one synchronous handle one after
// another, however many goroutines call ReadAt, so reading several places
// of a disk at once needs a handle per read.
type ReaderPool struct{ free chan io.ReaderAt }

// NewReaderPool returns a pool of the given handles of the same disk.
func NewReaderPool(handles ...io.ReaderAt) *ReaderPool {
	p := &ReaderPool{free: make(chan io.ReaderAt, len(handles))}
	for _, h := range handles {
		p.free <- h
	}
	return p
}

// ReadAt reads through a handle no other read is using, waiting for one if
// all are busy.
func (p *ReaderPool) ReadAt(b []byte, off int64) (int, error) {
	h := <-p.free
	defer func() { p.free <- h }()
	return h.ReadAt(b, off)
}
