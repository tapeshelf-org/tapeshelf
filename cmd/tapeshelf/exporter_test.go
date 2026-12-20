package main

import (
	"bufio"
	"context"
	"errors"
	"io"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"regexp"
	"slices"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"go.yaml.in/yaml/v4"

	"github.com/mikolajmikolajczyk/tapeshelf/internal/summary"
)

// python is a running exporter.
type python struct {
	t       *testing.T
	address string
	cmd     *exec.Cmd
	mu      sync.Mutex
	log     strings.Builder
	written chan struct{} // something was added to log
}

// startExporter runs a Python program that says on which port it listens.
func startExporter(t *testing.T, program string, environ ...string) *python {
	t.Helper()
	program, err := filepath.Abs(program)
	if err != nil {
		t.Fatal(err)
	}
	kit, err := filepath.Abs("../../exporters/kit")
	if err != nil {
		t.Fatal(err)
	}
	p := &python{t: t, cmd: exec.Command("python3", "-u", program), written: make(chan struct{}, 1)}
	// Only these variables, so that nothing of this computer matters.
	p.cmd.Env = append([]string{"PATH=" + os.Getenv("PATH"), "PYTHONPATH=" + kit, "PYTHONDONTWRITEBYTECODE=1", "TMPDIR=" + t.TempDir(),
		"HOST=127.0.0.1", "PORT=0"}, environ...)
	out, in, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	p.cmd.Stdout, p.cmd.Stderr = in, in
	if err := p.cmd.Start(); err != nil {
		t.Fatalf("this test runs an exporter, which needs Python 3: %v", err)
	}
	in.Close()
	ended := make(chan struct{})
	go func() {
		defer close(ended)
		lines := bufio.NewScanner(out)
		for lines.Scan() {
			p.mu.Lock()
			p.log.WriteString(lines.Text() + "\n")
			p.mu.Unlock()
			select {
			case p.written <- struct{}{}:
			default:
			}
		}
	}()
	t.Cleanup(func() {
		p.cmd.Process.Signal(syscall.SIGTERM)
		kill := time.AfterFunc(10*time.Second, func() { p.cmd.Process.Kill() })
		defer kill.Stop()
		p.cmd.Wait()
		<-ended
		out.Close()
		if t.Failed() {
			t.Logf("the log of the exporter:\n%s", p.text())
		}
	})
	port := p.waitFor(`on port ([0-9]+)\n`)
	p.address = "http://127.0.0.1:" + port[1]
	return p
}

func (p *python) text() string {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.log.String()
}

// waitFor waits until the log has something.
func (p *python) waitFor(pattern string) []string {
	p.t.Helper()
	limit := time.After(30 * time.Second)
	for {
		if found := regexp.MustCompile(pattern).FindStringSubmatch(p.text()); found != nil {
			return found
		}
		select {
		case <-p.written:
		case <-limit:
			p.t.Fatalf("the log of the exporter never had %s", pattern)
		}
	}
}

func check(args ...string) (string, error) {
	var out strings.Builder
	err := command(append([]string{"exporter", "check"}, args...), nil, &out, io.Discard)
	return out.String(), err
}

func wantLines(t *testing.T, out string, want ...string) {
	t.Helper()
	for _, line := range want {
		if !strings.Contains("\n"+out, "\n"+line) {
			t.Errorf("there is no line that begins with %q in\n%s", line, out)
		}
	}
}

// export returns everything that an exporter sends for a collection with this id.
func export(t *testing.T, address, id string) ([]summary.Entry, map[string]string, error) {
	t.Helper()
	e, err := summary.At(address)
	if err != nil {
		t.Fatal(err)
	}
	var entries []summary.Entry
	files := map[string]string{}
	_, err = e.Export(t.Context(), summary.Request{Collection: summary.Collection{ID: id}}, madeUp("films"), summary.DefaultLimits(), summary.Handler{
		Entry: func(_ int, e summary.Entry) error { entries = append(entries, e); return nil },
		File: func(name string, _ int64, in io.Reader) error {
			text, err := io.ReadAll(in)
			files[name] = string(text)
			return err
		},
		Problem: func(p summary.Problem) { t.Errorf("a problem: %s", p) },
	})
	return entries, files, err
}

