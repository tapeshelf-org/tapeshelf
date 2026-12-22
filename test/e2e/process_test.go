package e2e

import (
	"bufio"
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log/slog"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/tapeshelf-org/tapeshelf/internal/api"
	"github.com/tapeshelf-org/tapeshelf/internal/app"
	"github.com/tapeshelf-org/tapeshelf/internal/config"
	"github.com/tapeshelf-org/tapeshelf/internal/events"
	"github.com/tapeshelf-org/tapeshelf/internal/job/jobtest"
	"github.com/tapeshelf-org/tapeshelf/internal/notify"
	"github.com/tapeshelf-org/tapeshelf/internal/preview"
	"github.com/tapeshelf-org/tapeshelf/internal/server"
	"github.com/tapeshelf-org/tapeshelf/internal/setup/setuptest"
	"github.com/tapeshelf-org/tapeshelf/internal/storage"
	"github.com/tapeshelf-org/tapeshelf/internal/store"
	"github.com/tapeshelf-org/tapeshelf/internal/store/gen"
	"github.com/tapeshelf-org/tapeshelf/internal/store/storetest"
	"github.com/tapeshelf-org/tapeshelf/internal/tape/drives"
)

// process is one run of the application, from its start to its end.
type process struct {
	s *scenario
	// dir has everything on the disk of the server: data, staging and backup.
	dir    string
	config *config.Config
	store  *store.Store
	// previews are nil unless the scenario has a maker.
	previews *store.Previews
	client   *http.Client

	quit   context.CancelFunc // nil before start and after stop
	result chan error

	// power ends at a power cut. Nothing that this process does after that counts.
	power    context.Context
	dark     context.CancelFunc
	cutting  atomic.Bool
	afterCut error // of losePower, before power ends
	// nas is cut with the power, so that the process, which goes on until it is stopped,
	// changes nothing on the NAS any more.
	nas storage.Power
	// backupCut is the next write step of a backup at which the whole house loses power.
	backupCut atomic.Pointer[backupCut]
}

type backupCut struct {
	step string
	// skip lets the first write reach the NAS before the next one cuts the power.
	skip atomic.Int64
}

func newProcess(s *scenario, dir string) *process {
	s.t.Helper()
	for _, sub := range []string{"data", "staging", "backup"} {
		s.must(os.MkdirAll(filepath.Join(dir, sub), 0o755))
	}
	p := &process{s: s, dir: dir, result: make(chan error, 1)}
	p.power, p.dark = context.WithCancel(s.t.Context())
	var err error
	p.config, err = config.Load(append([]string{
		"TAPESHELF_DATA_DIR=" + filepath.Join(dir, "data"),
		"TAPESHELF_STAGING_DIR=" + filepath.Join(dir, "staging"),
		"TAPESHELF_BACKUP_DIR=" + cmp.Or(s.backupDir, filepath.Join(dir, "backup")),
		"TAPESHELF_STORAGE_DIR=" + s.nas.root,
	}, s.env...))
	s.must(err)
	p.store = storetest.Open(s.t, p.config.DataDir.Value)
	if s.maker != nil {
		p.previews, _, err = store.OpenPreviews(s.t.Context(), p.config.DataDir.Value)
		s.must(err)
	}
	return p
}

// acceptDrive gives the first drive the role all, as the only drive of a new instance gets it by
// itself.
func (p *process) acceptDrive() {
	p.s.must(p.store.WriteTx(p.s.t.Context(), func(q *gen.Queries) error {
		i, role := p.s.drives[0].Info(), string(drives.RoleAll)
		_, err := q.AddDrive(p.s.t.Context(), gen.AddDriveParams{
			Serial: i.Serial, Vendor: i.Vendor, Model: i.Model, Firmware: i.Firmware, Device: i.Device,
			Generation: int64(i.Generation), Simulated: 1, Role: &role, AddedAt: time.Now().Unix(),
		})
		return err
	}))
}

