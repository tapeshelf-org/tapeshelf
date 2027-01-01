package lab

import (
	"bytes"
	"context"
	"encoding/csv"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/tapeshelf-org/tapeshelf/internal/tape/scsi"
)

// report is the directory with the files of one run:
//
//	report.json   everything that was measured, replaced after every step
//	summary.txt   the same for people, shorter
//	*.csv         the single measurements, written while the command runs
//	ltfs.log      the messages of the LTFS programs
type report struct {
	dir    string
	out    io.Writer // the terminal, which may show serial numbers
	redact *redactor
	// messages receives what the LTFS programs print.
	messages *messageLog
	// space limits the tables, logs and recordings. report.json and summary.txt are
	// replaced and not extended, so they only need a disk that is not full.
	space *space
	// stop ends the context of the command, and stopped waits for the watcher.
	stop    context.CancelCauseFunc
	stopped chan struct{}

	saying  sync.Mutex // the heartbeat speaks too
	mu      sync.Mutex
	content reportFile
	summary func() string
}

// reportFile is report.json.
type reportFile struct {
	Command   string     `json:"command"`
	Arguments []string   `json:"arguments"`
	Version   string     `json:"tapeshelf_version"`
	Started   time.Time  `json:"started"`
	Finished  *time.Time `json:"finished,omitempty"`
	// Status is "running" until the end. A report that says so after the end comes
	// from a run that was cut off, and contains what was measured until then.
	Status      string      `json:"status"`
	Error       string      `json:"error,omitempty"`
	Notes       []string    `json:"notes,omitempty"`
	Environment environment `json:"environment"`
	Target      *target     `json:"target,omitempty"`
	Results     any         `json:"results,omitempty"`
}

const (
	running     = "running"
	finished    = "finished"
	interrupted = "interrupted"
	failed      = "failed"
)

// newReport creates the report directory. results is what report.json shows
// under that name, and summary returns the text for people. The context that it
// returns also ends before a disk is full.
func (l *lab) newReport(ctx context.Context, command, dir string, results any, summary func() string) (context.Context, *report, error) {
	ours := dir == ""
	if ours {
		dir = filepath.Join(l.reports, time.Now().Format("2006-01-02-150405-")+strings.ReplaceAll(command, " ", "-"))
	}
	dir, err := filepath.Abs(dir)
	if err != nil {
		return ctx, nil, err
	}
	if err := os.MkdirAll(filepath.Dir(dir), 0o755); err != nil {
		return ctx, nil, err
	}
	ctx, stop := context.WithCancelCause(ctx)
	onReports := &space{dir: filepath.Dir(dir), free: l.freeSpace, limit: reportLimit, reserve: freeBesideReport, stop: stop}
	if err := onReports.check(); err != nil {
		return ctx, nil, err
	}
	err = os.Mkdir(dir, 0o755)
	for n, first := 2, dir; ours && errors.Is(err, fs.ErrExist); n++ {
		dir = fmt.Sprintf("%s-%d", first, n)
		err = os.Mkdir(dir, 0o755)
	}
	if err != nil {
		return ctx, nil, fmt.Errorf("the report needs a new directory: %w", err)
	}
	r := &report{dir: dir, out: l.out, redact: &redactor{}, space: onReports, stop: stop, stopped: make(chan struct{}), summary: summary, content: reportFile{
		Command: "tapeshelf lab " + command, Arguments: l.args, Version: l.version, Started: time.Now().UTC(), Status: running,
		Environment: l.environment(ctx), Results: results,
	}}
	if i := slices.Index(l.args, "--erase"); i >= 0 && i+1 < len(l.args) {
		r.redact.add(l.args[i+1])
	}
	for _, a := range l.args {
		if _, serial, ok := strings.Cut(a, "-erase="); ok {
			r.redact.add(serial)
		}
	}
	log, err := r.create("ltfs.log")
	if err != nil {
		return ctx, nil, err
	}
	r.messages = &messageLog{shared: &sharedLog{file: log, redact: r.redact, space: r.space}}
	r.say("The report goes to %s", dir)
	if err := errors.Join(r.save(), syncDir(filepath.Dir(dir))); err != nil {
		return ctx, nil, err
	}
	// LTFS keeps its messages in l.tmp while it runs.
	if err := os.MkdirAll(l.tmp, 0o755); err != nil {
		return ctx, nil, err
	}
	onTmp := &space{dir: l.tmp, free: l.freeSpace, reserve: freeBesideReport, stop: stop}
	go func() {
		defer close(r.stopped)
		watch(ctx, r.space, onTmp)
	}()
	return ctx, r, nil
}

func (r *report) create(name string) (*os.File, error) {
	return os.OpenFile(filepath.Join(r.dir, name), os.O_WRONLY|os.O_CREATE|os.O_EXCL|os.O_APPEND, 0o644)
}

