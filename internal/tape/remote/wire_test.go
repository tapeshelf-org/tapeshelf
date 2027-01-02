package remote

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/tapeshelf-org/tapeshelf/internal/tape"
)

// errorsOf finds the variables with errors in a package.
func errorsOf(t *testing.T, dir string) (names []string) {
	t.Helper()
	files, err := filepath.Glob(filepath.Join(dir, "*.go"))
	if err != nil || len(files) == 0 {
		t.Fatal(files, err)
	}
	for _, file := range files {
		if strings.HasSuffix(file, "_test.go") {
			continue
		}
		tree, err := parser.ParseFile(token.NewFileSet(), file, nil, parser.SkipObjectResolution)
		if err != nil {
			t.Fatal(err)
		}
		for _, d := range tree.Decls {
			g, ok := d.(*ast.GenDecl)
			if !ok || g.Tok != token.VAR {
				continue
			}
			for _, s := range g.Specs {
				for _, name := range s.(*ast.ValueSpec).Names {
					if strings.HasPrefix(name.Name, "Err") {
						names = append(names, name.Name)
					}
				}
			}
		}
	}
	return names
}

// Every error of package tape has a code, also one that somebody adds next year.
func TestEveryErrorHasACode(t *testing.T) {
	t.Parallel()
	upper := regexp.MustCompile(`([a-z])([A-Z])`)
	names := errorsOf(t, "..")
	if len(names) < 14 {
		t.Fatalf("found only %q", names)
	}
	for _, name := range names {
		want := strings.ToLower(upper.ReplaceAllString(strings.TrimPrefix(name, "Err"), "${1}_$2"))
		if !slices.ContainsFunc(codes, func(c struct {
			code string
			err  error
		}) bool {
			return c.code == want
		}) {
			t.Errorf("tape.%s needs the code %q in codes, or the main program cannot tell it from others", name, want)
		}
	}
}

// An error is the same on both sides for errors.Is, and it has the same text.
func TestErrorsArriveAsTheyWere(t *testing.T) {
	t.Parallel()
	errs := []error{errors.New("something else"), errors.Join(tape.ErrNoSpace, tape.ErrDriveGone), fmt.Errorf("%w: %w", tape.ErrDriveGone, io.ErrUnexpectedEOF)}
	for _, c := range codes {
		errs = append(errs, c.err, fmt.Errorf("file 5: %w", c.err))
	}
	for _, err := range errs {
		text, failed := json.Marshal(encodeError(err))
		if failed != nil {
			t.Fatal(failed)
		}
		var e *wireError
		if err := json.Unmarshal(text, &e); err != nil {
			t.Fatal(err)
		}
		got := e.decode()
		if got.Error() != err.Error() {
			t.Errorf("%q arrived as %q", err, got)
		}
		for _, c := range codes {
			if errors.Is(got, c.err) != errors.Is(err, c.err) {
				t.Errorf("errors.Is(%q, %q) is %v on the other side", err, c.err, errors.Is(got, c.err))
			}
		}
		if tape.IsFinal(got) != tape.IsFinal(err) {
			t.Errorf("%q is final on one side only", err)
		}
	}
	if encodeError(nil) != nil || (*wireError)(nil).decode() != nil {
		t.Error("no error has become one")
	}
	if err := (&wireError{Codes: []string{"from_next_year"}, Message: "new"}).decode(); err == nil || err.Error() != "new" {
		t.Error(err)
	}
}

// An LTFS that has ended is a drive that is gone for a program that does not know the code, and an
// older agent says only that.
func TestLTFSEndedForAnOlderProgram(t *testing.T) {
	t.Parallel()
	e := encodeError(fmt.Errorf("mkltfs failed: %w", tape.ErrProgramEnded))
	if want := []string{"drive_gone", "program_ended"}; !slices.Equal(e.Codes, want) {
		t.Errorf("the codes are %q, want %q", e.Codes, want)
	}
	older := (&wireError{Codes: []string{"drive_gone"}, Message: "mkltfs failed"}).decode()
	if !errors.Is(older, tape.ErrDriveGone) || errors.Is(older, tape.ErrProgramEnded) {
		t.Errorf("the error of an older agent has become %v", older)
	}
}

