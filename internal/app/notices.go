package app

import (
	"cmp"
	"context"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/tapeshelf-org/tapeshelf/internal/buffer"
	"github.com/tapeshelf-org/tapeshelf/internal/collection"
	"github.com/tapeshelf-org/tapeshelf/internal/collection/copying"
	"github.com/tapeshelf-org/tapeshelf/internal/config"
	"github.com/tapeshelf-org/tapeshelf/internal/job"
	"github.com/tapeshelf-org/tapeshelf/internal/library"
	"github.com/tapeshelf-org/tapeshelf/internal/notify"
	"github.com/tapeshelf-org/tapeshelf/internal/notify/notices"
	"github.com/tapeshelf-org/tapeshelf/internal/paging"
	"github.com/tapeshelf-org/tapeshelf/internal/problem"
	"github.com/tapeshelf-org/tapeshelf/internal/scan"
	"github.com/tapeshelf-org/tapeshelf/internal/summary"
	"github.com/tapeshelf-org/tapeshelf/internal/tape/drives"
	"github.com/tapeshelf-org/tapeshelf/internal/tape/ejecting"
	"github.com/tapeshelf-org/tapeshelf/internal/web/copy"
	"github.com/tapeshelf-org/tapeshelf/internal/web/format"
	"github.com/tapeshelf-org/tapeshelf/internal/web/routes"
)

const (
	// newsFor is how long the end of a job is worth a message. An instance that was off for
	// longer does not tell about it; the weekly summary has what was written.
	newsFor = 24 * time.Hour
	// waitsFor is how long a job may wait without a question before that is a problem. A drive
	// needs a moment after a start, and whoever wants to clean it is getting the cartridge.
	waitsFor = 5 * time.Minute
	// backupsMissing is how old the newest backup has to be before failures are a problem. One
	// night without the NAS is none.
	backupsMissing = 48 * time.Hour
)

// Notices is the only list of what the user is told. Each event has its rule in the settings;
// docs/product.md, "Notifications", says the same to the user. The methods below are the
// questions: each asks what is so now, from the same source as the page about it.
//
// To tell something new, return one more notices.Notice from the method of its event.
func (a *App) Notices() []notices.Event {
	// No event but tape_needed has notices apart.
	several := func(title func(string) string, one, many string) func(int, []string) string {
		return func(n int, _ []string) string { return title(format.CountOf(n, one, many)) }
	}
	tapes := func(n int, computers []string) string {
		count := ""
		if n > 0 {
			count = format.CountOf(n, "tape", "tapes")
		}
		return copy.NoticeTapesAnd(count, copy.And(computers...))
	}
	return []notices.Event{
		{
			Name: config.EventProblem, Priority: notify.High, Urgent: true, EveryMorning: true, Find: a.problemNotices,
			Several: several(copy.NoticeProblems, "problem is", "problems are"), Page: routes.Problems(),
		},
		{
			Name: config.EventTapeNeeded, Find: a.tapeNotices,
			Several: tapes, Page: routes.Jobs(),
		},
		{
			Name: config.EventJobFinished, Find: a.finishedNotices,
			Several: several(copy.NoticeFinished, "job has", "jobs have"), Page: routes.JobHistory(""),
		},
		{
			Name: config.EventCheckOrCopyDue, OnceADay: true, Find: a.dueNotices,
			Several: several(copy.NoticeDueTapes, "tape is", "tapes are"), Page: routes.Tapes(),
		},
		{
			Name: config.EventExporterFailed, Find: a.exporterNotices,
			Several: several(copy.NoticeExporters, "exporter has", "exporters have"), Page: routes.Collections(),
		},
		{
			Name: config.EventTapeEjected, Find: a.ejectNotices,
			Several: several(copy.NoticeEjects, "tape", "tapes"), Page: routes.Jobs(),
		},
		{
			Name: config.EventBufferNeeded, Find: a.bufferNotices,
			Several: several(copy.NoticeBuffers, "folder", "folders"), Page: routes.Buffer(),
		},
		{
			Name: config.EventWeeklySummary, Priority: notify.Low, Find: a.weeklyNotices,
			Several: func(int, []string) string { return copy.NoticeWeekly }, Page: routes.Overview(), // there is never more than one
		},
	}
}