// say prints a line on the terminal, with the time.
func (r *report) say(format string, args ...any) {
	r.saying.Lock()
	defer r.saying.Unlock()
	fmt.Fprintf(r.out, "%s  %s\n", time.Now().Format("15:04:05"), fmt.Sprintf(format, args...))
}

// note adds something that a reader of the report must know, and prints it.
func (r *report) note(format string, args ...any) {
	text := fmt.Sprintf(format, args...)
	r.change(func() { r.content.Notes = append(r.content.Notes, text) })
	r.say("Note: %s", text)
}

// change changes the results under the lock that save takes.
func (r *report) change(f func()) {
	r.mu.Lock()
	defer r.mu.Unlock()
	f()
}

// save replaces report.json and summary.txt by the current state. A crash leaves
// the old or the new files, never a half one.
func (r *report) save() error {
	r.mu.Lock()
	defer r.mu.Unlock()
	b, err := json.MarshalIndent(r.content, "", "  ")
	if err != nil {
		return err
	}
	text := fmt.Sprintf("%s %s\nstarted %s, %s\n", r.content.Command, strings.Join(r.content.Arguments, " "),
		r.content.Started.Format(time.RFC3339), r.content.Status)
	if r.content.Error != "" {
		text += "error: " + r.content.Error + "\n"
	}
	for _, n := range r.content.Notes {
		text += "note: " + n + "\n"
	}
	text += "\n" + r.summary()
	return errors.Join(r.replace("report.json", r.redact.cleanJSON(append(b, '\n'))), r.replace("summary.txt", r.redact.clean([]byte(text))), syncDir(r.dir))
}

func (r *report) replace(name string, content []byte) error {
	path := filepath.Join(r.dir, name)
	f, err := os.Create(path + ".new")
	if err != nil {
		return err
	}
	_, err = f.Write(content)
	if err := errors.Join(err, f.Sync(), f.Close()); err != nil {
		return err
	}
	return os.Rename(path+".new", path)
}

// finish writes the last state of the report and returns err.
func (r *report) finish(ctx context.Context, err error) error {
	if cause := context.Cause(ctx); errors.Is(cause, errSpace) {
		err = cause // the rest follows from it
	}
	interruption := ctx.Err() != nil && !errors.Is(err, errSpace)
	r.stop(nil)
	<-r.stopped
	r.change(func() {
		now := time.Now().UTC()
		r.content.Finished = &now
		switch {
		case err == nil:
			r.content.Status = finished
		case interruption:
			r.content.Status, r.content.Error = interrupted, err.Error()
		default:
			r.content.Status, r.content.Error = failed, err.Error()
		}
	})
	err = errors.Join(err, r.save(), r.messages.shared.close())
	fmt.Fprintf(r.out, "\n%s\nThe report is in %s\nSend the whole directory back; it contains no serial numbers.\n", r.summary(), r.dir)
	return err
}

// syncDir makes the names in a directory durable.
func syncDir(dir string) error {
	f, err := os.Open(dir)
	if err != nil {
		return err
	}
	return errors.Join(f.Sync(), f.Close())
}

// table is a CSV file that grows while the command runs.
type table struct {
	mu      sync.Mutex
	f       *os.File
	redact  *redactor
	space   *space
	columns int
	synced  time.Time
}

func (r *report) table(name string, columns ...string) (*table, error) {
	f, err := r.create(name)
	if err != nil {
		return nil, err
	}
	_, err = f.WriteString(strings.Join(columns, ",") + "\n")
	return &table{f: f, redact: r.redact, space: r.space, columns: len(columns), synced: time.Now()}, err
}

// syncEvery limits what a power cut takes from a table.
const syncEvery = 5 * time.Second

func (t *table) add(cells ...any) error {
	if len(cells) != t.columns {
		return fmt.Errorf("%s: %d cells for %d columns", t.f.Name(), len(cells), t.columns)
	}
	row := make([]string, len(cells))
	for i, c := range cells {
		if c != nil {
			row[i] = fmt.Sprint(c)
		}
	}
	var line bytes.Buffer
	w := csv.NewWriter(&line)
	if err := w.Write(row); err != nil {
		return err
	}
	w.Flush()
	t.mu.Lock()
	defer t.mu.Unlock()
	if err := t.space.take(int64(line.Len())); err != nil {
		return err
	}
	if _, err := t.f.Write(t.redact.clean(line.Bytes())); err != nil {
		return err
	}
	if time.Since(t.synced) < syncEvery {
		return nil
	}
	t.synced = time.Now()
	return t.f.Sync()
}

func (t *table) close() error {
	t.mu.Lock()
	defer t.mu.Unlock()
	return errors.Join(t.f.Sync(), t.f.Close())
}

// redactor replaces private values by X in everything that goes into a report,
// as tools/scsiredact does in recorded commands. A value is private from the
// moment when it is added.
type redactor struct {
	mu     sync.Mutex
	values []string
}

