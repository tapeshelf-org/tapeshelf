package e2e

import (
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/tapeshelf-org/tapeshelf/internal/api"
	"github.com/tapeshelf-org/tapeshelf/internal/collection"
	"github.com/tapeshelf-org/tapeshelf/internal/notify/notifytest"
	"github.com/tapeshelf-org/tapeshelf/internal/pipeline"
	"github.com/tapeshelf-org/tapeshelf/internal/server"
	"github.com/tapeshelf-org/tapeshelf/internal/tape/fake"
)

const (
	// longTape is the size of the tapes for a slow share, so that a game is not a large part of one.
	longTape = 100_000_000
	// shrunk is how many times smaller than a real LTO-5 tape that is.
	shrunk = 1.5e12 / longTape
)

// smallDisks gives the server a disk that is measured with little, and if the scenario has a slow
// share, the NAS its speed and everything that a drive needs the size of the tapes. So the job
// counts as many stops as with a real tape.
func (s *scenario) smallDisks() *server.Small {
	// The tests may run in a container, where the folders of the server would count as its own.
	with := &server.Small{Trial: 2 << 20, NoContainer: true}
	if s.share > 0 {
		with.Source = func(d pipeline.Disk) pipeline.Source { return share{d, s.share / shrunk} }
		with.Tune = func(o *pipeline.Options) {
			o.Buffer, o.Block = o.Buffer/shrunk, 1000
			o.StageBelow, o.StagingLimit, o.Fastest, o.Slowest, o.DriveMemory = o.StageBelow/shrunk, o.StagingLimit/shrunk, o.Fastest/shrunk, o.Slowest/shrunk, o.DriveMemory/shrunk
		}
	}
	if s.reading != nil {
		inner := with.Source
		if inner == nil {
			inner = func(d pipeline.Disk) pipeline.Source { return d }
		}
		with.Source = func(d pipeline.Disk) pipeline.Source {
			name, err := filepath.Rel(s.nas.root, d.Path)
			if err != nil {
				return inner(d)
			}
			return watched{inner(d), func() { s.reading(s, filepath.ToSlash(name)) }}
		}
	}
	return with
}

// watched is a source that says when somebody begins to read it.
type watched struct {
	pipeline.Source
	read func()
}

func (w watched) Open() (pipeline.Content, error) {
	c, err := w.Source.Open()
	if err != nil {
		return c, err
	}
	return &watchedContent{Content: c, read: w.read}, nil
}

type watchedContent struct {
	pipeline.Content
	read func() // nil after the first call
}

func (c *watchedContent) Read(p []byte) (int, error) {
	n, err := c.Content.Read(p)
	if n > 0 && c.read != nil {
		c.read()
		c.read = nil
	}
	return n, err
}

// share is a source with a speed, on another device than the staging folder.
type share struct {
	pipeline.Source
	speed float64
}

func (s share) Open() (pipeline.Content, error) {
	c, err := s.Source.Open()
	return shareContent{c, s.speed}, err
}

type shareContent struct {
	pipeline.Content
	speed float64
}

func (c shareContent) Info() pipeline.Info {
	info := c.Content.Info()
	info.Device = 4711
	return info
}

// Read returns little at a time, because a read that takes more than a second says nothing about
// the speed of a source.
func (c shareContent) Read(p []byte) (int, error) {
	n, err := c.Content.Read(p[:min(len(p), 1000)])
	time.Sleep(time.Duration(float64(n) / c.speed * float64(time.Second)))
	return n, err
}

// page returns the text of a page without its tags.
func (s *scenario) page(path string) string {
	s.t.Helper()
	html, err := s.process.request(http.MethodGet, path, nil)
	s.must(err)
	_, html2, _ := strings.Cut(string(html), "<main")
	return strings.Join(strings.Fields(regexp.MustCompile(`<[^>]*>`).ReplaceAllString(html2, " ")), " ")
}

func (s *scenario) wantText(path string, texts ...string) {
	s.t.Helper()
	page := s.page(path)
	for _, text := range texts {
		if !strings.Contains(page, text) {
			s.t.Errorf("%s does not say %q:\n%s", path, text, page)
		}
	}
}

// The whole way of a slow share: the tape keeps stopping, the pages and a message say so, the
// user follows the steps, and the next job writes without the stops.
func TestABufferForASlowShare(t *testing.T) {
	with := setup{share: 38e6, told: &notifytest.Recorder{}, env: []string{"TAPESHELF_BASE_URL=" + baseURL, "TAPESHELF_QUIET_FROM=00:00", "TAPESHELF_QUIET_TO=00:00"}}
	play(t, with, func(t *testing.T, s *scenario) {
		staging := filepath.Join(s.process.dir, "staging")
		s.must(os.Remove(staging)) // nothing is mounted there
		s.nas.games("games", 4)    // 66 GB of a real tape
		games := s.collect("Games", collection.Archive, "games")
		s.scan()
		write := func() (f api.JobFlow) {
			t.Helper()
			s.insert(s.tape(fake.TapeOptions{Capacity: longTape}))
			job := s.archive(games)
			s.pass(2 * time.Hour) // as with a real tape
			s.wait(job, "done")
			s.pass(10 * time.Second)
			flows := get[[]api.JobFlow](s, jobPath(job)+"/flow")
			if len(flows) != 1 {
				t.Fatalf("job %d has counted %+v", job, flows)
			}
			return flows[0]
		}

		before := write()
		if before.Stops < 20 || before.StagedBytes != 0 || before.Obstacle == nil || *before.Obstacle != pipeline.NoFolder {
			t.Errorf("without a buffer, the job has counted %+v", before)
		}
		question := []string{"The tape keeps stopping. A buffer would help", fmt.Sprintf("In job #1, the tape has stopped %d times in", before.Stops), "Show me how"}
		s.wantText("/", question...)
		s.wantText("/jobs", question...)
		s.wantText("/settings/buffer", "There is no buffer yet", "nothing is mounted yet", "- /srv/tapeshelf/staging:"+staging, "docker compose up -d")
		s.wantTold("after the job", "The tape keeps stopping at files from "+s.nas.root, "Finished: Games: 4 new items → Vol. 1")

		s.restart() // with the folder, as after the line in compose.yml
		s.pass(time.Minute)
		s.wantText("/settings/buffer", "reads ", "while it writes ")
		if left, err := os.ReadDir(staging); err != nil || len(left) > 0 {
			t.Errorf("the measurement has left %v, %v", left, err)
		}

		s.drive.eject()
		s.nas.games("games/more", 4)
		s.scan()
		after := write()
		if 10*after.Stops > 3*before.Stops || after.StagedBytes < after.Bytes/2 {
			t.Errorf("with a buffer, the job has counted %+v, and before it was %+v", after, before)
		}
		s.wantText("/jobs", "The buffer works", "In job #2, the tape stopped", fmt.Sprintf("Before, in job #1, it stopped %d times", before.Stops))
		s.wantTold("after the next job", "The tape keeps running with files from "+s.nas.root, "Finished: Games: 1 new item → Vol. 2")
	})
}