// tellsAboutTapes reports whether a message about a tape has a way to the user.
func (a *App) tellsAboutTapes(ctx context.Context) (bool, error) {
	if a.notifier == nil { // as in a test
		return false, nil
	}
	s, err := a.settings.Get(ctx)
	return slices.ContainsFunc(notices.Channels(notices.RuleOf(s.Notify, config.EventTapeNeeded)), func(c notify.Channel) bool {
		return a.notifier.Reaches(s.Notify, c)
	}), err
}

// tapeNotices returns the tapes that somebody has to insert now. Whether a tape may be erased
// is a question, so that is a problem. A tape that a job ejects to get another one has no
// message of its own.
func (a *App) tapeNotices(ctx context.Context, m notices.Moment) (all []notices.Notice, err error) {
	// The jobs that have not ended are few, so one page has them all.
	page, err := a.jobs.List(ctx, []job.State{job.Waiting}, paging.Request{Limit: paging.MaxLimit})
	if err != nil {
		return nil, err
	}
	for _, j := range page.Items {
		// One that was skipped waits without a drive. Others go first, because the user said so.
		// One that has stepped aside by itself needs its tape all the same.
		if !waitsForTape(j) || !j.HoldsDrive && !j.Wait.Aside || j.Cancelling {
			continue
		}
		want, err := a.wantedTape(ctx, j)
		if err != nil {
			return nil, err
		}
		w := j.Wait
		// Each tape of a job is a notice of its own, and so is another wrong one. A blank tape of
		// another generation is another tape.
		n := notices.Notice{
			Key:     fmt.Sprintf("job/%d/tape/%d/%s/not/%s", j.ID, j.TapeIndex, cmp.Or(w.Tape, "blank "+w.Generation.String()), w.WrongTape),
			Returns: true, Job: j.ID, SnoozedUntil: w.SnoozedUntil, Page: routes.JobInsertTape(j.ID),
		}
		// A snapshot begins at night because of its schedule, and nobody has to get up for it. A
		// job that somebody has run before its time has that time still ahead.
		if at := j.ScheduledAt; j.Automatic && at != nil && !at.After(m.Now) {
			n.NotBefore = m.Morning.Due(*at, *at)
		}
		// The same goes for what follows from it.
		if morning := m.Morning.Due(j.CreatedAt, j.CreatedAt); j.Kind == collection.SnapshotCopyJob && j.Automatic && morning.Sub(j.CreatedAt) < 12*time.Hour {
			n.NotBefore = morning
		}
		title, text := copy.NoticeInsertTape(cmp.Or(w.Tape, want.Number)), []string{}
		if w.WrongTape != "" {
			text = append(text, currentDetail(j)) // what was wrong with it, and that it was ejected
		}
		if w.Reason == job.ReasonTape && want.Kind == library.CaseTape && !want.InDrive && library.Away(want.Tape, want.Places) {
			at := want.Tape.Place
			if want.Trip != nil {
				at = want.Trip.To
			}
			if i := slices.IndexFunc(want.Places, func(p library.Place) bool { return p.ID == at }); i >= 0 {
				text = append(text, copy.NoticeAway(want.Number, want.Places[i].Name, want.Trip != nil))
			}
		}
		if w.Reason == job.ReasonBlankTape {
			generation := ""
			if w.Generation > 0 {
				generation = format.Generation(w.Generation)
			}
			title = copy.NoticeInsertBlank(generation)
			if want.Number != "" && w.WrongTape == "" {
				text = append(text, copy.NoticeBecomes(want.Number))
			}
		}
		around := drives.Around(a.drives.List())
		nameOf := func(serial string) string {
			if d := driveWith(around, serial); d != nil {
				return format.DriveName(*d, nil) // the serial number is in the text
			}
			return ""
		}
		into := cmp.Or(w.Drive, j.Drive)
		if also := w.Also; also != nil {
			title = copy.NoticeInsertAlso(title, also.Tape)
			text = append(text, copy.NoticeWaitsForBoth(number(j), j.Title),
				copy.NoticeEachInto(cmp.Or(w.Tape, copy.NoticeTheBlank), nameOf(into), into, also.Tape, nameOf(also.Drive), also.Drive))
		} else {
			text = append(text, copy.NoticeWaits(number(j), j.Title))
			if name := nameOf(into); len(around) > 1 && name != "" {
				text = append(text, copy.NoticeInto(name, into))
			}
		}
		n.Message = notices.Text(title, lines(text...))
		all = append(all, n)
	}
	away, err := a.awayNotice(ctx, m.Now)
	return append(all, away...), err
}

