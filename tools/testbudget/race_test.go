package main

import (
	"testing"
	"testing/synctest"
	"time"
)

// TestTimersOfABubble crashes the test binary with a Go whose race detector cannot be used
// with the fake clock, which is every one before 1.27 (go.dev/issue/76691): timers of a bubble
// that fire at the same time then share memory of the detector. Without this test, the crash
// comes now and then, in any package. "Gating tiers" in AGENTS.md has more.
func TestTimersOfABubble(t *testing.T) {
	t.Parallel()
	for range 20 {
		synctest.Test(t, func(*testing.T) {
			for range 100 {
				time.AfterFunc(time.Second, func() { time.AfterFunc(0, func() {}) })
			}
			time.Sleep(2 * time.Second)
		})
	}
}
