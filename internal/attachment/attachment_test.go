package attachment

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"testing"
	"testing/synctest"
	"time"

	"github.com/mikolajmikolajczyk/tapeshelf/internal/eventstream"
)

type listener chan net.Conn

func (l listener) Accept() (net.Conn, error) {
	if conn, ok := <-l; ok {
		return conn, nil
	}
	return nil, net.ErrClosed
}
func (listener) Close() error   { return nil }
func (listener) Addr() net.Addr { return &net.TCPAddr{} }

// download starts one on the fake clock. Nothing is buffered between client and server, so
// the server waits for every read. ended is closed when the handler has returned.
func download(t *testing.T, content io.ReadSeeker) (answer *http.Response, stop func(), ended chan struct{}) {
	t.Helper()
	stopping, cancel := context.WithCancel(t.Context())
	ended = make(chan struct{})
	conns := make(listener)
	srv := &http.Server{
		Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			defer close(ended)
			Serve(w, r, File{Name: "a.db.zst", Type: "application/zstd", ModTime: time.Now(), Content: content})
		}),
		BaseContext: func(net.Listener) context.Context { return eventstream.WithStop(context.Background(), stopping) },
	}
	go srv.Serve(conns)
	here, there := net.Pipe()
	conns <- there
	r := httptest.NewRequest(http.MethodGet, "http://nas/a", nil)
	if err := r.Write(here); err != nil {
		t.Fatal(err)
	}
	answer, err := http.ReadResponse(bufio.NewReader(here), r)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { cancel(); here.Close(); close(conns); srv.Close() })
	return answer, cancel, ended
}

var large = bytes.Repeat([]byte("tapeshelf"), 200_000)

// Somebody has a slow connection, or pauses the download for a night.
func TestNoTimeLimit(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		answer, _, _ := download(t, bytes.NewReader(large))
		var got []byte
		for part := make([]byte, 300_000); ; {
			n, err := io.ReadFull(answer.Body, part)
			got = append(got, part[:n]...)
			if err != nil {
				break
			}
			time.Sleep(8 * time.Hour)
		}
		if !bytes.Equal(got, large) || answer.ContentLength != int64(len(large)) {
			t.Errorf("%d bytes have arrived, %d were announced, want %d", len(got), answer.ContentLength, len(large))
		}
	})
}

// A download must not keep the server from stopping, also if the client reads nothing.
func TestEndsWithTheServer(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		answer, stop, ended := download(t, bytes.NewReader(large))
		synctest.Wait()
		select {
		case <-ended:
			t.Fatal("the download has ended by itself")
		default:
		}
		start := time.Now()
		stop()
		<-ended
		if waited := time.Since(start); waited > time.Second {
			t.Errorf("it took %v", waited)
		}
		if _, err := io.ReadAll(answer.Body); err == nil {
			t.Error("the client takes the part for the whole file")
		}
	})
}

// failing is a file on a share that goes away.
type failing struct{ *bytes.Reader }

func (f failing) Read(p []byte) (int, error) {
	if f.Len() < len(large)/2 {
		return 0, errors.New("the share is gone")
	}
	return f.Reader.Read(p)
}

// WriteTo hides the one of bytes.Reader, which would not call Read.
func (f failing) WriteTo(w io.Writer) (int64, error) {
	return io.Copy(w, struct{ io.Reader }{f})
}

func TestBrokenInTheMiddle(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		answer, _, _ := download(t, failing{bytes.NewReader(large)})
		if got, err := io.ReadAll(answer.Body); err == nil || len(got) < len(large)/4 || len(got) == len(large) {
			t.Errorf("%d bytes and %v, want an error in the middle", len(got), err)
		}
	})
}