// awayGrace is how long jobs wait for another computer with their drive before somebody is told. A
// computer that restarts is back before.
const awayGrace = 10 * time.Minute

// awayNotice asks to switch on the computer with the drive, because jobs wait for it. Nobody can
// insert a tape before, so it belongs to the tapes. The key stays as long as the same computers are
// off, so a job more does not repeat the message.
func (a *App) awayNotice(ctx context.Context, now time.Time) ([]notices.Notice, error) {
	away, err := a.Away(ctx)
	if err != nil {
		return nil, err
	}
	return awayNotices(away, now), nil
}

// awayNotices is the notice for what Away has found, if anything.
func awayNotices(away Away, now time.Time) []notices.Notice {
	if len(away.Jobs) == 0 {
		return nil
	}
	computers := slices.Sorted(slices.Values(away.Computers))
	n := len(away.Jobs)
	why, takes := "", ""
	if away.Off {
		why = copy.ElsewhereAwayOff(format.At(away.Since, now))
	}
	if away.Time > 0 {
		takes = format.About(away.Time)
	}
	text := lines(copy.ElsewhereWait(format.CountOf(n, "job", "jobs"), n == 1), copy.ElsewhereWhere(copy.And(away.Computers...), why, takes), copy.ElsewhereLeaveOn)
	return []notices.Notice{{
		Key: "away/" + strings.Join(computers, "/"), Returns: true, ReturnsAtOnce: true, Grace: awayGrace, Page: routes.Jobs(),
		Message: notices.Text(copy.ElsewhereNotice(copy.And(away.Computers...)), text),
		// It is no tape, so the title of several messages names the computers apart.
		Apart: copy.And(away.Computers...),
	}}
}

func number(j job.Job) string { return strconv.FormatInt(j.ID, 10) }

// currentDetail is what the step that runs or waits says.
func currentDetail(j job.Job) string {
	i := slices.IndexFunc(j.Steps, func(s job.Step) bool { return s.State == job.StepRunning })
	if i < 0 {
		return ""
	}
	return j.Steps[i].Detail
}

// ofFolder begins the key of a folder that a scan could not judge.
const ofFolder = "folder/"