// endSetup is what both buttons at the end of the wizard do.
func (p *process) endSetup() { setuptest.Done(p.s.t, p.store, events.New()) }

// start runs the application as cmd/tapeshelf does, but with connections in memory:
// the fake clock stands still while somebody waits for a real one. It returns when the
// application has looked for its drives and has begun with whatever it does by itself.
func (p *process) start() {
	p.s.t.Helper()
	defer jobtest.Settle()
	ln := &memoryListener{conns: make(chan net.Conn), closed: make(chan struct{})}
	p.client = &http.Client{Transport: &http.Transport{DialContext: ln.dial}}
	p.s.listener.Store(ln)
	ctx, quit := context.WithCancel(p.s.t.Context())
	p.quit = quit
	boot := fmt.Sprint("boot ", p.s.cuts)
	var previews *server.Previews
	if p.previews != nil {
		previews = &server.Previews{
			Store: p.previews, Check: func(context.Context) error { return nil }, New: func() preview.Maker { return p.s.maker },
			CheckEntries: func(context.Context) error { return nil }, MakeEntry: p.s.picture, EntriesAtOnce: 3,
		}
	}
	var sender notify.Sender
	if p.s.told != nil {
		sender = p.s.told
	}
	go func() {
		p.result <- server.Run(ctx, server.Options{
			Previews: previews, Sender: sender,
			Log: slog.New(slog.NewTextHandler(p, &slog.HandlerOptions{ReplaceAttr: onlyTheTime})), Config: p.config, Store: p.store, Listener: ln,
			Versions:     app.Versions{Tapeshelf: "e2e", LTFS: "simulated"},
			Boot:         boot,
			Drives:       p.s.connected,
			DialExporter: p.s.dialExporter,
			Small:        p.s.smallDisks(),
			Power:        &p.nas,
			BeforeBackupStep: func(use, step string) {
				if at := p.backupCut.Load(); use == "write" && at != nil && step == at.step && at.skip.Add(-1) < 0 && p.backupCut.CompareAndSwap(at, nil) {
					p.losePower()
				}
			},
		})
	}()
}

func (s *scenario) dialExporter(ctx context.Context, network, address string) (net.Conn, error) {
	if s.exporter != nil {
		return s.exporter.Dial(ctx, network, address)
	}
	var real net.Dialer
	return real.DialContext(ctx, network, address)
}

// stop ends the application as SIGTERM does, and waits for it. A second call does
// nothing.
func (p *process) stop() error {
	if p.quit == nil {
		return nil
	}
	p.client.CloseIdleConnections()
	// If a query sleeps because it met a write, and its context ends, database/sql waits for it
	// with a mutex. The fake clock stands still meanwhile, so the query would sleep for ever.
	jobtest.Settle()
	p.quit()
	p.quit = nil
	err := <-p.result
	if p.previews != nil {
		err = errors.Join(err, p.previews.Close())
	}
	return errors.Join(err, p.store.Close())
}

// next is the directory for the process after a power cut.
func (p *process) next() string {
	var n int
	fmt.Sscanf(filepath.Base(p.dir), "run%d", &n)
	return filepath.Join(filepath.Dir(p.dir), fmt.Sprintf("run%d", n+1))
}

// losePower is the moment of a power cut. It can come from a goroutine of the
// application in the middle of a write, which goes on only when this returns. The
// process cannot be killed there, so it loses everything instead: its drives are
// off, and the next process works with a copy of its files as they are now.
//
// Nobody can commit meanwhile, so the copy is what SQLite finds after a real power
// cut: every transaction that was committed, and nothing of the others. Of other
// files, everything is there that was written, also what was not synced. The NAS
// stays as it is from then on: the process can change nothing there any more, so the
// next one finds the files as a real power cut would have left them.
func (p *process) losePower() {
	if !p.cutting.CompareAndSwap(false, true) {
		return // this is the next drive, or the power is off already
	}
	defer p.dark()
	p.afterCut = p.store.WriteTx(context.WithoutCancel(p.power), func(*gen.Queries) error {
		p.nas.Cut()
		for _, d := range p.s.drives {
			d.PowerOff()
		}
		return copyFiles(p.dir, p.next())
	})
	p.s.log.add("-- power cut --")
}

