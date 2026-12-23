package demo

import (
	"encoding/json"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"testing/synctest"
	"time"
)

// publicDemo is the demo with a limit for the month. Each answer has as many bytes as its path says.
type publicDemo struct {
	t   *testing.T
	dir string
	log strings.Builder

	month *Month
	h     http.Handler
}

func onFakeClock(t *testing.T, test func(d *publicDemo)) {
	t.Helper()
	synctest.Test(t, func(t *testing.T) { // begins on 2000-01-01
		test(&publicDemo{t: t, dir: t.TempDir()})
	})
}

// start is also a new start after a crash, because nothing stops the one before.
func (d *publicDemo) start() {
	d.month = OpenMonth(slog.New(slog.NewTextHandler(&d.log, nil)), d.dir)
	d.h = Limited(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/healthz" {
			healthz(w, r)
			return
		}
		w.Write([]byte("a page"))
	}), d.month, "")
}

func (d *publicDemo) get(path string) *httptest.ResponseRecorder {
	rec := httptest.NewRecorder()
	d.h.ServeHTTP(rec, httptest.NewRequest("GET", path, nil))
	return rec
}

func (d *publicDemo) open(when string) {
	d.t.Helper()
	if rec := d.get("/"); rec.Code != http.StatusOK || rec.Body.String() != "a page" {
		d.t.Errorf("%s: %d %s", when, rec.Code, rec.Body)
	}
}

func (d *publicDemo) closed(when, words string) {
	d.t.Helper()
	if rec := d.get("/"); rec.Code != http.StatusServiceUnavailable || !strings.Contains(rec.Body.String(), words) || strings.Contains(rec.Body.String(), "a page") {
		d.t.Errorf("%s: %d %s", when, rec.Code, rec.Body)
	}
	if rec := d.get("/healthz"); rec.Code != http.StatusOK {
		d.t.Errorf("%s: /healthz: %d", when, rec.Code)
	}
}

func (d *publicDemo) file() string { return filepath.Join(d.dir, monthFile) }

func (d *publicDemo) write(content string) {
	d.t.Helper()
	if err := os.WriteFile(d.file(), []byte(content), 0o600); err != nil {
		d.t.Fatal(err)
	}
}

// saved returns what the file says.
func (d *publicDemo) saved() (month string, bytes int64) {
	d.t.Helper()
	month, bytes, err := readMonth(d.file())
	if err != nil {
		d.t.Fatal(err)
	}
	return month, bytes
}

func (d *publicDemo) logged(words string) {
	d.t.Helper()
	if !strings.Contains(d.log.String(), words) {
		d.t.Errorf("the log does not say %q:\n%s", words, &d.log)
	}
}

func TestTheDemoClosesUntilTheMonthEnds(t *testing.T) {
	onFakeClock(t, func(d *publicDemo) {
		time.Sleep(10 * 24 * time.Hour)
		d.start()
		d.open("at the start")
		d.month.count(monthLimit - int(d.month.sent) - answerCosts - 10)
		d.open("with the last bytes")
		d.closed("after the limit", "closed until February 1, 2000")
		rec := d.get("/")
		if body := rec.Body.String(); !strings.Contains(body, `href="https://github.com/tapeshelf-org/tapeshelf"`) || len(body) > 1000 {
			t.Errorf("the page has %d bytes: %s", len(body), body)
		}
		if got := rec.Header().Get("Retry-After"); got != "1814401" { // 21 days
			t.Errorf("Retry-After: %s", got)
		}
		d.logged("has used up its traffic")

		d.month.Close()
		d.start()
		d.closed("after a new start in the same month", "February 1, 2000")

		time.Sleep(21*24*time.Hour - time.Second)
		d.closed("in the last second", "February 1, 2000")
		time.Sleep(time.Second)
		d.open("in the new month")
		if month, bytes := d.saved(); month != "2000-02" || bytes > 2*countAhead {
			t.Errorf("the file says %s, %d", month, bytes)
		}
		d.month.Close()
	})
}

// The month can also end while nothing runs.
func TestANewMonthBeginsAtAStart(t *testing.T) {
	onFakeClock(t, func(d *publicDemo) {
		d.start()
		d.month.count(monthLimit)
		d.month.Close()
		time.Sleep(31 * 24 * time.Hour)
		d.start()
		d.open("in the new month")
		d.month.Close()
	})
}

func TestTheCountSurvivesAStop(t *testing.T) {
	onFakeClock(t, func(d *publicDemo) {
		d.start()
		for range 10 {
			d.open("a page")
		}
		d.month.Close()
		if month, bytes := d.saved(); month != "2000-01" || bytes != 10*(answerCosts+6) { // 6% of 6 bytes are 0
			t.Errorf("the file says %s, %d", month, bytes)
		}
		d.start()
		d.open("after the stop")
		d.month.Close()
		if _, bytes := d.saved(); bytes != 11*(answerCosts+6) {
			t.Errorf("after another page, the file says %d", bytes)
		}
	})
}

