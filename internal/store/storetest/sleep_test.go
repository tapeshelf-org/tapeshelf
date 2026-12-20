package storetest

import (
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"modernc.org/libc"
)

// TestShortSleep has somebody who waits for a mutex while SQLite sleeps, and who has it. On
// the fake clock, the short sleep would never end.
func TestShortSleep(t *testing.T) {
	t.Parallel()
	for name, tt := range map[string]struct {
		microseconds int32
		contended    bool
		onClock      time.Duration // of the bubble
	}{
		"a lock of the WAL": {microseconds: 1, contended: true},
		"the longest retry": {microseconds: shortSleep - 1, contended: true},
		"a transaction":     {microseconds: shortSleep, onClock: time.Millisecond},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			synctest.Test(t, func(t *testing.T) {
				tls := libc.NewTLS()
				defer tls.Close()
				began := time.Now()
				var mu sync.Mutex
				mu.Lock()
				if tt.contended {
					go func() {
						mu.Lock()
						defer mu.Unlock()
					}()
				}
				sleepOf(fileSystem(tls))(tls, 0, tt.microseconds)
				mu.Unlock()
				if took := time.Since(began); took != tt.onClock {
					t.Errorf("the fake clock moved by %s, want %s", took, tt.onClock)
				}
			})
		})
	}
}
