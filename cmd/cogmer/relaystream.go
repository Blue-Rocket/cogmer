package main

import (
	"net"
	"os"
	"sync"
	"time"
)

// relayStream gives a connection through a relay, a WebSocket read as a net.Conn, the read
// deadlines of a TCP connection: a read whose deadline passes returns a timeout error and leaves
// the connection open. The WebSocket's own net.Conn closes the whole connection when a deadline
// passes during a read, and an HTTP server sets a deadline in the past to end the read it keeps
// waiting on an idle connection each time it begins to answer a request, so every connection
// through a relay would end after its first request, and a poll would open a new one each time
// (D-303, a machine keeps one connection to each address it polls). Reads are taken from the
// WebSocket by one goroutine, and Read waits for them under its own deadline.
type relayStream struct {
	net.Conn // the WebSocket's net.Conn, which writes, closes and holds the write deadline

	readMu  sync.Mutex
	pending []byte // read from the WebSocket and not yet returned
	readErr error  // the error that ended the WebSocket's reads
	chunks  chan relayChunk
	start   sync.Once

	dmu      sync.Mutex
	deadline time.Time
	changed  chan struct{} // closed when the read deadline changes

	done      chan struct{}
	closeOnce sync.Once
}

type relayChunk struct {
	b   []byte
	err error
}

func newRelayStream(c net.Conn) *relayStream {
	return &relayStream{Conn: c, chunks: make(chan relayChunk), changed: make(chan struct{}), done: make(chan struct{})}
}

// pump reads the WebSocket until it ends, handing each read to Read.
func (s *relayStream) pump() {
	for {
		b := make([]byte, 32<<10)
		n, err := s.Conn.Read(b)
		if n > 0 {
			select {
			case s.chunks <- relayChunk{b: b[:n]}:
			case <-s.done:
				return
			}
		}
		if err != nil {
			select {
			case s.chunks <- relayChunk{err: err}:
			case <-s.done:
			}
			return
		}
	}
}

func (s *relayStream) Read(p []byte) (int, error) {
	s.readMu.Lock()
	defer s.readMu.Unlock()
	if len(s.pending) > 0 {
		n := copy(p, s.pending)
		s.pending = s.pending[n:]
		return n, nil
	}
	if s.readErr != nil {
		return 0, s.readErr
	}
	s.start.Do(func() { go s.pump() })
	for {
		s.dmu.Lock()
		deadline, changed := s.deadline, s.changed
		s.dmu.Unlock()
		var timeout <-chan time.Time
		var timer *time.Timer
		if !deadline.IsZero() {
			wait := time.Until(deadline)
			if wait <= 0 {
				return 0, os.ErrDeadlineExceeded
			}
			timer = time.NewTimer(wait)
			timeout = timer.C
		}
		stop := func() {
			if timer != nil {
				timer.Stop()
			}
		}
		select {
		case c := <-s.chunks:
			stop()
			if c.err != nil {
				s.readErr = c.err
				return 0, c.err
			}
			n := copy(p, c.b)
			s.pending = c.b[n:]
			return n, nil
		case <-timeout:
			return 0, os.ErrDeadlineExceeded
		case <-changed:
			stop()
		case <-s.done:
			stop()
			return 0, net.ErrClosed
		}
	}
}

func (s *relayStream) SetReadDeadline(t time.Time) error {
	s.dmu.Lock()
	defer s.dmu.Unlock()
	s.deadline = t
	close(s.changed)
	s.changed = make(chan struct{})
	return nil
}

func (s *relayStream) SetDeadline(t time.Time) error {
	_ = s.SetReadDeadline(t)
	return s.Conn.SetWriteDeadline(t)
}

func (s *relayStream) Close() error {
	s.closeOnce.Do(func() { close(s.done) })
	return s.Conn.Close()
}
