package smb2

// Hardening tests for the connection layer: abandoned writes, shutdown
// reporting, hostile response framing, negotiation validation and decryption.
// They use in-process transports only, so they run without an SMB server.

import (
	"bytes"
	"context"
	"crypto/aes"
	"crypto/cipher"
	"errors"
	"io"
	"net"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/cloudsoda/go-smb2/internal/smb2"
)

// gateTransport blocks every Write on release before recording the packet.
// A test can hand the sender a request, wait for entered, and then inspect
// what the writer actually saw.
type gateTransport struct {
	release chan struct{}
	entered chan struct{}
	err     error

	mu      sync.Mutex
	packets [][]byte
	calls   int
}

func (g *gateTransport) Write(p []byte) (int, error) {
	select {
	case g.entered <- struct{}{}:
	default:
	}
	<-g.release

	g.mu.Lock()
	defer g.mu.Unlock()

	g.calls++
	if g.err != nil {
		return 0, g.err
	}
	g.packets = append(g.packets, append([]byte(nil), p...))

	return len(p), nil
}

func (g *gateTransport) ReadSize() (int, error)   { return 0, io.EOF }
func (g *gateTransport) Read([]byte) (int, error) { return 0, io.EOF }
func (g *gateTransport) Close() error             { return nil }
func (g *gateTransport) written() [][]byte {
	g.mu.Lock()
	defer g.mu.Unlock()
	return append([][]byte(nil), g.packets...)
}
func (g *gateTransport) writeCalls() int { g.mu.Lock(); defer g.mu.Unlock(); return g.calls }

func packetMessageId(pkt []byte) uint64 { return smb2.PacketCodec(pkt).MessageId() }

// TestSendWaitsForAbandonedWriteBeforeReencoding pins the rule that a send
// which gave up on its context after handing the packet to the writer does not
// let the next send re-encode into the buffer the writer is still reading.
// Without the wait the writer transmits the *second* request twice.
func TestSendWaitsForAbandonedWriteBeforeReencoding(t *testing.T) {
	c := newRollbackConn()
	c.rdone = make(chan struct{}, 1)
	c.wdone = make(chan struct{}, 1)
	gate := &gateTransport{release: make(chan struct{}), entered: make(chan struct{}, 2)}
	c.t = gate
	go c.runSender()
	t.Cleanup(func() { close(c.wdone) })

	first := newReadReq(1)

	ctx, cancel := context.WithCancel(context.Background())
	err1 := make(chan error, 1)
	go func() {
		_, err := c.sendWith(ctx, first, nil, 1)
		err1 <- err
	}()

	select {
	case <-gate.entered:
	case <-time.After(2 * time.Second):
		t.Fatal("first write never started")
	}

	// Abandon the first send while the writer is inside Write.
	cancel()
	require.ErrorIs(t, <-err1, context.Canceled)

	c.m.Lock()
	require.Equal(t, 1, c.pendingWrites, "abandoned write must be remembered")
	c.m.Unlock()

	second := newReadReq(1)
	second.Offset = 999

	err2 := make(chan error, 1)
	go func() {
		_, err := c.sendWith(context.Background(), second, nil, 1)
		err2 <- err
	}()

	// The second send must wait: it may not encode into conn.encodeBuf while
	// the writer still holds the first packet.
	time.Sleep(100 * time.Millisecond)
	select {
	case err := <-err2:
		t.Fatalf("second send returned before the abandoned write finished: %v", err)
	default:
	}

	close(gate.release)
	require.NoError(t, <-err2)

	packets := gate.written()
	require.Len(t, packets, 2)

	firstPkt := smb2.ReadRequestDecoder(smb2.PacketCodec(packets[0]).Data())
	secondPkt := smb2.ReadRequestDecoder(smb2.PacketCodec(packets[1]).Data())
	require.EqualValues(t, 0, firstPkt.Offset(), "first packet was overwritten by the second request")
	require.EqualValues(t, 999, secondPkt.Offset())
	require.EqualValues(t, 1, packetMessageId(packets[0]))
	require.EqualValues(t, 2, packetMessageId(packets[1]))

	c.m.Lock()
	require.Zero(t, c.pendingWrites)
	c.m.Unlock()
}

