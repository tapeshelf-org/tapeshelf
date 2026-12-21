package settings

import (
	"cmp"
	"context"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/a-h/templ"

	"github.com/mikolajmikolajczyk/tapeshelf/internal/access"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/app"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/app/fixture"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/buffer"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/pipeline"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/storage"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/tape"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/web/copy"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/web/routes"
	"github.com/mikolajmikolajczyk/tapeshelf/test/golden"
)

const tv = "/storage/tv"

func TestBufferPage(t *testing.T) {
	for name, scenario := range map[string]fixture.Scenario{"buffer": fixture.Everyday, "buffer-fresh": fixture.FreshInstall, "buffer-migration": fixture.Migration} {
		rec := ask(handlers(fixture.Open(scenario)).buffer.Page, "GET", routes.SettingsBuffer(), nil)
		if rec.Code != http.StatusOK {
			t.Fatalf("%s: status %d", scenario, rec.Code)
		}
		golden.Check(t, name, templ.Raw(dropStream.ReplaceAllString(rec.Body.String(), "")))
	}
}

// slow is a household whose folder /storage/tv has stopped the tape in job 7.
type slow struct {
	*household
	now     buffer.Now
	records []buffer.Record
	speed   storage.DiskSpeed
	checked int
}

// slowly returns the household with its staging folder on a disk of its own. flow changes what
// the job has counted, which is 300 GB at 30 MB/s without a buffer.
func slowly(t *testing.T, flow func(*pipeline.Flow), env ...string) *slow {
	t.Helper()
	f := pipeline.Flow{
		Bytes: 300e9, Refused: 300e9, Obstacle: pipeline.NoFolder, Took: 3 * time.Hour, Stops: 220, Idle: 30 * time.Minute,
		Read: 300e9, ReadTime: 10_000 * time.Second,
	}
	if flow != nil {
		flow(&f)
	}
	a := &slow{household: open(t, env...)}
	a.now = buffer.Now{
		At: golden.Now, Generation: 5, Answers: map[string]buffer.Given{},
		Folder: storage.OwnFolder{Path: "/staging", Kind: storage.Local, Filesystem: "ext4", State: storage.Available, FreeBytes: 900e9, Disk: "device sdb"},
		Mounts: []storage.Mount{{Path: tv, Kind: storage.Local, Disk: "device sdc"}},
	}
	a.records = []buffer.Record{{Job: 7, Source: tv, At: golden.Now.Add(-time.Hour), Tape: buffer.TapeFor(5), Disk: "device sdb", Flow: f}}
	a.speed.State = storage.NotMeasured
	return a
}

func (a *slow) Buffer(ctx context.Context) (app.Buffer, error) {
	s, err := a.Settings(ctx)
	now := a.now
	now.Size, now.StageBelow, now.Always = int64(s.Writing.StagingGB.Value)*1e9, s.Writing.StageBelow(now.Generation.Slowest()), s.Writing.StageAlways.Value
	return app.Buffer{
		Folder: now.Folder, Speed: a.speed, Least: now.Generation.Slowest(), Size: now.Size, StageBelow: now.StageBelow, Always: now.Always,
		Sources: buffer.Advise(a.records, now),
	}, err
}

func (a *slow) CheckBuffer(ctx context.Context) (app.Buffer, error) {
	a.checked++
	a.speed.State = storage.Measuring
	return a.Buffer(ctx)
}

func (a *slow) AnswerBuffer(ctx context.Context, source string, answer buffer.Answer) (app.Buffer, error) {
	a.now.Answers[source] = buffer.Given{Answer: answer, At: golden.Now}
	return a.Buffer(ctx)
}