// problemNotices returns what is on the page Problems, the jobs that have failed, and backups
// that do not work.
func (a *App) problemNotices(ctx context.Context, m notices.Moment) (all []notices.Notice, err error) {
	open, err := a.Problems(ctx)
	if err != nil {
		return nil, err
	}
	for _, p := range open.All {
		all = append(all, problemNotice(p))
	}
	if open.Scanning {
		for _, key := range m.Open {
			if strings.HasPrefix(key, ofFolder) {
				all = append(all, notices.Notice{Key: key, Unsure: true})
			}
		}
	}

	ended, err := a.endedSince(ctx, job.Failed, m)
	if err != nil {
		return nil, err
	}
	for _, j := range ended {
		// Nothing about it can be resolved, so it is told once.
		all = append(all, notices.Notice{
			Key: "failed/" + number(j), Job: j.ID, Once: true, Page: routes.JobLog(j.ID),
			Message: notices.Text(copy.NoticeFailed(j.Title), lines(j.LastDetail(), copy.NoticeOfJob(number(j), j.Title))),
		})
	}

	if a.catalog.backups == nil { // as in a test
		return all, nil
	}
	why, last := a.catalog.backups.Failing()
	since, text := last, copy.NoticeBackupNever
	if last.IsZero() {
		since = m.Since
	} else {
		text = copy.NoticeBackupLast(format.DateTime(last, m.Now))
	}
	if why != "" && m.Now.Sub(since) >= backupsMissing {
		all = append(all, notices.Notice{
			Key: fmt.Sprintf("backup/%d", since.Unix()), Page: routes.SettingsCatalog(), Message: notices.Text(copy.NoticeBackups, lines(text, why)),
		})
	}
	return all, nil
}

func problemNotice(p Problem) notices.Notice {
	n := notices.Notice{Key: fmt.Sprintf("problem/%d", p.ID), Page: routes.Problems()}
	title, text := "", p.Message
	if p.Job != nil {
		n.Job = p.Job.ID
		if p.Job.Wait != nil {
			n.SnoozedUntil = p.Job.Wait.SnoozedUntil
		}
	}
	// The titles are those of the page.
	switch p.Kind {
	case ProblemErase:
		title, n.Page = copy.NoticeNotBlank, routes.JobInsertTape(p.Job.ID)
	case ProblemPowerCut:
		title = copy.ProblemPowerCut
	case ProblemSource:
		title, text = copy.ProblemSource, cmp.Or(text, p.Why)
	case ProblemWriteError:
		title = copy.ProblemWriteError(p.Tape)
	case ProblemVerifyFailed:
		title = copy.ProblemVerifyFailed(p.Tape)
	case ProblemTapeUnreadable:
		title = copy.ProblemTapeUnreadable(p.Tape)
	case ProblemTapeTooSmall:
		title = copy.ProblemTapeTooSmall(p.Tape)
	case ProblemOnlyCopy:
		title = copy.ProblemOnlyCopy(p.Tape, p.OnlyCopy.Files > 0)
	case ProblemTapeCheck:
		title = copy.ProblemTapeCheck(p.Tape)
	case ProblemTapeNoEnd:
		// Nobody can end it at once, so once is enough. What is only on the tape is the point of it, and if that is
		// nothing, the problem ends with the first count.
		n.Once, n.Unsure = true, !p.NoEnd.Counted
		only := ""
		if f := p.NoEnd; f.OnlyFiles > 0 {
			only = format.CountOf(f.OnlyFiles, "file", "files")
		}
		title, text = copy.ProblemNoEnd(p.Tape), copy.NoticeNoEnd(only, p.NoEnd.OnlyFiles == 1)
	case ProblemDriveDirty:
		title = copy.ProblemDirty
	case ProblemDriveGone:
		title = copy.ProblemDriveGone(p.Gone.Times, p.Gone.Ended)
	case ProblemCommand:
		title = copy.ProblemCommand(p.CollectionName)
	case ProblemFolder:
		n.Key, n.Returns = ofFolder+p.Path, true
		switch title, text = copy.ProblemFolder, p.Scan.Message; p.Scan.Reason {
		case scan.Empty:
			title = copy.ProblemEmpty
		case scan.MostlyGone:
			title = copy.ProblemNotFound
		case scan.Missing:
			if p.Scan.Deletion != nil {
				title = copy.ProblemMissing
			}
		case scan.Changed:
			title = copy.ProblemFolderChanged
		case scan.Unreachable, scan.NotMounted:
			title = copy.ProblemSource
		}
	case ProblemJob:
		var reason job.Reason
		if p.Job.Wait != nil {
			reason = p.Job.Wait.Reason
		}
		n.Key, n.Returns = fmt.Sprintf("job/%d/%s/%s", p.Job.ID, p.Job.State, reason), true
		text = currentDetail(*p.Job)
		switch {
		case p.Job.State == job.Stopped:
			title = copy.NoticeStopped(p.Job.Title)
		case reason == job.ReasonCleaning:
			title, n.Grace = copy.NoticeClean, waitsFor
		case reason == job.ReasonDrive:
			title, n.Grace = copy.NoticeDriveAway, waitsFor
			if serial := p.Job.Wait.Drive; serial != "" {
				text = copy.JobWaitsForSecond(serial) // the step knows only what it did
			}
		case reason == job.ReasonSource:
			title, n.Grace = copy.ProblemSource, waitsFor
		default:
			title = copy.NoticeUndecided
		}
	default: // a new kind, until it has a title here
		title = string(p.Kind)
	}
	if p.Job != nil {
		text = lines(text, copy.NoticeOfJob(number(*p.Job), p.Job.Title))
	}
	n.Message = notices.Text(title, text)
	return n
}