// A program that does not know in_use takes the drive for busy, and not for gone.
func TestDriveInUseForAnOlderProgram(t *testing.T) {
	t.Parallel()
	e := encodeError(fmt.Errorf("mkltfs failed: %w", tape.ErrInUse))
	if want := []string{"busy", "in_use"}; !slices.Equal(e.Codes, want) {
		t.Errorf("the codes are %q, want %q", e.Codes, want)
	}
	older := (&wireError{Codes: []string{"busy"}, Message: "mkltfs failed"}).decode()
	if !errors.Is(older, tape.ErrBusy) || errors.Is(older, tape.ErrInUse) || errors.Is(older, tape.ErrDriveGone) {
		t.Errorf("the error of an older agent has become %v", older)
	}
}

// An older agent does not say whether the end of the data is there, and that is not the same as a good end.
// An older program gets an error that is no ErrNeedsRepair, so it repairs nothing.
func TestNoEndForAnOlderProgram(t *testing.T) {
	t.Parallel()
	var s tape.Status
	if err := json.Unmarshal([]byte(`{"State":2,"Tape":{"Cartridge":"C1","Content":2}}`), &s); err != nil || s.Tape.End != tape.EndUnknown {
		t.Errorf("the tape of an older agent is %+v, %v", s.Tape, err)
	}
	e := encodeError(fmt.Errorf("mount: %w", tape.ErrNoEnd))
	if want := []string{"no_end"}; !slices.Equal(e.Codes, want) {
		t.Errorf("the codes are %q, want %q", e.Codes, want)
	}
}

// An older agent does not say whether the tape was unmounted properly, and then nobody takes it for granted.
func TestUnmountedOfAnOlderAgent(t *testing.T) {
	t.Parallel()
	for text, want := range map[string]bool{`{"Content":2}`: false, `{"Content":2,"Unmounted":true}`: true} {
		var s tape.Status
		if err := json.Unmarshal([]byte(`{"State":2,"Tape":`+text+`}`), &s); err != nil || s.Tape.Unmounted != want {
			t.Errorf("%s is %+v, %v", text, s.Tape, err)
		}
	}
}

// An older agent does not say what the label of a tape without an end of data is, and then nobody knows the tape.
func TestLabelOfAnOlderAgent(t *testing.T) {
	t.Parallel()
	for text, want := range map[string]string{`{"End":2}`: "", `{"End":2,"LabelUUID":"U1"}`: "U1"} {
		var s tape.Status
		if err := json.Unmarshal([]byte(`{"State":2,"Tape":`+text+`}`), &s); err != nil || s.Tape.KnownUUID() != want || s.Tape.Volume.UUID != "" {
			t.Errorf("%s is %+v, %v", text, s.Tape, err)
		}
	}
}

func TestFit(t *testing.T) {
	t.Parallel()
	for _, text := range []string{"", "abc", strings.Repeat("a", 50), strings.Repeat("ż", 50), strings.Repeat("写", 50), strings.Repeat("📼", 50), "\xff\xfe" + strings.Repeat("a", 50)} {
		got := fit(text, 20)
		if !utf8.ValidString(got) || len(got) > 20+3*2 || len(text) >= 20 && len(got) < 17 {
			t.Errorf("fit(%q) = %q", text, got)
		}
	}
}

func TestFrames(t *testing.T) {
	t.Parallel()
	piece := seal(content, append(make([]byte, frameHead), "hello"...))
	next := func(stream []byte, most int) (byte, string, error) {
		f := frames{r: bytes.NewReader(stream)}
		kind, payload, err := f.next(most)
		return kind, string(payload), err
	}
	if kind, payload, err := next(piece, 5); kind != content || payload != "hello" || err != nil {
		t.Errorf("%q, %q, %v", kind, payload, err)
	}
	for i := range piece { // whatever is damaged, nobody gets it
		damaged := slices.Clone(piece)
		damaged[i] ^= 0x10
		if _, _, err := next(damaged, 100); !errors.Is(err, errDamaged) && !errors.Is(err, io.ErrUnexpectedEOF) {
			t.Errorf("byte %d: %v", i, err)
		}
	}
	for n := 1; n < len(piece); n++ {
		if _, _, err := next(piece[:n], 100); !errors.Is(err, io.ErrUnexpectedEOF) && (n != frameHead || err != io.EOF) {
			t.Errorf("%d bytes: %v", n, err)
		}
	}
	if _, _, err := next(piece, 4); !errors.Is(err, errDamaged) {
		t.Errorf("too large: %v", err)
	}
	if _, err := message(reply, strings.Repeat("x", largestFrame)); err == nil {
		t.Error("a message has no limit")
	}
}