// TestSendReportsTransportErrorFromAbandonedWrite checks that a write error
// left behind by an abandoned send surfaces to the next caller instead of
// being mistaken for that caller's own result.
func TestSendReportsTransportErrorFromAbandonedWrite(t *testing.T) {
	c := newRollbackConn()
	c.rdone = make(chan struct{}, 1)
	c.wdone = make(chan struct{}, 1)
	gate := &gateTransport{
		release: make(chan struct{}),
		entered: make(chan struct{}, 2),
		err:     errors.New("network is down"),
	}
	c.t = gate
	go c.runSender()
	t.Cleanup(func() { close(c.wdone) })

	ctx, cancel := context.WithCancel(context.Background())
	err1 := make(chan error, 1)
	go func() {
		_, err := c.sendWith(ctx, newReadReq(1), nil, 1)
		err1 <- err
	}()

	select {
	case <-gate.entered:
	case <-time.After(2 * time.Second):
		t.Fatal("first write never started")
	}
	cancel()
	require.ErrorIs(t, <-err1, context.Canceled)

	// Release the writer; its failure is waiting for the next caller.
	close(gate.release)

	err2 := make(chan error, 1)
	go func() {
		_, err := c.sendWith(context.Background(), newReadReq(1), nil, 1)
		err2 <- err
	}()

	select {
	case err := <-err2:
		var te *TransportError
		require.ErrorAs(t, err, &te)
	case <-time.After(2 * time.Second):
		t.Fatal("second send did not return after the writer failed")
	}

	// The connection stays unusable: a later send fails without touching the
	// writer again.
	calls := gate.writeCalls()
	_, err := c.sendWith(context.Background(), newReadReq(1), nil, 1)
	require.Error(t, err)
	require.Equal(t, calls, gate.writeCalls())
}

// TestSendCompoundWaitsForAbandonedWrite covers the same rule for compound
// requests, which use their own shared encode buffer.
func TestSendCompoundWaitsForAbandonedWrite(t *testing.T) {
	c := newRollbackConn()
	c.rdone = make(chan struct{}, 1)
	c.wdone = make(chan struct{}, 1)
	gate := &gateTransport{release: make(chan struct{}), entered: make(chan struct{}, 2)}
	c.t = gate
	go c.runSender()
	t.Cleanup(func() { close(c.wdone) })

	entries := func(off uint64) []compoundEntry {
		req := newReadReq(1)
		req.Offset = off
		return []compoundEntry{{req: req}}
	}

	ctx, cancel := context.WithCancel(context.Background())
	err1 := make(chan error, 1)
	go func() {
		_, err := c.sendCompound(ctx, entries(0))
		err1 <- err
	}()

	select {
	case <-gate.entered:
	case <-time.After(2 * time.Second):
		t.Fatal("first compound write never started")
	}
	cancel()
	require.ErrorIs(t, <-err1, context.Canceled)

	err2 := make(chan error, 1)
	go func() {
		_, err := c.sendCompound(context.Background(), entries(42))
		err2 <- err
	}()

	time.Sleep(100 * time.Millisecond)
	select {
	case err := <-err2:
		t.Fatalf("second compound send returned early: %v", err)
	default:
	}

	close(gate.release)
	require.NoError(t, <-err2)

	packets := gate.written()
	require.Len(t, packets, 2)

	first := smb2.ReadRequestDecoder(smb2.PacketCodec(packets[0]).Data())
	second := smb2.ReadRequestDecoder(smb2.PacketCodec(packets[1]).Data())
	require.EqualValues(t, 0, first.Offset())
	require.EqualValues(t, 42, second.Offset())
}

// TestReceiverRejectsImpossibleResponseSize pins that the framing length from
// the peer is range-checked before a buffer of that size is allocated.
func TestReceiverRejectsImpossibleResponseSize(t *testing.T) {
	for _, tc := range []struct {
		name string
		size int
	}{
		{"huge", 0x7fffffff},
		{"zero", 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c := &conn{
				t:                   &sizeTransport{size: tc.size},
				outstandingRequests: newOutstandingRequests(),
				account:             openAccount(16),
				rdone:               make(chan struct{}, 1),
				wdone:               make(chan struct{}, 1),
				write:               make(chan []byte, 1),
				werr:                make(chan error, 1),
			}
			go c.runReceiver()

			err := waitConnErr(t, c)
			require.Contains(t, err.Error(), "out of range")
		})
	}
}

type sizeTransport struct{ size int }

func (t *sizeTransport) Write([]byte) (int, error) { return 0, io.EOF }
func (t *sizeTransport) ReadSize() (int, error)    { return t.size, nil }
func (t *sizeTransport) Read([]byte) (int, error)  { return 0, io.EOF }
func (t *sizeTransport) Close() error              { return nil }

