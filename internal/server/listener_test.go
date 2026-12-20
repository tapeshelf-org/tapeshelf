package server

import (
	"errors"
	"net"
	"testing"
)

// Whoever connects while one server has stopped and the next has not begun gets the next one.
func TestKeptListener(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	kept := keep(ln)
	dial := func() net.Conn {
		conn, err := net.Dial("tcp", ln.Addr().String())
		if err != nil {
			t.Fatal(err)
		}
		return conn
	}
	first := kept.lend()
	waiting := make(chan error)
	go func() { _, err := first.Accept(); waiting <- err }()
	if err := errors.Join(first.Close(), first.Close()); err != nil {
		t.Error(err)
	}
	if err := <-waiting; !errors.Is(err, net.ErrClosed) {
		t.Errorf("a closed server still waits for connections: %v", err)
	}
	between := dial()
	defer between.Close()
	if _, err := first.Accept(); !errors.Is(err, net.ErrClosed) {
		t.Errorf("a closed server gets a new connection: %v", err)
	}
	second := kept.lend()
	conn, err := second.Accept()
	if err != nil || conn.RemoteAddr().String() != between.LocalAddr().String() || second.Addr() != ln.Addr() {
		t.Fatalf("the next server has %v, %v", conn, err)
	}
	conn.Close()

	// At the end, nobody waits for an answer that will never come.
	last := dial()
	defer last.Close()
	if err := errors.Join(second.Close(), kept.Close()); err != nil {
		t.Error(err)
	}
	if n, err := last.Read(make([]byte, 1)); n != 0 || err == nil {
		t.Errorf("the connection is still open: %d, %v", n, err)
	}
	if conn, err := net.Dial("tcp", ln.Addr().String()); err == nil {
		conn.Close()
		t.Error("the address is still open")
	}
}
