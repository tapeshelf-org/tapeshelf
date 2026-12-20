package preview

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math/rand/v2"
	"os"
	"slices"
	"strings"
	"time"
)

// exiftool asks one ExifTool process about many files. ExifTool is a Perl program that
// needs about 20 times longer to start than to read a photo.
//
// A file that makes the process crash, hang or answer nonsense costs the process, and
// the next question starts a new one. It is not safe for concurrent use.
type exiftool struct {
	name  string // of the program
	limit time.Duration

	p       *program
	in, out *os.File
	asked   int // how many questions p has answered
}

const (
	// maxQuestions is how many files a process reads before another one takes its place,
	// because a Perl program can keep some memory for each.
	maxQuestions = 1000
	// maxDetails is far more than the few fields that tapeshelf asks for.
	maxDetails = 1 << 20
)

// start starts a process that waits for questions.
func (e *exiftool) start() error {
	theirs, in, err := os.Pipe()
	if err != nil {
		return err
	}
	out, theirsToo, err := os.Pipe()
	if err != nil {
		return errors.Join(err, theirs.Close(), in.Close())
	}
	// Without -config, a file .ExifTool_config could run any code. It must come first.
	p, err := start(e.name, nil, []string{"-config", "", "-stay_open", "True", "-@", "-"}, theirs, theirsToo)
	theirs.Close()
	theirsToo.Close()
	if err != nil {
		return errors.Join(err, in.Close(), out.Close())
	}
	e.p, e.in, e.out, e.asked = p, in, out, 0
	return nil
}

// close ends the process.
func (e *exiftool) close() {
	if e.p == nil {
		return
	}
	e.in.Close()
	e.p.kill()
	e.out.Close()
	e.p = nil
}

// ask returns what ExifTool writes for some arguments and a file, at most that many
// bytes.
func (e *exiftool) ask(ctx context.Context, most int, path string, args ...string) ([]byte, error) {
	if strings.ContainsAny(path, "\r\n") {
		// Arguments for the process are lines. There is a way to write such a name, but
		// in the version of Debian 13 it does not work with every other character.
		return run(ctx, e.limit, int64(most), nil, nil, e.name, slices.Concat([]string{"-config", ""}, args, []string{path})...)
	}
	if e.p != nil && e.asked >= maxQuestions {
		e.close()
	}
	for {
		if e.p == nil {
			if err := e.start(); err != nil {
				return nil, err
			}
		}
		fresh := e.asked == 0
		e.asked++
		answer, err := e.question(ctx, most, path, args)
		if err == nil {
			return answer, nil
		}
		crashed := errors.Is(err, errEnded)
		if crashed && e.p.wait() {
			err = failed("%s", e.p.problem())
		}
		e.close()
		// The files before this one could have broken the process.
		if !crashed || fresh {
			return nil, err
		}
	}
}

var errEnded = errors.New("exiftool has ended")

func (e *exiftool) question(ctx context.Context, most int, path string, args []string) ([]byte, error) {
	// Nothing in a file can guess the number and end the answer too early.
	number := rand.Uint64()
	var q strings.Builder
	for _, a := range args {
		q.WriteString(a + "\n")
	}
	// The path is absolute, so it does not begin with "-" or "#".
	fmt.Fprintf(&q, "%s\n-execute%d\n", path, number)

	e.p.stderr.reset()
	deadline := time.Now().Add(e.limit)
	e.in.SetWriteDeadline(deadline)
	e.out.SetReadDeadline(deadline)
	defer context.AfterFunc(ctx, func() {
		e.in.SetWriteDeadline(time.Now())
		e.out.SetReadDeadline(time.Now())
	})()
	why := func(err error) error {
		switch {
		case ctx.Err() != nil:
			return ctx.Err()
		case errors.Is(err, os.ErrDeadlineExceeded):
			return tooLate(e.name, e.limit)
		}
		return errEnded
	}
	if _, err := e.in.WriteString(q.String()); err != nil {
		return nil, why(err)
	}
	end := fmt.Appendf(nil, "{ready%d}\n", number)
	var answer []byte
	part := make([]byte, 64<<10)
	for {
		n, err := e.out.Read(part)
		answer = append(answer, part[:n]...)
		if rest, ok := bytes.CutSuffix(answer, end); ok {
			return rest, nil
		}
		if len(answer) > most+len(end) {
			return nil, failed("%s wrote more than %d bytes", e.name, most)
		}
		if err != nil {
			return nil, why(err)
		}
	}
}

// tags are the fields of a file, as "Group:Name". A value is a text or a number.
type tags map[string]any

// details asks for some fields. A number has its plain value, and several fields can
// have the same name in different groups.
func (e *exiftool) details(ctx context.Context, path string, names ...string) (tags, error) {
	// Without LargeFileSupport, a video above 4 GB could not be read to its end, which is
	// where its details are.
	args := []string{"-j", "-n", "-G1", "-a", "-fast", "-api", "LargeFileSupport=1"}
	for _, n := range names {
		args = append(args, "-"+n)
	}
	answer, err := e.ask(ctx, maxDetails, path, args...)
	if err != nil {
		return nil, err
	}
	var files []tags
	if err := json.Unmarshal(answer, &files); err != nil || len(files) != 1 {
		reason := "no answer"
		if e.p != nil && e.p.stderr.String() != "" {
			reason = e.p.stderr.String()
		} else if len(answer) > 0 {
			reason = "no JSON"
		}
		e.close() // it may be what has gone wrong
		return nil, failed("%s: %s", e.name, reason)
	}
	return files[0], nil
}