func (a *slow) steps(t *testing.T) BufferStepsVM {
	t.Helper()
	b, err := a.Buffer(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	return newBufferSteps(b, a.household.now(t), golden.Now, entry{})
}

// TestBufferSteps has the steps for each reason. They are for exactly this case.
func TestBufferSteps(t *testing.T) {
	missing := func(a *slow) {
		a.now.Folder = storage.OwnFolder{Path: "/staging", Kind: storage.Local, State: storage.Missing}
	}
	// The files come from a fast source with gaps.
	gaps := func(f *pipeline.Flow) { f.Refused, f.Obstacle, f.ReadTime = 0, "", 3000*time.Second }
	newStart := []string{copy.BufferRestart, copy.BufferBack}
	disk := append([]string{copy.BufferDisk, copy.BufferFolder, copy.BufferLine}, newStart...)
	other := append([]string{copy.BufferDisk, copy.BufferFolder, copy.BufferLineChange}, newStart...)
	for name, c := range map[string]struct {
		flow   func(*pipeline.Flow)
		env    []string
		change func(*slow)
		reason buffer.Reason
		want   []string // the titles
		has    []string // in the steps
		hasNot []string
	}{
		"no-folder": {change: missing, reason: buffer.NoFolder, want: disk, has: []string{"at least 101 GB free", "at least 47 MB/s", "`" + tv + "` is on", "- /srv/tapeshelf/staging:/staging", "docker compose up -d"}},
		"unusable": {change: func(a *slow) { a.now.Folder.State = storage.ReadOnly }, flow: func(f *pipeline.Flow) { f.Obstacle = pipeline.Unusable },
			reason: buffer.Unusable, want: append([]string{copy.BufferWrite}, newStart...), has: []string{"- /srv/tapeshelf/staging:/staging"}},
		"unreachable": {change: func(a *slow) { a.now.Folder.State = storage.Unreachable }, flow: func(f *pipeline.Flow) { f.Obstacle = pipeline.Unusable },
			reason: buffer.Unusable, want: append([]string{copy.BufferAnswers}, newStart...), hasNot: []string{"volumes:"}},
		"too-small": {change: func(a *slow) { a.now.Folder.FreeBytes = 9e9 }, flow: func(f *pipeline.Flow) { f.Obstacle = pipeline.NoRoom },
			reason: buffer.TooSmall, want: []string{copy.BufferRoom, copy.BufferBack}, has: []string{"9.0 GB free", "101 GB"}, hasNot: []string{"docker compose"}},
		"size": {change: func(a *slow) { a.now.Generation, a.records[0].Tape = 8, buffer.TapeFor(8) },
			flow: func(f *pipeline.Flow) {
				f.Bytes, f.Staged, f.Refused, f.Obstacle, f.Stops, f.Refills = 1e12, 1e12, 0, "", 0, 20
			},
			reason: buffer.TooSmall, want: []string{copy.BufferSize("150 GB"), copy.BufferBack}, has: []string{"It is 100 GB now"}, hasNot: []string{"docker compose"}},
		"size-locked": {change: func(a *slow) { a.now.Generation, a.records[0].Tape = 8, buffer.TapeFor(8) }, env: []string{"TAPESHELF_STAGING_GB=100"},
			flow: func(f *pipeline.Flow) {
				f.Bytes, f.Staged, f.Refused, f.Obstacle, f.Stops, f.Refills = 1e12, 1e12, 0, "", 0, 20
			},
			reason: buffer.TooSmall, want: append([]string{copy.BufferSize("150 GB")}, newStart...), has: []string{`      TAPESHELF_STAGING_GB: "150"`, "docker compose"}},
		"same-disk": {change: func(a *slow) { a.now.Mounts[0].Disk = "device sdb" }, flow: func(f *pipeline.Flow) { f.Obstacle = pipeline.SameDisk },
			reason: buffer.SameDisk, want: other, has: []string{copy.BufferDiskOther, "ends with `:/staging`"}},
		"slow-disk": {flow: func(f *pipeline.Flow) {
			f.Staged, f.Refused, f.Spooled, f.SpoolTime = 300e9, 0, 300e9, 10_000*time.Second
		},
			reason: buffer.SlowDisk, want: other, has: []string{copy.BufferDiskOther}},
		"switched-off": {env: nil, change: func(a *slow) { a.set(t, `{"writing.stage_below_mb_s": 0}`) }, flow: func(f *pipeline.Flow) { f.Refused, f.Obstacle = 0, "" },
			reason: buffer.SwitchedOff, want: []string{copy.BufferBelow, copy.BufferBack}, hasNot: []string{"docker compose"}},
		"switched-off-locked": {env: []string{"TAPESHELF_STAGE_BELOW_MB_S=20"}, flow: func(f *pipeline.Flow) { f.Refused, f.Obstacle = 0, "" },
			reason: buffer.SwitchedOff, want: append([]string{copy.BufferBelow}, newStart...), has: []string{`      TAPESHELF_STAGE_BELOW_MB_S: "-1"`}},
		"gaps": {flow: gaps, reason: buffer.Gaps, want: []string{"Use the buffer for " + tv, copy.BufferBack}},
		"gaps-locked": {flow: gaps, env: []string{"TAPESHELF_STAGE_ALWAYS=/storage/a"}, reason: buffer.Gaps,
			want: append([]string{"Use the buffer for " + tv}, newStart...), has: []string{`      TAPESHELF_STAGE_ALWAYS: "/storage/a,/storage/tv"`}},
		// A copy of a tape comes from the folder itself, and needs no room in front of it.
		"copy": {change: func(a *slow) { a.records[0].Source = "/staging" }, flow: func(f *pipeline.Flow) { f.Refused, f.Obstacle = 0, "" },
			reason: buffer.SlowDisk, want: other, hasNot: []string{"0 B", "GB free", "that  "}},
	} {
		t.Run(name, func(t *testing.T) {
			a := slowly(t, c.flow, c.env...)
			if c.change != nil {
				c.change(a)
			}
			vm := a.steps(t)
			var titles, texts []string
			for _, s := range vm.Steps {
				titles = append(titles, s.Title)
				texts = append(texts, s.Text, strings.Join(s.Needs, "\n"), s.Code)
			}
			b, _ := a.Buffer(t.Context())
			i := slices.IndexFunc(b.Sources, func(s buffer.Source) bool { return s.Path == a.records[0].Source })
			if b.Sources[i].Reason != c.reason || !slices.Equal(titles, c.want) || len(vm.Happens) != 1 {
				t.Errorf("the reason is %s and the steps are %q, want %s and %q", b.Sources[i].Reason, titles, c.reason, c.want)
			}
			// The intro of the page says what a buffer does. Only a buffer that is too slow is news.
			if with := vm.Happens[0].Story.With; with == copy.BufferWith || (with == copy.BufferWithFast) != (name == "copy") {
				t.Errorf("the story says %q", with)
			}
			all := strings.Join(texts, "\n")
			for _, text := range c.has {
				if !strings.Contains(all, text) {
					t.Errorf("nothing says %q:\n%s", text, all)
				}
			}
			for _, text := range c.hasNot {
				if strings.Contains(all, text) {
					t.Errorf("something says %q:\n%s", text, all)
				}
			}
			golden.Check(t, "buffer-steps-"+name, BufferSteps(vm))
		})
	}
}

func (a *slow) set(t *testing.T, form string) {
	t.Helper()
	name, value, _ := strings.Cut(strings.Trim(form, "{}"), ": ")
	if _, err := a.ChangeSettings(t.Context(), a.household.now(t).Version, changesOf(strings.Trim(name, `"`), value)); err != nil {
		t.Fatal(err)
	}
}

func changesOf(name, value string) changes { return changes{name: []byte(value)} }

// TestBufferButtons presses the button of each setting. The step is gone then, and at
// most the next job is left to wait for.
func TestBufferButtons(t *testing.T) {
	for name, c := range map[string]struct {
		flow   func(*pipeline.Flow)
		change func(*slow)
		form   string // the id
		after  string
		want   func(*slow) bool
	}{
		"size": {
			flow: func(f *pipeline.Flow) {
				f.Bytes, f.Staged, f.Refused, f.Obstacle, f.Stops, f.Refills = 1e12, 1e12, 0, "", 0, 20
			},
			change: func(a *slow) { a.now.Generation, a.records[0].Tape = 8, buffer.TapeFor(8) },
			form:   "settings-buffer-size", after: copy.BufferFine, want: func(a *slow) bool { return a.household.now(t).Writing.StagingGB.Value == 150 },
		},
		"below": {
			flow: func(f *pipeline.Flow) { f.Refused, f.Obstacle = 0, "" }, change: func(a *slow) { a.set(t, `{"writing.stage_below_mb_s": 0}`) },
			form: "settings-buffer-below", after: copy.BufferWaits, want: func(a *slow) bool { return a.household.now(t).Writing.StageBelowMBps.Value == -1 },
		},
		"always": {
			flow: func(f *pipeline.Flow) { f.Refused, f.Obstacle, f.ReadTime = 0, "", 3000*time.Second }, change: func(a *slow) { a.set(t, `{"writing.stage_always": ["/storage/a"]}`) },
			form: "settings-buffer-always-0", after: copy.BufferWaits, want: func(a *slow) bool {
				return slices.Equal(a.household.now(t).Writing.StageAlways.Value, []string{"/storage/a", tv})
			},
		},
	} {
		t.Run(name, func(t *testing.T) {
			a := slowly(t, c.flow)
			c.change(a)
			h := handlers(a)
			_, form, _ := strings.Cut(ask(h.buffer.Page, "GET", routes.SettingsBuffer(), nil).Body.String(), `<form id="`+c.form+`"`)
			form, _, _ = strings.Cut(form, "</form>")
			rec := ask(h.Save, "PATCH", "/settings", sent(form))
			body := rec.Body.String()
			if rec.Code != http.StatusOK || !c.want(a) || !strings.Contains(body, c.after) || !strings.Contains(body, "Saved 21:24") || strings.Contains(body, "<form") {
				t.Errorf("%d, %+v, %s", rec.Code, a.household.now(t).Writing, body)
			}
			// Somebody has changed another setting meanwhile.
			if rec := ask(h.Save, "PATCH", "/settings", sent(form)); rec.Code != http.StatusConflict || !strings.Contains(rec.Body.String(), bufferStepsID+"-error") {
				t.Errorf("an old page gets %d %s", rec.Code, rec.Body)
			}
		})
	}
}

// The questions: what is shown depends on the answer, and an answer can be taken back.
func TestBufferAnswers(t *testing.T) {
	a := slowly(t, nil)
	a.now.Folder = storage.OwnFolder{Path: "/staging", State: storage.Missing}
	h := handlers(a)
	page := func() string { return ask(h.buffer.Page, "GET", routes.SettingsBuffer(), nil).Body.String() }
	if body := page(); !strings.Contains(body, copy.BufferNotNow) || strings.Contains(body, copy.BufferAgain) {
		t.Error(body)
	}
	for answer, said := range map[buffer.Answer]string{buffer.Never: "You said never to ask.", buffer.NotNow: "You said not now. Nobody asks until Jan 17, 2027."} {
		rec := ask(h.buffer.Answer, "POST", routes.BufferAnswer(tv, string(answer)), nil)
		if got := a.now.Answers[tv].Answer; rec.Code != http.StatusOK || got != answer || !strings.Contains(rec.Body.String(), said) {
			t.Errorf("stored %q, want %q: %d %s", got, answer, rec.Code, rec.Body)
		}
		// The steps stay, because somebody has come to see them.
		body := page()
		if strings.Count(body, said) != 2 || !strings.Contains(body, copy.BufferDisk) || !strings.Contains(body, copy.BufferAgain) || strings.Contains(body, ">"+copy.BufferNotNow+"<") {
			t.Errorf("after %q: %s", answer, body)
		}
	}
	ask(h.buffer.Answer, "POST", routes.BufferAnswer(tv, ""), nil)
	if body := page(); a.now.Answers[tv].Answer != "" || !strings.Contains(body, ">"+copy.BufferNotNow+"<") {
		t.Error(body)
	}
	// A folder that nobody wants to hear about does not disturb the steps for another one.
	a.now.Mounts = append(a.now.Mounts, storage.Mount{Path: "/storage/cloud", Speed: storage.Speed{State: storage.Measured, BytesPerSecond: 18e6}})
	a.now.Answers["/storage/cloud"] = buffer.Given{Answer: buffer.Never, At: golden.Now}
	if vm := a.steps(t); len(vm.Happens) != 1 || strings.Contains(strings.Join(vm.Steps[0].Needs, ""), "cloud") {
		t.Errorf("%+v", vm)
	}

	for scope, forbidden := range map[access.Scope][]string{access.Read: {"<form", copy.BufferNotNow + "<", copy.BufferBoxCheck}} {
		body := askAs(scope, h.buffer.Page, "GET", routes.SettingsBuffer(), nil).Body.String()
		for _, text := range forbidden {
			if strings.Contains(body, text) {
				t.Errorf("%s gets %s", scope, text)
			}
		}
	}
}

// After the next job: once what has changed, and nothing to do.
func TestBufferWorks(t *testing.T) {
	a := slowly(t, nil)
	good := a.records[0]
	good.Job, good.At = 8, golden.Now
	good.Flow = pipeline.Flow{Bytes: 474e9, Staged: 474e9, Took: 84 * time.Minute, Refills: 1, Read: 474e9, ReadTime: 84 * time.Minute}
	a.records = append([]buffer.Record{good}, a.records...)
	vm := a.steps(t)
	if len(vm.Better) != 1 || len(vm.Steps)+len(vm.Happens)+len(vm.Waits) != 0 || vm.Fine {
		t.Errorf("%+v", vm)
	}
	golden.Check(t, "buffer-steps-works", BufferSteps(vm))
	a.now.At = golden.Now.Add(buffer.NewsFor)
	b, _ := a.Buffer(t.Context())
	if vm := newBufferSteps(b, a.household.now(t), a.now.At, entry{}); len(vm.Better) != 0 || !vm.Fine {
		t.Errorf("three days later: %+v", vm)
	}
}

// The box about the folder after a new start.
func TestBufferFolder(t *testing.T) {
	measured := storage.DiskSpeed{State: storage.Measured, Write: 198e6, Read: 212e6, MeasuredAt: golden.Now}
	for name, c := range map[string]struct {
		folder  func(*storage.OwnFolder)
		speed   storage.DiskSpeed
		verdict string
		row     string
	}{
		"ready": {nil, measured, copy.BufferReady, "reads 212 MB/s while it writes 198 MB/s, 47 MB/s needed"},
		"slow":  {nil, storage.DiskSpeed{State: storage.Measured, Write: 15e6, Read: 31e6}, copy.BufferSlowDisk, "reads 31 MB/s"},
		// Reading alone is fast enough.
		"in-turns": {nil, storage.DiskSpeed{State: storage.Measured, Write: 30e6, Read: 31e6}, copy.BufferInTurns, "reads 31 MB/s"},
		"small":    {func(f *storage.OwnFolder) { f.FreeBytes = 9e9 }, measured, copy.BufferSmallDisk, "9.0 GB, 101 GB needed"},
		// A smaller buffer is enough as well.
		"smaller":   {func(f *storage.OwnFolder) { f.FreeBytes = 50e9 }, measured, copy.BufferReady, "50 GB, 41 GB needed"},
		"same disk": {func(f *storage.OwnFolder) { f.Disk = "device sdc" }, measured, copy.BufferSharesDisk, "47 MB/s needed"},
		"share":     {func(f *storage.OwnFolder) { f.Kind, f.Filesystem = storage.Network, "nfs4" }, measured, copy.BufferIsShared, "mounted, nfs4"},
		"inside":    {func(f *storage.OwnFolder) { f.InContainer = true }, storage.DiskSpeed{State: storage.NotMeasured}, copy.BufferNotReady, copy.BufferBoxInside},
		"read-only": {func(f *storage.OwnFolder) { f.State = storage.ReadOnly }, storage.DiskSpeed{}, copy.BufferNotReady, copy.BufferBoxReadOnly},
		"lost":      {func(f *storage.OwnFolder) { f.State = storage.Unreachable }, storage.DiskSpeed{}, copy.BufferNotReady, copy.BufferBoxLost},
		"missing":   {func(f *storage.OwnFolder) { f.State = storage.Missing }, storage.DiskSpeed{}, "", copy.BufferBoxMissing},
		"unknown":   {nil, storage.DiskSpeed{State: storage.NotMeasured}, "", copy.BufferBoxUnknown},
		"measuring": {nil, storage.DiskSpeed{State: storage.Measuring}, "", copy.BufferBoxMeasuring},
		"waiting":   {nil, storage.DiskSpeed{State: storage.Waiting}, "", copy.BufferBoxWaiting},
		"failed":    {nil, storage.DiskSpeed{State: storage.Failed}, "", copy.BufferBoxFailed},
		"no-room":   {nil, storage.DiskSpeed{State: storage.TooLittleRoom}, "", copy.BufferBoxNoRoom},
	} {
		a := slowly(t, nil)
		a.speed = c.speed
		if c.folder != nil {
			c.folder(&a.now.Folder)
		}
		b, _ := a.Buffer(t.Context())
		vm := newBufferFolder(b)
		if vm.Verdict != c.verdict || !slices.ContainsFunc(vm.Rows, func(r FolderRowVM) bool { return strings.Contains(r.Value, c.row) }) {
			t.Errorf("%s: %+v", name, vm)
		}
		if busy := name == "measuring" || name == "waiting"; vm.Check.Busy != busy {
			t.Errorf("%s: busy is %t", name, vm.Check.Busy)
		}
		if slices.Contains([]string{"ready", "slow", "in-turns", "measuring"}, name) {
			golden.Check(t, "buffer-folder-"+name, BufferFolder(vm))
		}
	}
}

func TestCheckBuffer(t *testing.T) {
	a := slowly(t, nil)
	rec := ask(handlers(a).buffer.Check, "POST", routes.BufferCheck(), nil)
	if rec.Code != http.StatusOK || a.checked != 1 || !strings.Contains(rec.Body.String(), copy.BufferBoxMeasuring) {
		t.Errorf("%d %s", rec.Code, rec.Body)
	}
	rec = ask(handlers(fixture.Open(fixture.Everyday)).buffer.Check, "POST", routes.BufferCheck(), url.Values{})
	if rec.Code < 400 || !strings.Contains(rec.Body.String(), bufferFolderID+"-error") {
		t.Errorf("the demo says %d %s", rec.Code, rec.Body)
	}
}

func TestBufferOthers(t *testing.T) {
	worth := func(yes bool) *buffer.Proposal {
		return &buffer.Proposal{Tape: buffer.TapeFor(tape.Generation(5)), Worth: yes}
	}
	for _, c := range []struct {
		s    buffer.Source
		want string
	}{
		{buffer.Source{State: buffer.Unknown}, copy.BufferUnknown},
		{buffer.Source{State: buffer.Steady}, copy.BufferIsSteady},
		{buffer.Source{State: buffer.Buffered}, copy.BufferIsUsed},
		{buffer.Source{State: buffer.Stops, Proposal: worth(true)}, copy.BufferIsStop},
		{buffer.Source{State: buffer.Stops, Proposal: worth(false)}, copy.BufferNoUse},
		{buffer.Source{State: buffer.Expected, Proposal: worth(true)}, copy.BufferIsWould},
	} {
		if got := newBufferOthers([]buffer.Source{c.s}, golden.Now)[0].State; got != c.want {
			t.Errorf("%s: %q, want %q", c.s.State, got, cmp.Or(c.want, "nothing"))
		}
	}
}