func TestTheSampleExporter(t *testing.T) {
	t.Parallel()
	sample := startExporter(t, "../../exporters/sample/exporter.py")
	out, err := check("--folder", "films", sample.address)
	if err != nil {
		t.Fatal(err)
	}
	wantLines(t, out, "exporter   sample 1, contracts [1]\n", "header     sample 1, made at 20",
		"fields     director, genre (filter), minutes\n", "entries    5, and 0 left out; 0 are not in the folder films\n",
		"pictures   3 with ", "view       none", "No problems.\n")

	entries, files, err := export(t, sample.address, "films")
	if err != nil || len(entries) != 5 || len(files) != 3 {
		t.Fatalf("%d entries, %d files, %v", len(entries), len(files), err)
	}
	if first := entries[0]; !strings.Contains(first.Description, "below it.\n\nThe folder") || !reflect.DeepEqual(first.Tags, []string{"favourite", "silent"}) ||
		!reflect.DeepEqual(first.Fields, map[string]any{"director": []string{"Fritz Lang"}, "genre": []string{"Drama", "Science fiction"}, "minutes": 153.0}) ||
		files[first.Picture] == "" {
		t.Errorf("the first entry is %+v", first)
	}
	if last := entries[4]; last.Title != "Letters from the attic.mkv" || last.Fields != nil {
		t.Errorf("an entry with only a path is %+v", last)
	}
}

