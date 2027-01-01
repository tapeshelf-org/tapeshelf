package library_test

import (
	"testing"
	"testing/synctest"
	"time"

	"github.com/tapeshelf-org/tapeshelf/internal/library"
)

// The owner agrees once that jobs add to the only copy of files, and only for this tape.
func TestAgreeToAdd(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		s := newShelf(t)
		s.write(ps5(0, 1))
		s.write(ps5(0, 1))
		if at := s.tape("T001").AddingAgreedAt; at != nil {
			t.Errorf("nobody has agreed, and the tape says %v", at)
		}
		agree := func() { s.do(func(t *library.Tx) error { return t.AgreeToAdd("T001") }) }
		now := time.Now()
		agree()
		time.Sleep(time.Hour)
		agree() // a second answer does not change when that was
		if at := s.tape("T001").AddingAgreedAt; at == nil || !at.Equal(now) {
			t.Errorf("T001 has %v, want %v", at, now)
		}
		if at := s.tape("T002").AddingAgreedAt; at != nil {
			t.Errorf("nobody has agreed for T002, and it has %v", at)
		}
	})
}