// TestShutdownWithoutErrorReportsClosed covers a logoff that races requests
// still in flight: they must get an error, not a nil packet to parse.
func TestShutdownWithoutErrorReportsClosed(t *testing.T) {
	o := newOutstandingRequests()
	rr := &requestResponse{msgId: 1, ctx: context.Background(), recv: make(chan []byte, 1)}
	o.set(1, rr)

	o.shutdown(nil)

	require.ErrorIs(t, rr.err, ErrConnectionClosed)

	c := &conn{outstandingRequests: o, account: openAccount(16)}
	_, err := c.recv(rr)
	require.ErrorIs(t, err, ErrConnectionClosed)
}

// TestSendAfterShutdownReportsClosed pins that a send issued after logoff does
// not wait for a writer that has already exited.
func TestSendAfterShutdownReportsClosed(t *testing.T) {
	client, server := net.Pipe()
	c := &conn{
		t:                   direct(client),
		outstandingRequests: newOutstandingRequests(),
		account:             openAccount(16),
		rdone:               make(chan struct{}, 1),
		wdone:               make(chan struct{}, 1),
		write:               make(chan []byte, 1),
		werr:                make(chan error, 1),
	}
	c.rdone <- struct{}{} // as logoff sets it

	go c.runSender()
	go c.runReceiver()

	// Closing the peer ends the receiver without an error of its own.
	server.Close()

	_ = waitConnErr(t, c)

	done := make(chan error, 1)
	go func() {
		_, err := c.sendWith(context.Background(), newReadReq(1), nil, 0)
		done <- err
	}()

	select {
	case err := <-done:
		require.ErrorIs(t, err, ErrConnectionClosed)
	case <-time.After(2 * time.Second):
		t.Fatal("send after shutdown blocked")
	}
}

func waitConnErr(t *testing.T, c *conn) error {
	t.Helper()

	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		c.m.Lock()
		err := c.err
		c.m.Unlock()
		if err != nil {
			return err
		}
		time.Sleep(time.Millisecond)
	}

	t.Fatal("connection did not shut down")
	return nil
}

// negotiateServer answers every NEGOTIATE request with the response the test
// builds for that attempt.
func negotiateServer(t *testing.T, respond func(attempt int, req []byte) *smb2.NegotiateResponse) transport {
	t.Helper()

	clientConn, serverConn := net.Pipe()
	t.Cleanup(func() {
		serverConn.Close()
		clientConn.Close()
	})

	go func() {
		st := direct(serverConn)
		buf := make([]byte, 4096)
		for attempt := 1; ; attempt++ {
			n, err := st.ReadSize()
			if err != nil {
				return
			}
			if _, err := st.Read(buf[:n]); err != nil {
				return
			}

			res := respond(attempt, buf[:n])
			if res == nil {
				return
			}

			res.PacketHeader.MessageId = smb2.PacketCodec(buf[:n]).MessageId()
			res.PacketHeader.Flags |= smb2.SMB2_FLAGS_SERVER_TO_REDIR

			out := make([]byte, res.Size())
			res.Encode(out)

			if _, err := st.Write(out); err != nil {
				return
			}
		}
	}()

	return direct(clientConn)
}

func goodNegotiateResponse(dialect uint16) *smb2.NegotiateResponse {
	return &smb2.NegotiateResponse{
		SecurityMode:    smb2.SMB2_NEGOTIATE_SIGNING_ENABLED,
		DialectRevision: dialect,
		Capabilities:    smb2.SMB2_GLOBAL_CAP_LARGE_MTU,
		MaxTransactSize: 1 << 20,
		MaxReadSize:     1 << 20,
		MaxWriteSize:    1 << 20,
		SystemTime:      &smb2.Filetime{},
		ServerStartTime: &smb2.Filetime{},
	}
}