// shortestSecret keeps a name such as "A" from destroying the report. The reports
// have no field for such a name anyway.
const shortestSecret = 4

func (r *redactor) add(values ...string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	for _, v := range values {
		v = strings.TrimSpace(v)
		if len(v) < shortestSecret {
			continue
		}
		r.values = append(r.values, v)
		if quoted, err := json.Marshal(v); err == nil {
			r.values = append(r.values, string(quoted[1:len(quoted)-1]))
		}
	}
	slices.SortFunc(r.values, func(a, b string) int { return len(b) - len(a) })
}

// addCartridge adds what names a tape, except the names that the lab commands
// give.
func (r *redactor) addCartridge(c scsi.Cartridge) {
	r.add(c.Serial)
	if c.VolumeName != volumeName {
		r.add(c.VolumeName)
	}
	if !strings.HasPrefix(c.Barcode, labBarcode) {
		r.add(c.Barcode)
	}
}

func (r *redactor) clean(b []byte) []byte {
	r.mu.Lock()
	defer r.mu.Unlock()
	for _, v := range r.values {
		b = bytes.ReplaceAll(b, []byte(v), bytes.Repeat([]byte("X"), utf8.RuneCountInString(v)))
	}
	return b
}

// cleanJSON is clean for indented JSON. It leaves the names of the fields alone,
// because a tape may be called "target".
func (r *redactor) cleanJSON(b []byte) []byte {
	var out bytes.Buffer
	for line := range bytes.Lines(b) {
		if name, value, ok := bytes.Cut(line, []byte(`": `)); ok {
			out.Write(name)
			out.WriteString(`": `)
			line = value
		}
		out.Write(r.clean(line))
	}
	return out.Bytes()
}

// messageLog is a slog.Handler that writes the messages of the LTFS programs to a
// file and remembers the warnings and errors with their times.
type messageLog struct {
	shared *sharedLog
	attrs  []slog.Attr
}

type sharedLog struct {
	mu     sync.Mutex
	file   *os.File
	redact *redactor
	space  *space
	// waiting has the lines from before the serial numbers of the drive and the
	// tape were known. After that, known is true.
	waiting  []byte
	known    bool
	problems []problem
}

// problem is a warning or an error of LTFS.
type problem struct {
	at   time.Time
	ID   string `json:"id"`
	Text string `json:"text"`
}

// harmless are messages that the directory backend prints as errors at every
// start.
var harmless = []string{"30061E"}

func (m *messageLog) Enabled(context.Context, slog.Level) bool { return true }

func (m *messageLog) Handle(_ context.Context, r slog.Record) error {
	var id string
	var line strings.Builder
	fmt.Fprintf(&line, "%s %-5s %s", r.Time.UTC().Format("2006-01-02T15:04:05.000Z"), r.Level, r.Message)
	write := func(a slog.Attr) bool {
		if a.Key == "ltfs_message" {
			id = a.Value.String()
		}
		fmt.Fprintf(&line, " %s=%v", a.Key, a.Value)
		return true
	}
	for _, a := range m.attrs {
		write(a)
	}
	r.Attrs(write)
	line.WriteString("\n")

	s := m.shared
	s.mu.Lock()
	defer s.mu.Unlock()
	if r.Level >= slog.LevelWarn && !slices.Contains(harmless, id) && len(s.problems) < 1000 {
		s.problems = append(s.problems, problem{r.Time, id, r.Message})
	}
	if s.file == nil {
		return nil // the command is over
	}
	if s.waiting = append(s.waiting, line.String()...); !s.known {
		return nil
	}
	return s.flush()
}

// secretsKnown lets the messages into the file. The caller has told the redactor
// what to remove.
func (s *sharedLog) secretsKnown() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.known = true
	return s.flush()
}

func (s *sharedLog) flush() error {
	err := s.space.take(int64(len(s.waiting)))
	if err == nil {
		_, err = s.file.Write(s.redact.clean(s.waiting))
	}
	s.waiting = nil
	return err
}

func (m *messageLog) WithAttrs(attrs []slog.Attr) slog.Handler {
	return &messageLog{m.shared, append(slices.Clip(m.attrs), attrs...)}
}

func (m *messageLog) WithGroup(string) slog.Handler { return m }

// between returns the warnings and errors from a period.
func (s *sharedLog) between(from, to time.Time) []problem {
	s.mu.Lock()
	defer s.mu.Unlock()
	var found []problem
	for _, p := range s.problems {
		if !p.at.Before(from) && p.at.Before(to) {
			found = append(found, p)
		}
	}
	return found
}

func (s *sharedLog) close() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.file == nil {
		return nil
	}
	if !s.known && len(s.waiting) > 0 {
		s.waiting = []byte("The messages are left out, because they can contain serial numbers that this command did not learn.\n")
	}
	err := errors.Join(s.flush(), s.file.Sync(), s.file.Close())
	s.file = nil
	return err
}