// Every time that a tape can have survives, and the zero one is still the zero one.
func TestStamp(t *testing.T) {
	t.Parallel()
	for _, want := range []time.Time{{}, time.Unix(0, 0), time.Unix(1, 5), time.Date(1601, 1, 1, 0, 0, 0, 100, time.UTC), time.Date(60000, 1, 1, 0, 0, 0, 0, time.UTC)} {
		if got := stampOf(want).time(); !got.Equal(want) || got.IsZero() != want.IsZero() {
			t.Errorf("%v has become %v", want, got)
		}
	}
}

// The names on the connection are a promise to a program of another version. If this test fails,
// think about what that one does with the change. Protocol goes up if it would do something wrong.
func TestNamesOnTheConnection(t *testing.T) {
	t.Parallel()
	var b bytes.Buffer
	for _, value := range []any{
		&replyFrame{}, &formatArguments{}, &eraseArguments{}, &chipArguments{}, &mountArguments{}, &createArguments{}, &openArguments{},
		&pathArguments{}, &renameArguments{}, &labelArguments{}, &beginArguments{}, &digestArguments{}, &digestFrame{}, &mountedVolume{}, &volumeChange{}, &driveList{}, &tape.Status{},
	} {
		v := reflect.ValueOf(value).Elem()
		fillIn(v, 1)
		text, err := json.Marshal(value)
		if err != nil {
			t.Fatal(err)
		}
		fmt.Fprintf(&b, "%s %s\n", v.Type().Name(), text)
	}
	for _, c := range codes {
		fmt.Fprintln(&b, "code", c.code)
	}
	const name = "testdata/protocol-1.txt"
	if os.Getenv("UPDATE_GOLDEN") != "" {
		if err := os.WriteFile(name, b.Bytes(), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	want, err := os.ReadFile(name)
	if err != nil {
		t.Fatal(err)
	}
	if got := b.String(); got != string(want) {
		t.Errorf("the protocol is another one than in %s. Set UPDATE_GOLDEN=1 to write it, after you have read the comment above this test.\n%s", name, got)
	}
}

// fillIn gives every field a value.
func fillIn(v reflect.Value, n int64) {
	if raw, ok := v.Addr().Interface().(*json.RawMessage); ok {
		*raw = json.RawMessage("1")
		return
	}
	if at, ok := v.Addr().Interface().(*time.Time); ok {
		*at = time.Unix(1e9, 0).UTC()
		return
	}
	switch v.Kind() {
	case reflect.Pointer:
		v.Set(reflect.New(v.Type().Elem()))
		fillIn(v.Elem(), n)
	case reflect.Struct:
		for i := range v.NumField() {
			fillIn(v.Field(i), n+int64(i))
		}
	case reflect.Uint8:
		v.SetUint(uint64(n))
	case reflect.Slice:
		v.Set(reflect.MakeSlice(v.Type(), 1, 1))
		fillIn(v.Index(0), n)
	case reflect.String:
		v.SetString(fmt.Sprint("text ", n))
	case reflect.Bool:
		v.SetBool(true)
	default:
		v.SetInt(n)
	}
}

// A list of drives that no program of ours sends is refused.
func TestListIsChecked(t *testing.T) {
	t.Parallel()
	drive := func(serial string) listedDrive { return listedDrive{Info: tape.DriveInfo{Serial: serial}} }
	many := driveList{}
	for i := range mostDrives + 1 {
		many.Drives = append(many.Drives, drive(fmt.Sprint(i)))
	}
	for _, l := range []driveList{many, {Drives: []listedDrive{drive("")}}, {Drives: []listedDrive{drive("a"), drive("a")}}, {Drives: []listedDrive{drive(strings.Repeat("a", 201))}}} {
		if err := l.check(); !errors.Is(err, errDamaged) {
			t.Errorf("%d drives: %v", len(l.Drives), err)
		}
	}
	long := driveList{Computer: Computer{Name: strings.Repeat("x", 1e6)}, Drives: []listedDrive{drive("a")}}
	long.Drives[0].Info.Model = strings.Repeat("x", 1e6)
	if err := long.check(); err != nil || len(long.Computer.Name) != longestText || len(long.Drives[0].Info.Model) != longestText {
		t.Errorf("%v, %d, %d", err, len(long.Computer.Name), len(long.Drives[0].Info.Model))
	}
}

func TestListing(t *testing.T) {
	t.Parallel()
	l := newListing()
	want := []string{}
	for i := range 5000 {
		name := fmt.Sprint(i)
		l.put(tape.File{Path: name})
		want = append(want, name)
	}
	for i := range 4000 {
		l.remove(fmt.Sprint(i))
	}
	want = want[4000:]
	l.rename("4500", "new")
	want[500] = "new"
	l.rename("4600", "4700") // in place of the old one, where the data of 4600 is
	want[600] = "4700"
	want = slices.Delete(want, 700, 701)
	l.rename("missing", "x")
	l.rename("new", "new")
	l.put(tape.File{Path: "4999", Size: 7})
	var got []string
	for _, f := range l.all() {
		got = append(got, f.Path)
		if i, ok := l.at[f.Path]; !ok || l.files[i] != f {
			t.Errorf("%s is not where it should be", f.Path)
		}
	}
	if !slices.Equal(got, want) {
		t.Errorf("%q, want %q", got, want)
	}
	if len(l.files) > 3000 || l.files[l.at["4999"]].Size != 7 {
		t.Errorf("%d places for %d files", len(l.files), len(l.at))
	}
}

// What the mirror gets in a wrong order ends the connection, and not only the next answer.
func TestMirrorNoticesWhatIsMissing(t *testing.T) {
	t.Parallel()
	for _, c := range []volumeChange{{Number: 2}, {Number: 0}, {Number: 1, Files: []wireFile{{}}}, {Number: 1, Files: []wireFile{{Path: "a", Size: -1}}}} {
		if err := newMirror().apply(c); !errors.Is(err, errDamaged) {
			t.Errorf("%+v: %v", c, err)
		}
	}
	m := newMirror()
	for i, safe := range []tape.Mark{3, 2} {
		if err := m.apply(volumeChange{Number: int64(i + 1), Spool: &tape.SpoolState{Safe: safe}}); err != nil {
			t.Fatal(err)
		}
	}
	if m.spool.Safe != 3 {
		t.Errorf("Safe has gone back to %d", m.spool.Safe)
	}
}

func TestSaid(t *testing.T) {
	t.Parallel()
	ended, cancel := context.WithDeadline(t.Context(), time.Unix(1, 0))
	defer cancel()
	cancelled := encodeError(context.Canceled)
	if err := said(ended, cancelled); !errors.Is(err, context.DeadlineExceeded) {
		t.Errorf("%v, want the error of the context", err)
	}
	// Nobody has cancelled it here, so a job must not believe that somebody has.
	if err := said(t.Context(), cancelled); !errors.Is(err, tape.ErrDriveGone) || errors.Is(err, context.Canceled) {
		t.Error(err)
	}
	if err := said(ended, encodeError(fs.ErrExist)); !errors.Is(err, fs.ErrExist) {
		t.Error(err)
	}
}

// An answer can be here before send has noticed that the last piece has left. Then the file is
// complete, and not given up.
func TestAnswerIsFaster(t *testing.T) {
	t.Parallel()
	for range 2000 {
		u := newUpload()
		go func() {
			p := make([]byte, 10)
			_, _ = u.Read(p)
			u.giveUp(errClosed)
		}()
		if err := u.send([]byte("end")); err != nil {
			t.Fatal(err)
		}
		if err := u.send([]byte("more")); err == nil {
			t.Fatal("somebody has taken more")
		}
	}
}
