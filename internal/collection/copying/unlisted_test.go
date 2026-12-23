package copying

import (
	"strings"
	"testing"

	"github.com/tapeshelf-org/tapeshelf/internal/library"
)

// A copy would lack the files that the catalog does not know, and nobody would hear of them.
func TestNoCopyOfATapeWithoutAList(t *testing.T) {
	with(t, func(t *testing.T, r *rig) {
		_, number := r.original()
		is := func(unlisted bool) *Plan {
			t.Helper()
			r.must(r.library.Change(t.Context(), func(tx *library.Tx) error { return tx.SetUnlisted(number, unlisted) }))
			p, err := r.kind.Plan(t.Context(), Request{Tape: number, Copy: 2})
			r.must(err)
			return p
		}
		p := is(true)
		if err := p.Refused(); p.Block != BlockSuspect || err == nil || !strings.Contains(err.Error(), "They would not be on the copy. Check "+number+" first") {
			t.Errorf("the plan has the block %q: %v", p.Block, err)
		}
		if _, err := r.queue(Request{Tape: number, Copy: 2}); err == nil {
			t.Error("the job is accepted")
		}
		if p := is(false); p.Refused() != nil {
			t.Errorf("after a check: %v", p.Refused())
		}
	})
}