// TestNegotiateRejectsBadResponses covers the responses a broken or hostile
// server can send: an unoffered dialect, an endless wildcard, empty maximum
// sizes and SMB 3.1.1 without the encryption context.
func TestNegotiateRejectsBadResponses(t *testing.T) {
	for _, tc := range []struct {
		name    string
		respond func(attempt int) *smb2.NegotiateResponse
		want    string
	}{
		{
			name: "unoffered dialect",
			respond: func(int) *smb2.NegotiateResponse {
				return goodNegotiateResponse(0x0200) // SMB 2.0 was never offered
			},
			want: "unexpected dialect",
		},
		{
			name: "wildcard repeated",
			respond: func(int) *smb2.NegotiateResponse {
				return goodNegotiateResponse(smb2.SMB2)
			},
			want: "wildcard repeated",
		},
		{
			name: "zero maximum size",
			respond: func(int) *smb2.NegotiateResponse {
				res := goodNegotiateResponse(smb2.SMB302)
				res.MaxReadSize = 0
				return res
			},
			want: "zero maximum size",
		},
		{
			name: "311 without cipher context",
			respond: func(int) *smb2.NegotiateResponse {
				res := goodNegotiateResponse(smb2.SMB311)
				res.Contexts = []smb2.Encoder{&smb2.HashContext{
					HashAlgorithms: []uint16{smb2.SHA512},
					HashSalt:       make([]byte, 32),
				}}
				return res
			},
			want: "preauth integrity or encryption context",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			port := negotiateServer(t, func(attempt int, _ []byte) *smb2.NegotiateResponse {
				return tc.respond(attempt)
			})

			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()

			_, err := (&Negotiator{}).negotiate(ctx, port, openAccount(64))
			require.Error(t, err)
			require.Contains(t, err.Error(), tc.want)
		})
	}
}

// TestNegotiateAcceptsAndClamps sizes checks that an oversized report is
// capped and that a normal SMB 3.0.2 negotiation still succeeds.
func TestNegotiateAcceptsAndClampsSizes(t *testing.T) {
	port := negotiateServer(t, func(int, []byte) *smb2.NegotiateResponse {
		res := goodNegotiateResponse(smb2.SMB302)
		res.MaxTransactSize = 0xffffffff
		res.MaxReadSize = 0xffffffff
		res.MaxWriteSize = 0xffffffff
		return res
	})

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	c, err := (&Negotiator{}).negotiate(ctx, port, openAccount(64))
	require.NoError(t, err)
	require.EqualValues(t, smb2.SMB302, c.dialect)
	require.EqualValues(t, maxNegotiatedSize, c.maxReadSize)
	require.EqualValues(t, maxNegotiatedSize, c.maxWriteSize)
	require.EqualValues(t, maxNegotiatedSize, c.maxTransactSize)
}

// TestNegotiateSMB311WithBothContexts covers the valid 3.1.1 path.
func TestNegotiateSMB311WithBothContexts(t *testing.T) {
	port := negotiateServer(t, func(int, []byte) *smb2.NegotiateResponse {
		res := goodNegotiateResponse(smb2.SMB311)
		res.Contexts = []smb2.Encoder{
			&smb2.HashContext{
				HashAlgorithms: []uint16{smb2.SHA512},
				HashSalt:       make([]byte, 32),
			},
			&smb2.CipherContext{
				Ciphers: []uint16{smb2.AES128GCM},
			},
		}
		return res
	})

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	c, err := (&Negotiator{}).negotiate(ctx, port, openAccount(64))
	require.NoError(t, err)
	require.EqualValues(t, smb2.SMB311, c.dialect)
	require.EqualValues(t, smb2.SHA512, c.preauthIntegrityHashId)
	require.EqualValues(t, smb2.AES128GCM, c.cipherId)
}

// TestNegotiateWildcardRetryThenSMB21 checks the wildcard fallback and that
// the retry's message id is not handed out again.
func TestNegotiateWildcardRetryThenSMB21(t *testing.T) {
	var ids []uint64
	port := negotiateServer(t, func(attempt int, req []byte) *smb2.NegotiateResponse {
		ids = append(ids, smb2.PacketCodec(req).MessageId())
		if attempt == 1 {
			return goodNegotiateResponse(smb2.SMB2)
		}
		return goodNegotiateResponse(smb2.SMB210)
	})

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	c, err := (&Negotiator{}).negotiate(ctx, port, openAccount(64))
	require.NoError(t, err)
	require.EqualValues(t, smb2.SMB210, c.dialect)
	require.Equal(t, []uint64{0, 1}, ids)
	require.EqualValues(t, 2, c.sequenceWindow, "the retried message id must not be reused")
}

// TestTryDecryptRejectsSizeMismatch covers a transform header whose
// OriginalMessageSize disagrees with the decrypted message.
func TestTryDecryptRejectsSizeMismatch(t *testing.T) {
	key := []byte("0123456789abcdef")
	block, err := aes.NewCipher(key)
	require.NoError(t, err)
	aead, err := cipher.NewGCMWithNonceSize(block, 12)
	require.NoError(t, err)

	c := newRollbackConn()
	s := &session{
		conn:      c,
		sessionId: 7,
		encrypter: aead,
		decrypter: aead,
	}
	c.session.Store(s)

	plain := make([]byte, 64)
	buf := make([]byte, 52+len(plain)+16)
	wire, err := s.encrypt(plain, buf)
	require.NoError(t, err)

	// The genuine packet decrypts.
	got, _, err, encrypted := c.tryDecrypt(wire)
	require.NoError(t, err)
	require.True(t, encrypted)
	require.Equal(t, plain, got)

	// A header claiming another plaintext length is rejected.
	smb2.TransformCodec(wire).SetOriginalMessageSize(uint32(len(plain) + 1))
	_, _, err, _ = c.tryDecrypt(wire)
	require.Error(t, err)

	// Without a negotiated cipher nothing is decrypted either.
	s.decrypter = nil
	smb2.TransformCodec(wire).SetOriginalMessageSize(uint32(len(plain)))
	_, _, err, _ = c.tryDecrypt(wire)
	require.Error(t, err)
}

