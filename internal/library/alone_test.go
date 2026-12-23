package library

import (
	"cmp"
	"testing"
	"testing/synctest"
	"time"

	"github.com/tapeshelf-org/tapeshelf/internal/catalog"
)

// An answer that took long is good for a while when only what is on the tapes has changed, as while a job
// writes. When a tape is lost or comes back, it is never good.
func TestWhenAKeptAnswerIsGood(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		quick := keptAnswer{question: question{"tapes", "files", "elsewhere"}, at: time.Now(), took: 100 * time.Millisecond}
		slow, found := quick, quick
		slow.took = time.Second
		found.beside = []catalog.Beside{{}}
		// An empty field is as before.
		check := func(when string, k keptAnswer, now question, want bool) {
			t.Helper()
			now = question{cmp.Or(now.tapes, "tapes"), cmp.Or(now.files, "files"), cmp.Or(now.elsewhere, "elsewhere")}
			if got := k.good(now); got != want {
				t.Errorf("%s: good is %t, want %t", when, got, want)
			}
		}
		check("nothing has changed", quick, question{}, true)
		check("more files, and it is quick to look", quick, question{files: "more"}, false)
		check("more files", slow, question{files: "more"}, true)
		check("more files on another tape", quick, question{elsewhere: "more"}, true)
		check("more files on another tape, which can have what was found", found, question{elsewhere: "more"}, false)
		check("a tape is lost", slow, question{tapes: "others"}, false)
		time.Sleep(50 * time.Second)
		check("more files, and some time later", slow, question{files: "more"}, false)
		check("nothing has changed since", slow, question{}, true)
	})
}