// lines leaves out the empty ones.
func lines(all ...string) string {
	return strings.Join(slices.DeleteFunc(all, func(s string) bool { return s == "" }), "\n")
}

// results says what a job has done: one line for each tape that it has written, or the last one.
func results(j job.Job) (all []string) {
	for _, s := range j.Steps {
		if s.Name == job.StepFinalize && s.Detail != "" {
			all = append(all, s.Detail)
		}
	}
	if len(all) == 0 {
		all = []string{j.LastDetail()}
	}
	return all
}

// endedSince returns the jobs that ended in a state not long ago, the newest first.
func (a *App) endedSince(ctx context.Context, state job.State, m notices.Moment) ([]job.Job, error) {
	page, err := a.jobs.List(ctx, []job.State{state}, paging.Request{Limit: 50})
	if err != nil {
		return nil, err
	}
	return slices.DeleteFunc(page.Items, func(j job.Job) bool {
		return j.FinishedAt == nil || j.FinishedAt.Before(m.Since) || m.Now.Sub(*j.FinishedAt) > newsFor
	}), nil
}

// finishedNotices returns the jobs that were done not long ago. One that was cancelled is no
// news for whoever did that, and one that has failed is a problem.
func (a *App) finishedNotices(ctx context.Context, m notices.Moment) (all []notices.Notice, err error) {
	ended, err := a.endedSince(ctx, job.Done, m)
	if err != nil {
		return nil, err
	}
	for _, j := range ended {
		var took time.Duration
		if j.StartedAt != nil {
			took = j.FinishedAt.Sub(*j.StartedAt)
		}
		text := []string{copy.NoticeTook(number(j), format.Duration(took))}
		if len(j.Tapes) > 0 {
			text = append(text, copy.NoticeOn(copy.And(j.Tapes...)))
		}
		// What became of the work comes first, because files can have been left out.
		text = append(text, results(j)...)
		switch ProofOf(j) {
		case ReadBack:
			text = append(text, copy.NoticeVerified)
		case ComparedOnTheWay:
			text = append(text, copy.NoticeCompared)
		}
		all = append(all, notices.Notice{
			Key: "finished/" + number(j), Job: j.ID, Untold: took <= time.Duration(m.Rule.MinJobSeconds)*time.Second,
			Page: routes.JobLog(j.ID), Message: notices.Text(copy.NoticeDone(j.Title), lines(text...)),
		})
	}
	return all, nil
}

