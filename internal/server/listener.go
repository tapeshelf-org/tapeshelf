package server

import (
	"net"
	"sync"
)

// keptListener lends a listener to one HTTP server after the other. Each of them closes what it
// got, and the address stays open meanwhile: whoever connects between two of them waits.
type keptListener struct {
	net.Listener
	conns   chan accepted
	closing chan struct{}
	done    chan struct{}
}

type accepted struct {
	conn net.Conn
	err  error
}

func keep(ln net.Listener) *keptListener {
	k := &keptListener{Listener: ln, conns: make(chan accepted), closing: make(chan struct{}), done: make(chan struct{})}
	go k.accept()
	return k
}

func (k *keptListener) accept() {
	defer close(k.done)
	for {
		conn, err := k.Listener.Accept()
		select {
		case k.conns <- accepted{conn, err}:
		case <-k.closing:
			if conn != nil {
				_ = conn.Close() // nobody will answer it
			}
			return
		}
	}
}

// Close closes the listener. Nobody may have a part of it any more.
func (k *keptListener) Close() error {
	close(k.closing)
	err := k.Listener.Close()
	<-k.done
	return err
}

// lend returns a listener for the next HTTP server.
func (k *keptListener) lend() net.Listener {
	return &lentListener{from: k, closed: make(chan struct{})}
}

type lentListener struct {
	from   *keptListener
	closed chan struct{}
	once   sync.Once
}

func (l *lentListener) Accept() (net.Conn, error) {
	select {
	case <-l.closed: // also if somebody connects at the same time
		return nil, net.ErrClosed
	default:
	}
	select {
	case a := <-l.from.conns:
		return a.conn, a.err
	case <-l.closed:
		return nil, net.ErrClosed
	}
}

func (l *lentListener) Close() error {
	l.once.Do(func() { close(l.closed) })
	return nil
}

func (l *lentListener) Addr() net.Addr { return l.from.Addr() }