// The README of the sample exporter has two tables.
func TestTheTablesOfTheSampleExporter(t *testing.T) {
	t.Parallel()
	readme, err := os.ReadFile("../../exporters/sample/README.md")
	if err != nil {
		t.Fatal(err)
	}
	tables := regexp.MustCompile("(?s)\n```csv\n(.*?)```").FindAllSubmatch(readme, -1)
	folder := t.TempDir()
	sample := startExporter(t, "../../exporters/sample/exporter.py", "FOLDER="+folder, "CALLED=document documents")
	table := func(text string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(folder, "entries.csv"), []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	for i, want := range []string{"fields     director, genre, minutes\n", "fields     kind, person (filter), place, pages\n"} {
		table("\ufeff" + string(tables[i][1])) // as Excel writes it
		out, err := check(sample.address)
		if err != nil {
			t.Fatal(err)
		}
		wantLines(t, out, want, "view")
		if !strings.Contains(out, "one document, many documents") {
			t.Errorf("there are no documents in\n%s", out)
		}
	}
	for text, want := range map[string]string{
		"title\na\n":  "500 Internal Server Error: entries.csv has no column with the name path",
		"\xff":        "entries.csv cannot be read",
		"path\n/a\n":  "none of its 1 entries can be used; line 2: path begins with",
		"path,\n\n":   "",
		"path,a\nb":   "",
		"path\nb,c,d": "",
	} {
		table(text)
		if _, err := check(sample.address); (err == nil) != (want == "") || err != nil && !strings.Contains(err.Error(), want) {
			t.Errorf("the table %q: %v, want %q", text, err, want)
		}
	}
	os.Remove(filepath.Join(folder, "entries.csv"))
	if _, err := check(sample.address); err == nil || !strings.Contains(err.Error(), "entries.csv cannot be read") {
		t.Errorf("without a table: %v", err)
	}
}

// tricky is an exporter that does what the id of the collection says.
const tricky = `
import os, time
from tapeshelf_exporter import Error, serve

PNG = b"\x89PNG\r\n\x1a\n"
running = []

def export(request, items, out):
    what = request["collection"]["id"]
    running.append(what)
    try:
        globals()[what](items, out)
    finally:
        running.remove(what)

def good(items, out):
    for number, item in enumerate(items):
        out.entry(item["path"], title="x" * 400, subtitle="ż" * 151, description="y" * 9000, year=0, tags=[], fields={"size": item["size"]},
                  picture=out.picture("any name/" + str(number), PNG + bytes(number)))
    out.entry("again", picture=out.picture("any name/0", b"not looked at"))
    out.entry("none", picture=out.picture("svg", b"<svg>"))
    out.entry("large", picture=out.picture("large", PNG + bytes(8 << 20)))
    out.entry("gone", picture=out.picture("gone", "/no/such/file"))
    out.entry("left out", fields={"a": float("nan")})
    out.entry("left \udcff out")
    out.entry(b"left out")
    out.view(os.environ["VIEW"])
    out.header(entry=("a", "b"))

def empty(items, out): pass
def error(items, out): out.entry("a"); raise Error("The library has moved ☹")
def secret(items, out): raise ValueError("Invalid header value b'Bearer secret-token'")
def leaves(items, out): raise SystemExit("bye")
def many(items, out):
    for number in range(4):
        out.entry(str(number), picture=out.picture(number, PNG + os.urandom(6 << 20)))
def count(items, out): out.entry("a", fields={"running": len(running)})
def waits(items, out):
    print("it waits")
    for _ in range(20000):
        if os.path.exists(os.environ["GATE"]): break
        out.entry("a")
        time.sleep(0.001)

serve(export, name="tricky")
`

func TestTheKit(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	program, view, gate := filepath.Join(dir, "exporter.py"), filepath.Join(dir, "view"), filepath.Join(dir, "gate")
	for name, text := range map[string]string{program: tricky, filepath.Join(view, "index.html"): "<!DOCTYPE html>", filepath.Join(view, "js/a.js"): "1",
		filepath.Join(view, ".DS_Store"): "x", filepath.Join(view, ".git/x"): "x"} {
		if err := errors.Join(os.MkdirAll(filepath.Dir(name), 0o700), os.WriteFile(name, []byte(text), 0o600)); err != nil {
			t.Fatal(err)
		}
	}
	kit := startExporter(t, program, "VIEW="+view, "GATE="+gate)

	entries, files, err := export(t, kit.address, "good")
	if err != nil {
		t.Fatal(err)
	}
	var paths []string
	for _, e := range entries {
		paths = append(paths, e.Path)
	}
	if want := []string{"films/A file (2001).bin", "films/A folder", "films/Zażółć gęślą jaźń.bin", "again", "none", "large", "gone"}; !slices.Equal(paths, want) {
		t.Errorf("the paths are %q, want %q", paths, want)
	}
	if e := entries[0]; e.Title != strings.Repeat("x", 297)+"…" || e.Subtitle != strings.Repeat("ż", 148)+"…" || len(e.Description) != 8000 || e.Year != 0 {
		t.Errorf("texts that are too long become %+v", e)
	}
	if entries[3].Picture != entries[0].Picture || entries[4].Picture+entries[5].Picture+entries[6].Picture != "" {
		t.Errorf("the pictures are wrong: %+v", entries)
	}
	if want := []string{entries[0].Picture, entries[1].Picture, entries[2].Picture, "view/index.html", "view/js/a.js"}; !slices.Equal(slices.Sorted(maps.Keys(files)), want) {
		t.Errorf("the files are %q, want %q", slices.Sorted(maps.Keys(files)), want)
	}
	for _, text := range []string{`left out the picture 'svg': it is not`, `left out the picture 'large': it has more`, `left out the picture 'gone': `, `left out 'left out': `, `left out 'left \udcff out': `, `left out b'left out': `} {
		if !strings.Contains(kit.text(), text) {
			t.Errorf("the log has no %q", text)
		}
	}

	if entries, _, err := export(t, kit.address, "empty"); err != nil || len(entries) != 0 {
		t.Errorf("a bundle without entries: %v", err)
	}
	for id, want := range map[string]string{
		"error":  "500 Internal Server Error: The library has moved ☹",
		"secret": "500 Internal Server Error: ValueError; the log of the exporter says more",
		"leaves": "500 Internal Server Error: SystemExit; the log of the exporter says more",
	} {
		if entries, _, err := export(t, kit.address, id); err == nil || err.Error() != "the exporter answered "+want || len(entries) > 0 {
			t.Errorf("%s: %d entries, %v, want %q", id, len(entries), err, want)
		}
	}
	if !strings.Contains(kit.text(), "secret-token") {
		t.Error("the log does not say more")
	}

	// One bundle at a time, and GET is answered all the same.
	e, err := summary.At(kit.address)
	if err != nil {
		t.Fatal(err)
	}
	waits := func(ctx context.Context) error {
		_, err := e.Export(ctx, summary.Request{Collection: summary.Collection{ID: "waits"}}, madeUp("films"), summary.DefaultLimits(), summary.Handler{})
		return err
	}
	results := make(chan error, 2)
	go func() { results <- waits(t.Context()) }()
	kit.waitFor("it waits")
	go func() {
		entries, _, err := export(t, kit.address, "count")
		if err == nil && entries[0].Fields["running"] != 1.0 {
			err = errors.New("two bundles were made at the same time")
		}
		results <- err
	}()
	if _, err := e.About(t.Context()); err != nil {
		t.Errorf("GET while a bundle is made: %v", err)
	}
	if err := os.WriteFile(gate, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		if err := <-results; err != nil {
			t.Error(err)
		}
	}

	// When tapeshelf gives up, the exporter stops its work and can be asked again.
	os.Remove(gate)
	ctx, cancel := context.WithCancel(t.Context())
	go func() { results <- waits(ctx) }()
	kit.waitFor("(?s)it waits.*it waits")
	cancel()
	if err := <-results; !errors.Is(err, context.Canceled) {
		t.Errorf("after a cancel: %v", err)
	}
	kit.waitFor("tapeshelf did not wait for the end")
	if _, _, err := export(t, kit.address, "count"); err != nil {
		t.Error(err)
	}

	// The process ends while it sends.
	_, err = e.Export(t.Context(), summary.Request{Collection: summary.Collection{ID: "many"}}, madeUp("films"), summary.DefaultLimits(), summary.Handler{
		File: func(string, int64, io.Reader) error { return kit.cmd.Process.Kill() },
	})
	if !errors.Is(err, summary.ErrRefused) && (err == nil || !strings.Contains(err.Error(), "reset")) {
		t.Errorf("an exporter that was killed: %v, want that the bundle was refused", err)
	}
}

func TestTheKitRefusesWrongRequests(t *testing.T) {
	t.Parallel()
	sample := startExporter(t, "../../exporters/sample/exporter.py")
	for _, c := range []struct{ args, want string }{
		{"-d {\"contract\":2} URL/export", `{"error": "this exporter knows contract 1, and not 2"}` + "\n400"},
		{"-d {\"contract\":\"1\"} URL/export", `{"error": "this exporter knows contract 1, and not '1'"}` + "\n400"},
		{"-d nothing URL/export", `{"error": "the request is not JSON Lines with a contract in the first line"}` + "\n400"},
		{"-d [] URL/export", `{"error": "the request is not JSON Lines with a contract in the first line"}` + "\n400"},
		{"-X POST URL/export", "411"},
		{"-H Transfer-Encoding:chunked -d x URL/export", "411"},
		{"-H Content-Length:999999999999 -d x URL/export", "411"},
		{"-d x URL/", `{"error": "there is only GET / and POST /export"}` + "\n404"},
		{"URL/export", `{"error": "there is only GET / and POST /export"}` + "\n404"},
	} {
		args := strings.Fields(strings.ReplaceAll(c.args, "URL", sample.address))
		out, err := exec.CommandContext(t.Context(), "curl", append([]string{"-sS", "-m", "20", "-w", "%{http_code}"}, args...)...).Output()
		if err != nil || !strings.HasSuffix(string(out), c.want) {
			t.Errorf("curl %s = %q, %v, want %q", c.args, out, err, c.want)
		}
	}
	if _, _, err := export(t, sample.address, "films"); err != nil {
		t.Errorf("after that: %v", err)
	}
}

// The kit promises to run with this version, and the one here is probably newer.
func TestThePythonFilesAreForPython39(t *testing.T) {
	t.Parallel()
	files, err := filepath.Glob("../../exporters/*/*.py")
	if err != nil || len(files) < 2 {
		t.Fatal(files, err)
	}
	parse := "import ast, sys\nfor name in sys.argv[1:]: ast.parse(open(name, encoding='utf-8').read(), name, feature_version=(3, 9))"
	if out, err := exec.CommandContext(t.Context(), "python3", append([]string{"-c", parse}, files...)...).CombinedOutput(); err != nil {
		t.Errorf("%v\n%s", err, out)
	}
}

// The programs in docs/exporters.md, and the commands around them.
func TestTheExamplesOfExporters(t *testing.T) {
	t.Parallel()
	text, err := os.ReadFile("../../docs/exporters.md")
	if err != nil {
		t.Fatal(err)
	}
	blocks := map[string][]string{}
	for _, b := range regexp.MustCompile("(?s)\n```([a-z]+)\n(.*?)```").FindAllSubmatch(text, -1) {
		blocks[string(b[1])] = append(blocks[string(b[1])], string(b[2]))
	}
	if len(blocks["python"]) != 2 || len(blocks["sh"]) != 2 {
		t.Fatalf("docs/exporters.md has %d programs and %d lists of commands", len(blocks["python"]), len(blocks["sh"]))
	}
	start := func(text string) *python {
		program := filepath.Join(t.TempDir(), "exporter.py")
		if err := os.WriteFile(program, []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
		return startExporter(t, program)
	}

	smallest := start(strings.Replace(blocks["python"][0], `("", 8080)`, `("127.0.0.1", 0)`, 1))
	out, err := exec.CommandContext(t.Context(), "sh", "-ec", strings.ReplaceAll(blocks["sh"][0], "http://localhost:8080", smallest.address)).Output()
	if err != nil || !strings.Contains(string(out), `"contracts": [1]}`) || !strings.Contains(string(out), `"title": "Metropolis"`) {
		t.Errorf("the commands print %s, %v", out, err)
	}
	args := strings.Fields(strings.ReplaceAll(blocks["sh"][1], "http://localhost:8080", smallest.address))
	if !slices.Equal(args[:3], []string{"tapeshelf", "exporter", "check"}) {
		t.Fatalf("the command is %q", args)
	}
	answer, err := check(args[3:]...)
	if err != nil {
		t.Error(err)
	}
	wantLines(t, answer, "entries    1, and 0 left out; 0 are not in the folder films\n", "No problems.\n")

	sizes := start(blocks["python"][1]).address
	answer, err = check("--folder", "films", sizes)
	if err != nil {
		t.Error(err)
	}
	wantLines(t, answer, "fields     size\n", "entries    3, and 0 left out; 0 are not in the folder films\n", "No problems.\n")
	entries, _, err := export(t, sizes, "")
	if err == nil || !strings.Contains(err.Error(), "The collection has no folders.") {
		t.Errorf("the example of the kit without a folder: %d entries, %v", len(entries), err)
	}
}

// The example for docker-compose runs an exporter that is in the repository, and closes it in.
func TestTheExampleOfComposeForExporters(t *testing.T) {
	text, err := os.ReadFile("../../docs/exporters.md")
	if err != nil {
		t.Fatal(err)
	}
	_, example, _ := strings.Cut(string(text), "\n```yaml\n")
	example, _, _ = strings.Cut(example, "```")
	var file struct {
		Services map[string]struct {
			Build    string
			ReadOnly bool     `yaml:"read_only"`
			CapDrop  []string `yaml:"cap_drop"`
			Ports    []string
			Volumes  []string
			Secrets  []string
		}
		Secrets map[string]struct{ File string }
	}
	if err := yaml.Unmarshal([]byte(example), &file); err != nil {
		t.Fatal(err)
	}
	films := file.Services["films"]
	if !films.ReadOnly || !slices.Equal(films.CapDrop, []string{"ALL"}) || len(films.Ports) > 0 || len(films.Secrets) != 1 || file.Secrets[films.Secrets[0]].File == "" || len(films.Volumes) != 2 {
		t.Fatalf("the service is %+v", films)
	}
	folder, _, _ := strings.Cut(films.Volumes[0], ":/exporter:ro")
	for _, path := range []string{filepath.Join(films.Build, "Dockerfile"), filepath.Join(folder, "exporter.py")} {
		if _, err := os.Stat(filepath.Join("../..", path)); err != nil {
			t.Error(err)
		}
	}
}

func TestExporterCheckFindsProblems(t *testing.T) {
	t.Parallel()
	program := filepath.Join(t.TempDir(), "exporter.py")
	err := os.WriteFile(program, []byte(`
import tapeshelf_exporter as kit

def export(request, items, out):
    for number in range(120):
        out.entry("a" * 300)
    out.entry("example/b", picture="pictures/1")
    out.entry("example/c", picture="pictures/2")
    out._add("pictures/1", b"<svg>")

kit.serve(export, name="wrong")
`), 0o600)
	if err != nil {
		t.Fatal(err)
	}
	out, err := check(startExporter(t, program).address)
	if err != nil {
		t.Errorf("the bundle can be used, but the command says %v", err)
	}
	wantLines(t, out, "entries    2, and 120 left out", "problem    line 2: path has a part with more than 255 bytes", "problem    22 more\n", "tapeshelf can use the bundle. Problems: 122.\n")
	if n := strings.Count(out, "\nproblem "); n != maxProblems+1 {
		t.Errorf("%d problems are printed", n)
	}
}

// The command fails, which makes the exit status 1, when tapeshelf would refuse the bundle.
func TestExporterCheckFails(t *testing.T) {
	t.Parallel()
	program := filepath.Join(t.TempDir(), "exporter.py")
	if err := os.WriteFile(program, []byte(`
import os, time, tapeshelf_exporter as kit

def export(request, items, out):
    if "never" in request["folders"][0]:
        for _ in range(20000):
            out.entry("a")
            time.sleep(0.001)
    out.view(os.path.dirname(__file__))

kit.serve(export, name="wrong")
`), 0o600); err != nil {
		t.Fatal(err)
	}
	wrong := startExporter(t, program)
	for _, c := range []struct {
		args []string
		want string
	}{
		{[]string{wrong.address}, "the bundle was refused: view/ has no index.html"},
		{[]string{"--timeout", "100ms", "--folder", "never", wrong.address}, "the exporter was not done after 100ms"},
		{[]string{wrong.address + "/export"}, "the exporter answered 404 Not Found: there is only GET / and POST /export"},
		{[]string{"films"}, "the address of an exporter looks like http://films:8080"},
		{nil, "one address is needed"},
		{[]string{wrong.address, "--timeout", "1s"}, "one address is needed, after the flags"},
		{[]string{"--wrong"}, "flag provided but not defined"},
	} {
		if out, err := check(c.args...); err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("exporter check %q = %v, want %q\n%s", c.args, err, c.want, out)
		}
	}
	if out, err := check("--help"); err != nil || !strings.Contains(out, "usage: tapeshelf exporter check [flags] <address>") {
		t.Errorf("--help = %v\n%s", err, out)
	}
	if err := command([]string{"exporter"}, nil, io.Discard, io.Discard); err == nil {
		t.Error("exporter without a command = nil, want an error")
	}
}