// onlyTheTime makes the log as short as that of a job, with the same times.
func onlyTheTime(_ []string, a slog.Attr) slog.Attr {
	if a.Key == slog.TimeKey {
		return slog.String(a.Key, a.Value.Time().UTC().Format(time.TimeOnly))
	}
	return a
}

// Write takes a line of the log. What the process says after a power cut never
// happened.
func (p *process) Write(line []byte) (int, error) {
	if !p.cutting.Load() {
		p.s.log.add(string(line))
	}
	return len(line), nil
}

func copyFiles(from, to string) error {
	return filepath.WalkDir(from, func(name string, d fs.DirEntry, err error) error {
		gone := func(err error) bool { return errors.Is(err, fs.ErrNotExist) } // a temporary file
		if gone(err) {
			return nil
		}
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(from, name)
		if err != nil {
			return err
		}
		if d.IsDir() {
			return os.MkdirAll(filepath.Join(to, rel), 0o755)
		}
		if strings.HasSuffix(name, "-shm") { // shared memory, which SQLite makes anew
			return nil
		}
		content, err := os.ReadFile(name)
		if gone(err) {
			return nil
		}
		if err != nil {
			return err
		}
		return os.WriteFile(filepath.Join(to, rel), content, 0o600)
	})
}

// memoryListener connects the client with the server without a network.
type memoryListener struct {
	conns  chan net.Conn
	closed chan struct{}
	once   sync.Once
}

