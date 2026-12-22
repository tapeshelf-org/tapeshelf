package demo

import (
	"encoding/json"
	"errors"
	"fmt"
	"html/template"
	"io/fs"
	"log/slog"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"sync"
	"time"
)

const (
	// monthLimit is what the public demo sends in a calendar month, in UTC.
	monthLimit = 100_000_000_000
	// countAhead is how much the file says more than what was sent, so that it is written only
	// once for that much. After a crash, so much counts as sent although it was not.
	countAhead = 100_000_000
	// saveAgain is how long the demo stays closed at least when the file cannot be written.
	saveAgain = time.Minute

	monthFormat = "2006-01"
	monthFile   = "month.json"
)

// Month counts what the public demo sends in a calendar month, and closes it after monthLimit
// until the month ends, because Fly.io has no limit for spending. The count is in a file, so
// it survives a stop, a crash and a new version.
//
// Whatever goes wrong leads to less traffic, never to more: a file that cannot be understood
// counts as a month that is used up, and while the count cannot be written, the demo is closed.
// Only a missing file is a new beginning, because the first start has none.
//
// It is safe for concurrent use. A nil Month never closes.
type Month struct {
	log *slog.Logger
	dir string

	mu     sync.Mutex
	month  string // such as 2026-12; it never goes back, also when the clock does
	sent   int64
	saved  int64     // what the file says; the demo sends no more than that
	broken bool      // the file could not be written
	retry  time.Time // when to try it again
	told   string    // the month for which the log says that it is used up
}

// savedMonth is the content of the file.
type savedMonth struct {
	Month string `json:"month"`
	Bytes *int64 `json:"bytes"`
}

// OpenMonth reads the count in dir, and writes it back at once, so that the log says at the
// start whether that works. The caller must call Close.
func OpenMonth(log *slog.Logger, dir string) *Month {
	m := &Month{log: log, dir: dir, month: time.Now().UTC().Format(monthFormat)}
	month, sent, err := readMonth(m.path())
	switch {
	case err == nil:
		if month > m.month {
			log.Warn("the count of the traffic is for a month that has not begun; it goes on until that month ends", "month", month, "file", m.path())
		}
		m.month, m.sent = month, sent
	case errors.Is(err, fs.ErrNotExist):
		log.Warn("there is no count of the traffic yet, so it begins at 0", "file", m.path())
	default:
		m.sent = monthLimit
		log.Error("the count of the traffic cannot be read, so this month counts as used up; delete the file to begin at 0", "file", m.path(), "error", err)
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	m.begin()
	m.save(m.sent)
	log.Info("the public demo counts its traffic", "month", m.month, "bytes", m.sent, "limit", int64(monthLimit))
	return m
}

func (m *Month) path() string { return filepath.Join(m.dir, monthFile) }

func readMonth(path string) (string, int64, error) {
	content, err := os.ReadFile(path)
	if err != nil {
		return "", 0, err
	}
	var s savedMonth
	if err := json.Unmarshal(content, &s); err != nil {
		return "", 0, err
	}
	if _, err := time.Parse(monthFormat, s.Month); err != nil {
		return "", 0, err
	}
	if s.Bytes == nil || *s.Bytes < 0 {
		return "", 0, errors.New("it has no number of bytes")
	}
	return s.Month, *s.Bytes, nil
}

// Close writes how much was really sent.
func (m *Month) Close() {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.save(m.sent)
	m.log.Info("the public demo has counted its traffic", "month", m.month, "bytes", m.sent)
}

// count adds n bytes. They may be sent only after that.
func (m *Month) count(n int) {
	if m == nil {
		return
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	m.begin()
	m.sent += int64(n)
	if m.broken && time.Now().Before(m.retry) {
		return
	}
	if m.broken || m.sent > m.saved {
		m.save(m.sent + countAhead)
	}
	if m.sent >= monthLimit && m.told != m.month {
		m.told = m.month
		m.log.Warn("the public demo has used up its traffic and is closed", "month", m.month, "until", m.end())
	}
}

// closed returns whether the demo is closed, and until when. The time is zero if nobody knows.
func (m *Month) closed() (time.Time, bool) {
	if m == nil {
		return time.Time{}, false
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.sent >= monthLimit {
		return m.end(), true
	}
	return time.Time{}, m.broken
}

// begin starts a new month if there is one. The caller holds mu.
func (m *Month) begin() {
	// The text of a later month is greater. If the clock was wrong and goes back, the count
	// goes on, because otherwise each jump over the end of a month would begin a new one.
	if now := time.Now().UTC().Format(monthFormat); now > m.month {
		m.month, m.sent, m.saved = now, 0, 0
	}
}

// end returns when the month ends. The caller holds mu.
func (m *Month) end() time.Time {
	first, _ := time.Parse(monthFormat, m.month) // m.month is always from Format or checked
	return first.AddDate(0, 1, 0)
}

// save writes the file, in a way that a crash leaves either the old or the new one. The caller
// holds mu.
func (m *Month) save(sent int64) {
	err := m.write(sent)
	if err != nil {
		m.broken, m.retry = true, time.Now().Add(saveAgain)
		m.log.Error("the count of the traffic cannot be written, so the public demo is closed until it can", "file", m.path(), "error", err)
		return
	}
	if m.broken {
		m.log.Info("the count of the traffic can be written again", "file", m.path())
	}
	m.broken, m.saved = false, sent
}

func (m *Month) write(sent int64) error {
	content, err := json.Marshal(savedMonth{m.month, &sent})
	if err != nil {
		return err
	}
	next := m.path() + ".new"
	f, err := os.Create(next)
	if err != nil {
		return err
	}
	_, err = f.Write(append(content, '\n'))
	if err := errors.Join(err, f.Sync(), f.Close()); err != nil {
		return err
	}
	if err := os.Rename(next, m.path()); err != nil {
		return err
	}
	dir, err := os.Open(m.dir)
	if err != nil {
		return err
	}
	if err := errors.Join(dir.Sync(), dir.Close()); err != nil {
		return fmt.Errorf("the folder: %w", err)
	}
	return nil
}

// closedPage is short and needs no other file, because it is sent often when the demo is closed.
var closedPage = template.Must(template.New("closed").Parse(`<!doctype html>
<html lang="en"><meta charset="utf-8"><meta name="viewport" content="width=device-width">
<title>The tapeshelf demo is closed</title>
<h1>The demo is closed{{with .}} until {{.}}{{end}}</h1>
{{if .}}<p>It had so many visitors that it has used up its traffic for this month. It opens again on {{.}}, at 00:00 UTC.</p>
{{else}}<p>Something is wrong with its server. Please try again later.</p>
{{end}}<p>tapeshelf itself, with pictures and instructions, is at <a href="https://github.com/tapeshelf-org/tapeshelf">github.com/tapeshelf-org/tapeshelf</a>.</p>
</html>
`))

// sayClosed answers with closedPage. until is zero if nobody knows when the demo opens again.
func sayClosed(w http.ResponseWriter, until time.Time) {
	day, wait := "", saveAgain
	if !until.IsZero() {
		day, wait = until.Format("January 2, 2006"), time.Until(until)
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Retry-After", strconv.Itoa(int(wait/time.Second)+1))
	w.WriteHeader(http.StatusServiceUnavailable)
	closedPage.Execute(w, day) // fails only when the client is gone
}