// dueNotices returns the tapes that have to be read back and have no job for that, and the copies
// that are missing because of something that the user can change. Whoever has cancelled a job knows
// it, and one that has failed was told already.
func (a *App) dueNotices(ctx context.Context, m notices.Moment) (all []notices.Notice, err error) {
	due, err := a.ChecksDue(ctx)
	if err != nil {
		return nil, err
	}
	for _, t := range due {
		// If a check has just failed, the problem says what to do now.
		if p, err := problem.OfTape(ctx, a.store.Read(), problem.TapeCheck, t.ID); err != nil {
			return nil, err
		} else if p != nil {
			continue
		}
		day, text := t.FormattedAt, copy.NoticeNeverChecked
		if t.CheckedAt != nil {
			day, text = *t.CheckedAt, copy.NoticeChecked
		}
		why := text(t.Name, format.Date(day, m.Now))
		if t.Suspect {
			why = copy.NoticeSuspect
		}
		if t.CannotRead {
			why += " " + copy.NoticeCannotRead
		}
		all = append(all, notices.Notice{
			Key: fmt.Sprintf("check/%s/%d", t.ID, t.NextCheckAt.Unix()), Page: routes.Tape(t.ID), Message: notices.Text(copy.NoticeCheck(t.ID), why),
		})
	}
	chains, err := a.ChainsNotQueued(ctx)
	if err != nil {
		return nil, err
	}
	for _, d := range chains {
		switch d.Reason {
		case collection.NotBlank, collection.NotDrivable, collection.NotTapeSized, collection.NotHere:
			all = append(all, notices.Notice{
				Key: fmt.Sprintf("snapshot/%s/%d/%s", d.Collection, d.Copy, d.Reason), Page: routes.Jobs(),
				Message: notices.Text(copy.NoticeChain(d.Name, format.Count(d.Copy)), copy.NoticeChainNeeds(string(d.Reason), d.Tape, d.Now, d.Travels, d.From.Chain != "" && d.From.Chain != d.From.ID)),
			})
		}
	}
	copies, err := a.CopiesNotQueued(ctx)
	if err != nil {
		return nil, err
	}
	for _, c := range copies {
		switch c.Reason {
		case collection.NotBlank, collection.NotDrivable, collection.NotTapeSized, copying.NotStaged:
			all = append(all, notices.Notice{
				Key: fmt.Sprintf("copy/%s/%d/%d/%s", c.Collection, c.From.Volume, c.Copy, c.Reason), Page: routes.Jobs(),
				Message: notices.Text(copy.NoticeCopy(format.Count(c.Copy), c.From.Name), copy.NoticeCopyNeeds(c.From.ID, string(c.Reason), format.Bytes(c.Plan.Needed), format.Bytes(c.Plan.Free))),
			})
		}
	}
	return all, nil
}

// exporterNotices returns the collections whose exporter did not answer a job that was about to
// write. It is one notice until the exporter gives a good answer, however often it fails. Whoever
// has asked by hand sees the answer on the page, so that alone is no news.
func (a *App) exporterNotices(ctx context.Context, m notices.Moment) (all []notices.Notice, err error) {
	if a.summaries == nil { // as in a test
		return nil, nil
	}
	collections, err := a.collections.List(ctx)
	if err != nil {
		return nil, err
	}
	for _, c := range collections {
		if c.Settings.Exporter == nil {
			continue
		}
		s, err := a.summaries.Summary(ctx, c.ID)
		if err != nil {
			return nil, err
		}
		if s.Last == nil || s.Last.Failure == nil {
			continue
		}
		key, failure := "exporter/"+c.ID, s.Last.Failure
		if !slices.Contains(m.Open, key) && (failure.Reason != summary.ForWrite || failure.At.Before(m.Since)) {
			continue
		}
		last := copy.NoticeExporterNever
		if s.Last.Run != 0 {
			last = copy.NoticeExporterLast(format.DateTime(s.Last.At, m.Now))
		}
		all = append(all, notices.Notice{
			Key: key, Returns: true, Page: routes.CollectionSettings(c.ID),
			Message: notices.Text(copy.NoticeExporter(c.Name), lines(failure.Message, last)),
		})
	}
	return all, nil
}