func (l *memoryListener) dial(ctx context.Context, _, _ string) (net.Conn, error) {
	client, server := net.Pipe()
	select {
	case l.conns <- server:
		return client, nil
	case <-l.closed:
		return nil, errors.New("the server does not run")
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

func (l *memoryListener) Accept() (net.Conn, error) {
	select {
	case c := <-l.conns:
		return c, nil
	case <-l.closed:
		return nil, net.ErrClosed
	}
}

func (l *memoryListener) Close() error {
	l.once.Do(func() { close(l.closed) })
	return nil
}

func (l *memoryListener) Addr() net.Addr { return memoryAddress{} }

type memoryAddress struct{}

func (memoryAddress) Network() string { return "memory" }
func (memoryAddress) String() string  { return "memory" }

// address has a name that the server accepts from the own network.
const address = "http://tapeshelf.lan"

// request sends one to the API and returns the content of the answer. Only an answer
// with a status below 300 is not an error.
//
// The application answers before it has done what it was asked for: a drive has not taken its
// job yet, for example. The scenario would run at the same time as the application then, and
// what it sees next would depend on the computer. So after a request that can change something,
// request returns only when all that follows at this moment is done. That is 10 ms on the fake
// clock, much less than any pause after which the application looks by itself: what nobody has
// woken still sleeps.
func (p *process) request(method, path string, body any) ([]byte, error) {
	if p.power.Err() != nil {
		return nil, errors.New("the power is off; awaitPowerCut turns it on again")
	}
	var content io.Reader
	if body != nil {
		encoded, err := json.Marshal(body)
		if err != nil {
			return nil, err
		}
		content = bytes.NewReader(encoded)
	}
	ctx, cancel := context.WithTimeout(p.power, patience)
	defer cancel()
	r, err := http.NewRequestWithContext(ctx, method, address+path, content)
	if err != nil {
		return nil, err
	}
	r.Header.Set("Content-Type", "application/json")
	if method != http.MethodGet {
		defer jobtest.Settle()
	}
	res, err := p.client.Do(r)
	if err != nil {
		return nil, err
	}
	defer res.Body.Close()
	answer, err := io.ReadAll(res.Body)
	if err == nil && res.StatusCode >= 300 {
		err = errors.New(res.Status)
	}
	if err != nil {
		return nil, fmt.Errorf("%s %s: %w\n%s", method, path, err, answer)
	}
	return answer, nil
}

func decode[T any](content []byte) (result T, err error) {
	if err = json.Unmarshal(content, &result); err != nil {
		return result, fmt.Errorf("%w in the answer %s", err, content)
	}
	if j, ok := any(result).(api.Job); ok {
		stepsSeen.add(j)
	}
	return result, nil
}

// send does something through the API, as a script does. T is the type of the
// answer, or struct{} if there is none.
func send[T any](s *scenario, method, path string, body any) T {
	s.t.Helper()
	answer, err := s.process.request(method, path, body)
	var result T
	if err == nil && len(answer) > 0 {
		result, err = decode[T](answer)
	}
	if err != nil {
		s.t.Fatal(err)
	}
	return result
}

// get returns a resource of the API.
func get[T any](s *scenario, path string) T {
	s.t.Helper()
	return send[T](s, http.MethodGet, path, nil)
}

// watch calls see with a resource of the API as it is now, and then with the data of
// every event that has one of the names, until see returns true or an error. It
// waits for the stream of events, as a script should, and does not ask again and
// again: under the race detector, each question takes some milliseconds.
func (s *scenario) watch(path string, events []string, see func([]byte) (bool, error)) error {
	p := s.process
	ctx, cancel := context.WithTimeout(p.power, patience)
	defer cancel()
	for {
		done, err := p.watchStream(ctx, path, events, see)
		switch {
		case done || err != nil && ctx.Err() == nil:
			return err
		case p.power.Err() != nil:
			return errors.New("the power was cut meanwhile")
		case ctx.Err() != nil:
			return fmt.Errorf("that took more than %s", patience)
		}
		// The stream has ended, because this was too slow for it. Begin again.
	}
}

func (p *process) watchStream(ctx context.Context, path string, events []string, see func([]byte) (bool, error)) (bool, error) {
	r, err := http.NewRequestWithContext(ctx, http.MethodGet, address+"/api/v1/events", nil)
	if err != nil {
		return false, err
	}
	res, err := p.client.Do(r)
	if err != nil {
		return false, err
	}
	defer res.Body.Close()
	lines := bufio.NewReader(res.Body)
	name := ""
	for {
		line, err := lines.ReadString('\n')
		if errors.Is(err, io.EOF) || ctx.Err() != nil {
			return false, nil
		}
		if err != nil {
			return false, err
		}
		field, value, _ := strings.Cut(strings.TrimSuffix(line, "\n"), ": ")
		switch field {
		case "event":
			name = value
		case "": // the end of a message
			name = ""
		}
		if field != "data" {
			continue
		}
		content := []byte(value)
		if name == "stale" { // the first message: from now on, nothing is missed
			if content, err = p.request(http.MethodGet, path, nil); err != nil {
				return false, err
			}
		} else if !slices.Contains(events, name) {
			continue
		}
		if done, err := see(content); done || err != nil {
			return done, err
		}
	}
}

// logBuffer has the newest lines of the log of all processes, and every error. It is safe
// for concurrent use.
type logBuffer struct {
	mu     sync.Mutex
	lines  []string
	errors []string
}

func (b *logBuffer) add(line string) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.lines = append(b.lines, strings.TrimSuffix(line, "\n"))
	b.lines = b.lines[max(0, len(b.lines)-40):]
	if strings.Contains(line, "level=ERROR") {
		b.errors = append(b.errors, strings.TrimSuffix(line, "\n"))
	}
}

// takeErrors returns the errors since the last time.
func (b *logBuffer) takeErrors() []string {
	b.mu.Lock()
	defer b.mu.Unlock()
	taken := b.errors
	b.errors = nil
	return taken
}

func (b *logBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return strings.Join(b.lines, "\n")
}
