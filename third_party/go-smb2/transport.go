package smb2

import (
	"errors"
	"io"
	"net"
	"syscall"
)

const (
	maxDirectTCPSize = 0xffffff // 16777215
	// maxNetBTSize     = 0x1ffff  // 131071
)

type transport interface {
	Write(p []byte) (n int, err error)
	ReadSize() (size int, err error)
	Read(p []byte) (n int, err error)
	Close() error
}

type directTCP struct {
	sb   [4]byte
	rb   [4]byte
	conn net.Conn
	bufs net.Buffers // reused scatter/gather list for Write
}

func direct(tcpConn net.Conn) transport {
	return &directTCP{conn: tcpConn}
}

func (t *directTCP) Write(p []byte) (n int, err error) {
	if len(p) > maxDirectTCPSize {
		return 0, errors.New("max transport size exceeds")
	}

	be.PutUint32(t.sb[:], uint32(len(p)))

	// On a real socket, scatter/gather the length prefix and the payload into
	// one write: two writes put a four-byte segment ahead of every request on
	// the wire. net.Buffers uses writev/WSASend where the kernel supports it.
	// Other transports are written sequentially, because net.Buffers would
	// first join the two slices into a fresh buffer, copying the payload.
	if _, ok := t.conn.(syscall.Conn); ok {
		t.bufs = append(t.bufs[:0], t.sb[:], p)

		written, err := t.bufs.WriteTo(t.conn)
		if err != nil {
			return int(written), err
		}
		if want := int64(len(p) + 4); written != want {
			return int(written), io.ErrShortWrite
		}

		return int(written), nil
	}

	if _, err := t.conn.Write(t.sb[:]); err != nil {
		return 0, err
	}

	n, err = t.conn.Write(p)
	if err != nil {
		return 0, err
	}

	return n + 4, nil
}

func (t *directTCP) ReadSize() (size int, err error) {
	bs := t.rb[:]

	_, err = io.ReadFull(t.conn, bs)
	if err != nil {
		return 0, err
	}

	if bs[0] != 0 {
		return 0, errors.New("invalid transport format")
	}

	return int(be.Uint32(bs)), nil
}

func (t *directTCP) Read(p []byte) (n int, err error) {
	n, err = io.ReadFull(t.conn, p)
	if err != nil {
		return 0, err
	}

	return n, err
}

func (t *directTCP) Close() error {
	return t.conn.Close()
}