// bufferNotices returns the sources that stop the tape too often, as the card on Overview asks
// about them, and those that do not any more. Each is one message however many jobs read from the
// source, and one more when the time of "not now" is over.
func (a *App) bufferNotices(ctx context.Context, _ notices.Moment) (all []notices.Notice, err error) {
	news, err := a.BufferNews(ctx)
	if err != nil {
		return nil, err
	}
	times := func(n int) string { return format.CountOf(n, "time", "times") }
	for _, s := range news.Sources {
		if s.State != buffer.Stops {
			all = append(all, notices.Notice{
				Key: fmt.Sprintf("better/%s/%d", s.Path, s.Before.Job), Page: routes.Buffer(),
				Message: notices.Text(copy.NoticeBufferOK(s.Path), copy.NoticeBufferNow(times(s.Last.ForTape()), format.Count(s.Before.ForTape()))),
			})
			continue
		}
		text := []string{copy.NoticeBufferStops(strconv.FormatInt(s.Last.Job, 10), times(s.Last.Stops+s.Last.Refills), format.Duration(s.Last.Took))}
		if s.NeedsBuffer() {
			text = append(text, copy.NoticeBufferHelps(times(s.Proposal.With.Stops), format.Count(s.Proposal.Without.Stops)))
		} else {
			text = append(text, copy.NoticeBufferChange)
		}
		all = append(all, notices.Notice{
			Key: fmt.Sprintf("stops/%s/%d", s.Path, s.Given.At.Unix()), Page: routes.Buffer(),
			Message: notices.Text(copy.NoticeBuffer(s.Path), lines(append(text, copy.NoticeBufferHow)...)),
		})
	}
	return all, nil
}

// ejectNotices returns the tapes that tapeshelf has ejected because no job needs them, and those
// that a drive did not give out. Whoever has ejected a tape himself knows it.
func (a *App) ejectNotices(ctx context.Context, _ notices.Moment) (all []notices.Notice, err error) {
	ejected, err := ejecting.Ejections(ctx, a.store.Read())
	if err != nil {
		return nil, err
	}
	for _, e := range ejected {
		c := library.Case{}
		if e.Tape != "" {
			if c, err = a.library.Case(ctx, e.Tape); err != nil {
				return nil, err
			}
		}
		title, text := ejectText(e, c)
		if around := drives.Around(a.drives.List()); len(around) > 1 {
			if i := slices.IndexFunc(around, func(d drives.Drive) bool { return d.Serial == e.Drive }); i >= 0 {
				text = append(text, copy.NoticeOutOf(format.DriveName(around[i], nil), e.Drive))
			}
		}
		all = append(all, notices.Notice{
			Key: fmt.Sprintf("eject/%s/%d", e.Drive, e.At.Unix()), Page: routes.Jobs(), Message: notices.Text(title, lines(text...)),
		})
	}
	return all, nil
}

// ejectText says which tape it is, and where it goes as far as the library knows.
func ejectText(e ejecting.Ejection, c library.Case) (title string, text []string) {
	known := copy.NoticeOutNoNumber
	if e.Name != "" {
		known = copy.NoticeOutNamed(e.Name)
	}
	switch {
	case e.Stuck && e.Tape != "":
		return copy.NoticeStuck(e.Tape), []string{copy.NoticeStuckWhy}
	case e.Stuck && e.Blank:
		return copy.NoticeStuckBlank, []string{copy.NoticeStuckWhy}
	case e.Stuck:
		return copy.NoticeStuckUnknown, []string{known, copy.NoticeStuckWhy}
	case e.Blank:
		return copy.NoticeOutBlank, []string{copy.NoticeOutWhy, copy.NoticeOutBlankPut}
	case e.Tape == "":
		return copy.NoticeOutUnknown, []string{known, copy.NoticeOutWhy}
	}
	text = []string{copy.NoticeOutWhy, copy.NoticeOutPut(c.Tape.Name, e.Tape)}
	if i := slices.IndexFunc(c.Places, func(p library.Place) bool { return p.ID == c.Belongs }); i >= 0 && c.Belongs != c.Tape.Place {
		text = append(text, copy.NoticeOutBelongs(c.Places[i].Name))
	}
	return copy.NoticeOut(e.Tape), text
}