// The file always says at least as much as was sent, and at most countAhead more. It is not
// written for each answer.
func TestACrashLosesNothing(t *testing.T) {
	onFakeClock(t, func(d *publicDemo) {
		d.start()
		written, last := 0, os.FileInfo(nil)
		for sent := 0; sent < 5*countAhead; {
			const n = countAhead / 100
			d.month.count(n)
			sent += n
			if _, bytes := d.saved(); bytes < int64(sent) || bytes > int64(sent)+countAhead {
				t.Fatalf("after %d bytes, the file says %d", sent, bytes)
			}
			info, err := os.Stat(d.file())
			if err != nil {
				t.Fatal(err)
			}
			if last == nil || !os.SameFile(info, last) {
				written++
			}
			last = info
		}
		if written > 6 {
			t.Errorf("the file was written %d times", written)
		}
		_, before := d.saved()
		d.start()
		if d.month.sent != before {
			t.Errorf("after a crash, the count is %d, want %d", d.month.sent, before)
		}
		// Many crashes use up the month, but do not extend it.
		d.write(`{"month":"2000-01","bytes":99000000000}`)
		for range 11 {
			d.start()
			d.get("/")
		}
		d.closed("after many crashes", "February 1, 2000")
	})
}

func TestADamagedFileCountsAsUsedUp(t *testing.T) {
	number := func(month string, bytes any) string {
		content, _ := json.Marshal(map[string]any{"month": month, "bytes": bytes})
		return string(content)
	}
	for name, content := range map[string]string{
		"empty":            "",
		"cut off":          `{"month":"2000-01","by`,
		"without a number": `{"month":"2000-01"}`,
		"a negative one":   number("2000-01", -5),
		"a text":           number("2000-01", "many"),
		"no month":         number("January", 5),
	} {
		t.Run(name, func(t *testing.T) {
			onFakeClock(t, func(d *publicDemo) {
				d.write(content)
				d.start()
				d.closed("with the damaged file", "February 1, 2000")
				d.logged("cannot be read")
				d.month.Close()
				// Not for ever, also if nothing runs when the month ends.
				time.Sleep(31 * 24 * time.Hour)
				d.start()
				d.open("in the next month")
				d.month.Close()
			})
		})
	}
	t.Run("a folder", func(t *testing.T) {
		onFakeClock(t, func(d *publicDemo) {
			if err := os.Mkdir(d.file(), 0o700); err != nil {
				t.Fatal(err)
			}
			d.start()
			d.closed("with a folder in its place", "February 1, 2000")
			d.logged("cannot be read")
			d.logged("cannot be written")
		})
	})
}

func TestAMissingFileBeginsAtZero(t *testing.T) {
	onFakeClock(t, func(d *publicDemo) {
		d.start()
		d.logged("there is no count of the traffic yet")
		if _, bytes := d.saved(); bytes != 0 { // written before the first answer
			t.Errorf("the file says %d", bytes)
		}
		d.open("at the first start")
		d.month.Close()
	})
}

func TestTheDemoIsClosedWhileTheCountCannotBeWritten(t *testing.T) {
	onFakeClock(t, func(d *publicDemo) {
		volume := d.dir
		d.dir = filepath.Join(volume, "missing")
		d.start()
		d.closed("without the folder", "Something is wrong")
		d.logged("cannot be written")
		if err := os.Mkdir(d.dir, 0o700); err != nil {
			t.Fatal(err)
		}
		d.closed("before it tries again", "Something is wrong")
		time.Sleep(saveAgain)
		d.open("with the folder")
		d.logged("can be written again")

		// It breaks while the demo runs. What the file says may still be sent.
		if err := os.RemoveAll(d.dir); err != nil {
			t.Fatal(err)
		}
		d.month.count(countAhead)
		d.closed("after the folder is gone", "Something is wrong")
		tries := strings.Count(d.log.String(), "cannot be written")
		for range 40 {
			d.get("/")
		}
		if now := strings.Count(d.log.String(), "cannot be written"); now != tries {
			t.Errorf("40 requests led to %d tries", now-tries)
		}
	})
}

// If the clock goes back over the end of a month, the count goes on. Otherwise each jump
// would give another month.
func TestAClockThatGoesBackBeginsNoMonth(t *testing.T) {
	onFakeClock(t, func(d *publicDemo) {
		d.write(`{"month":"2000-02","bytes":99999999999}`)
		d.start()
		d.logged("a month that has not begun")
		d.closed("in the month before", "March 1, 2000")
		time.Sleep(31 * 24 * time.Hour)
		d.closed("when that month begins", "March 1, 2000")
		time.Sleep(29 * 24 * time.Hour)
		d.open("when it has ended")
		d.month.Close()
	})
}
