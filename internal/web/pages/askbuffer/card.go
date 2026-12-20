// Package askbuffer asks for a buffer when a folder makes the tape stop too often, and says once
// when that has helped. Its card is on Overview and on Jobs. The page with the steps is in the
// package settings, and tells the same Story.
package askbuffer

import (
	"context"
	"strings"
	"time"

	"github.com/a-h/templ"

	"github.com/mikolajmikolajczyk/tapeshelf/internal/access"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/app"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/buffer"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/events"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/web/copy"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/web/format"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/web/routes"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/web/sse"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/web/ui"
)

// App is what the card needs.
type App interface {
	BufferNews(ctx context.Context) (app.Buffer, error)
}

// Add registers the card as a fragment of a page, which is hidden as long as there is nothing to
// tell. Each page has an id of its own for it, such as "jobs-buffer".
func Add(live *sse.Live, id string, a App) {
	live.Add(id, access.Read, func(ctx context.Context) (templ.Component, error) {
		news, err := a.BufferNews(ctx)
		return Card(NewCard(id, news)), err
	}, events.BufferUpdated{})
}

// CardVM is the card with everything that there is to tell.
type CardVM struct {
	ID     string
	Asks   []AskVM
	Better []BetterVM
}

// AskVM is the question about one folder.
type AskVM struct {
	Title  string
	Story  StoryVM
	HowURL string
	// Short leaves out what a stop is, because the question before it has said it.
	Short  bool
	Answer []ui.Action
}

// StoryVM is what happens to the tape, in the order in which somebody needs it. The texts are for
// Text, which shows paths.
type StoryVM struct {
	Stops  string // how often, which is the sentence to notice
	Why    string // the rest of that sentence
	Reason string // why the buffer does not prevent it
	Wears  string // what a stop does
	With   string // what a buffer does
	Change string // how often the tape stops then
	Takes  string // and how long it takes
}

// BetterVM is a folder that does not stop the tape any more.
type BetterVM struct{ Title, Now, Before, Full string }

// NewCard makes the card. news is from app.BufferNews.
func NewCard(id string, news app.Buffer) CardVM {
	vm := CardVM{ID: id}
	for _, s := range news.Sources {
		if s.State == buffer.Stops {
			// Without a buffer, the reason is in the title. A buffer that is there needs another one.
			title, story := copy.BufferHelps, NewStory(s, "", 0)
			if !s.NeedsBuffer() {
				title, story = copy.BufferChanges, NewStory(s, news.Folder.Path, news.StageBelow)
			}
			vm.Asks = append(vm.Asks, AskVM{
				Title: title, Story: story, HowURL: routes.SettingsBuffer(), Short: len(vm.Asks) > 0, Answer: Answers(s.Path, id),
			})
		} else if s.Before != nil {
			vm.Better = append(vm.Better, NewBetter(s))
		}
	}
	return vm
}

// Answers are the two ways to say no.
func Answers(source, fragment string) []ui.Action {
	say := func(label string, answer buffer.Answer) ui.Action {
		return ui.Action{Label: label, Of: source, URL: routes.BufferAnswer(source, string(answer)), Target: "#" + fragment, Size: ui.Size40}
	}
	return []ui.Action{say(copy.BufferNotNow, buffer.NotNow), say(copy.BufferNever, buffer.Never)}
}

// Times counts stops.
func Times(n int) string {
	if n == 0 {
		return copy.BufferNotAtAll
	}
	return format.CountOf(n, "time", "times")
}

// AboutTimes is for a number that is calculated.
func AboutTimes(n int) string {
	if n == 0 {
		return Times(n)
	}
	return "about " + Times(n)
}

// NewStory is about a source with a proposal. dir is the staging folder and below the setting,
// both only for the Reason.
func NewStory(s buffer.Source, dir string, below int64) StoryVM {
	p, least := s.Proposal, format.Rate(s.Proposal.DiskSpeed)
	speed, tape := format.Rate(s.Speed), format.Generation(p.Tape.Generation)
	itself := p.Size == 0 // the source is the buffer
	vm := StoryVM{Wears: copy.BufferStops, With: copy.BufferWith}
	if r := s.Last; r != nil {
		n := r.Stops + r.Refills
		vm.Stops = copy.BufferOften(format.Count(r.Job), Times(n), format.Duration(r.Took))
		if r.Took >= time.Minute {
			vm.Why = copy.BufferPerHour(Times(int(float64(n) / r.Took.Hours())))
		}
		switch {
		case itself:
			vm.Why += copy.BufferFromItself(s.Path)
		case s.Speed > 0 && s.Speed < p.DiskSpeed:
			vm.Why += copy.BufferTooSlow(s.Path, speed, least)
		default:
			vm.Why += copy.BufferUneven(s.Path)
		}
	} else {
		vm.Wears = copy.BufferWould
		vm.Why = copy.BufferTooSlow(s.Path, speed, least)
		vm.Stops = copy.BufferExpectedStops(tape, AboutTimes(p.Without.Stops))
	}
	under := ""
	if below > 0 {
		under = format.Rate(below)
	}
	if dir != "" {
		vm.Reason = copy.BufferReason(string(reasonNow(s)), dir, speed, least, under)
	}
	if itself {
		vm.With = copy.BufferWithFast
		return vm
	}
	vm.Change = copy.BufferCompared(tape, AboutTimes(p.With.Stops), format.Count(p.Without.Stops))
	if p.With.Time > p.Without.Time && p.Without.Time > 0 {
		vm.Takes = copy.BufferTakes(format.About(p.With.Time), format.About(p.Without.Time))
	}
	return vm
}

// reasonNow says why the buffer would not prevent the stops now. The Reason is that of the last
// job, and meanwhile somebody may have mounted a folder that does not fit either.
func reasonNow(s buffer.Source) buffer.Reason {
	if len(s.Remedies) == 0 || s.Reason == buffer.SlowDisk || s.Reason == buffer.Gaps || s.Reason == buffer.FoundLate {
		return s.Reason
	}
	switch s.Remedies[0] {
	case buffer.MountFolder:
		return buffer.NoFolder
	case buffer.RepairFolder:
		return buffer.Unusable
	case buffer.OtherDisk:
		return buffer.SameDisk
	case buffer.MakeRoom, buffer.RaiseSize:
		return buffer.TooSmall
	}
	return s.Reason
}

// NewBetter compares the last job with the one in which the tape stopped too often.
func NewBetter(s buffer.Source) BetterVM {
	vm := BetterVM{Title: copy.BufferWorks}
	if s.State == buffer.Steady {
		vm.Title = copy.BufferSteady
	}
	now, before := s.Last, s.Before
	vm.Now = copy.BufferNow(format.Count(now.Job), Times(now.Stops+now.Refills), format.Bytes(now.Bytes), s.Path)
	vm.Before = copy.BufferBefore(format.Count(before.Job), Times(before.Stops+before.Refills), format.Bytes(before.Bytes))
	vm.Full = copy.BufferFullTape(AboutTimes(now.ForTape()), format.Count(before.ForTape()))
	return vm
}

// piece is a part of a text, which is a path or a command if Code is set.
type piece struct {
	Text string
	Code bool
}

func pieces(text string) (all []piece) {
	for i, part := range strings.Split(text, "`") {
		if part != "" {
			all = append(all, piece{part, i%2 == 1})
		}
	}
	return all
}