// weeklyNotices returns the summary of this week. It comes on Monday morning. An instance
// that was off then sends it later, and only the last one.
func (a *App) weeklyNotices(_ context.Context, m notices.Moment) ([]notices.Notice, error) {
	monday := m.Morning.Due(time.Time{}, m.Now) // the last morning
	for monday.Weekday() != time.Monday {
		monday = m.Morning.Due(time.Time{}, monday.Add(-time.Hour))
	}
	if monday.Before(m.Since) {
		return nil, nil
	}
	return []notices.Notice{{
		Key: "week/" + monday.Format(time.DateOnly), Page: routes.Overview(),
		Message: func(ctx context.Context) (string, string, error) {
			text, err := a.weeklySummary(ctx, monday.AddDate(0, 0, -7), time.Now())
			return copy.NoticeWeekly, text, err
		},
	}}, nil
}

// weeklyWaiting says what waits, as far as anybody knows.
func weeklyWaiting(t Totals) string {
	in := format.CountOf(t.WaitingIn, "collection", "collections")
	switch {
	case t.Waiting > 0 && t.Unscanned > 0:
		return copy.NoticeWaiting(copy.AtLeast(format.Bytes(t.Waiting)), in) + " " + copy.NoticeUnscanned
	case t.Waiting > 0:
		return copy.NoticeWaiting(format.Bytes(t.Waiting), in)
	case t.Unscanned > 0:
		return copy.NoticeWaitingUnknown
	}
	return copy.NoticeWaitingNone
}

// weeklySummary writes what was done since a time, and what there is to do now.
func (a *App) weeklySummary(ctx context.Context, since, now time.Time) (string, error) {
	o, err := a.Overview(ctx)
	if err != nil {
		return "", err
	}
	written, err := a.library.WrittenSince(ctx, since)
	if err != nil {
		return "", err
	}
	collections, err := a.collections.List(ctx)
	if err != nil {
		return "", err
	}
	due, err := a.ChecksDue(ctx)
	if err != nil {
		return "", err
	}
	problems, err := a.Problems(ctx)
	if err != nil {
		return "", err
	}

	var bytes int64
	var tapes []string
	for _, w := range written {
		bytes, tapes = bytes+w.Bytes, append(tapes, w.Tape)
	}
	size := copy.NoticeWeeklyNothing
	if len(tapes) > 0 {
		size = format.Bytes(bytes)
	}
	text := []string{copy.NoticeWritten(format.Date(since, now), size, copy.And(tapes...))}

	text = append(text, weeklyWaiting(o.Totals))
	for _, c := range collections {
		s := c.Statistics
		if c.State == collection.Active && c.Settings.Archive != nil && c.Settings.Archive.NewItems == collection.ItemsLater && s.LaterItems > 0 {
			text = append(text, copy.NoticeChoice(c.Name, format.CountOf(s.LaterItems, "item", "items")+", "+format.Bytes(s.LaterBytes)))
		}
	}

	if o.NotCounted {
		text = append(text, copy.NoticeBlankUnknown)
	} else {
		needed, buy := "", ""
		if n := o.Needed(); n > 0 {
			needed = format.Count(n)
		}
		if o.ToBuy > 0 {
			buy = format.Count(o.ToBuy)
		}
		text = append(text, copy.NoticeBlank(format.CountOf(max(o.Blank, o.InDrives), "blank tape", "blank tapes"), needed, buy))
	}

	if len(due) > 0 {
		var names []string
		for _, t := range due {
			names = append(names, t.ID)
		}
		text = append(text, copy.NoticeDue(copy.And(names...)))
	}
	open := copy.NoticeProblemsNone
	if n := len(problems.All) + problems.More; n > 0 {
		open = copy.NoticeOpen(format.CountOf(n, "problem is", "problems are"))
	}
	return strings.Join(append(text, open), "\n"), nil
}