// TestBorrowCreditsClampsCharge pins that a huge payload cannot wrap the
// uint16 credit charge to zero.
func TestBorrowCreditsClampsCharge(t *testing.T) {
	c := newRollbackConn()
	before := len(c.account.balance)

	charge, m, err := c.borrowCredits(context.Background(), 3<<30)
	require.NoError(t, err)
	require.EqualValues(t, before, charge)
	require.Equal(t, before*64*1024, m)

	c.refundCredits(charge)
	require.Equal(t, before, len(c.account.balance))

	_, _, err = c.borrowCredits(context.Background(), -1)
	require.Error(t, err)
}

// TestDirectTCPWriteFraming checks the transport's length-prefixed framing.
func TestDirectTCPWriteFraming(t *testing.T) {
	client, server := net.Pipe()
	defer server.Close()

	payload := bytes.Repeat([]byte("smb2"), 250)
	result := make(chan error, 1)
	go func() {
		n, err := direct(client).Write(payload)
		if err == nil && n != len(payload)+4 {
			err = errors.New("wrong byte count")
		}
		result <- err
	}()

	prefix := make([]byte, 4)
	require.NoError(t, readFull(server, prefix))
	require.EqualValues(t, len(payload), uint32(prefix[0])<<24|uint32(prefix[1])<<16|uint32(prefix[2])<<8|uint32(prefix[3]))

	got := make([]byte, len(payload))
	require.NoError(t, readFull(server, got))
	require.Equal(t, payload, got)
	require.NoError(t, <-result)
}

// TestDirectTCPWriteOverTCP exercises the scatter/gather write on a real TCP
// connection, i.e. through WSASend on Windows and writev elsewhere.
func TestDirectTCPWriteOverTCP(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	defer ln.Close()

	payload := bytes.Repeat([]byte("smb2"), 4000)

	type received struct {
		data []byte
		err  error
	}
	got := make(chan received, 1)
	go func() {
		c, err := ln.Accept()
		if err != nil {
			got <- received{err: err}
			return
		}
		defer c.Close()

		prefix := make([]byte, 4)
		if _, err := io.ReadFull(c, prefix); err != nil {
			got <- received{err: err}
			return
		}
		n := int(uint32(prefix[0])<<24 | uint32(prefix[1])<<16 | uint32(prefix[2])<<8 | uint32(prefix[3]))
		data := make([]byte, n)
		if _, err := io.ReadFull(c, data); err != nil {
			got <- received{err: err}
			return
		}
		got <- received{data: data}
	}()

	conn, err := net.Dial("tcp", ln.Addr().String())
	require.NoError(t, err)
	defer conn.Close()

	n, err := direct(conn).Write(payload)
	require.NoError(t, err)
	require.Equal(t, len(payload)+4, n)

	r := <-got
	require.NoError(t, r.err)
	require.Equal(t, payload, r.data)
}

func readFull(r io.Reader, p []byte) error {
	_, err := io.ReadFull(r, p)
	return err
}

// TestReadAtSmallCreditBalance keeps the pipeline working when the account
// budget is small: requests beyond the budget wait for the responses that
// refund it instead of stalling the read.
func TestReadAtSmallCreditBalance(t *testing.T) {
	data := pattern(4 << 20)
	f, _ := newLatencyFile(t, time.Millisecond, data, nil)
	c := f.fs.conn
	c.account = openAccount(32)
	c.account.settle(31, 0)
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	f.fs.ctx = ctx

	done := make(chan error, 1)
	go func() {
		n, err := f.ReadAt(make([]byte, 4<<20), 0)
		if err == nil && n != len(data) {
			err = errors.New("short read")
		}
		done <- err
	}()
	select {
	case err := <-done:
		require.NoError(t, err)
	case <-time.After(1 * time.Second):
		t.Fatal("pipelined read deadlocked with a small credit balance")
	}
}
