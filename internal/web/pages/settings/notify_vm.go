package settings

import (
	"fmt"
	"net/url"
	"slices"
	"strings"
	"time"

	"github.com/a-h/templ"

	"github.com/mikolajmikolajczyk/tapeshelf/internal/config"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/notify"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/notify/notices"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/web/copy"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/web/format"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/web/routes"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/web/ui"
)

// The names of the fields are those of the settings, so an error finds its field by
// itself. The mail server is the exception: one setting has two fields. A tick of the
// rules is named by its channel and event, as in "phone.problem".
const (
	fieldChannel = "channel"

	fieldTopic  = "notify.ntfy_url"
	fieldMailTo = "notify.mail_to"
	fieldSMTP   = "notify.smtp_url" // only in errors
	fieldServer = "notify.smtp_server"
	fieldUser   = "notify.smtp_user"
	fieldFrom   = "notify.quiet_from"
	fieldTo     = "notify.quiet_to"
	fieldRules  = "notify.rules" // only in errors
	fieldWeekly = "notify.weekly_summary"

	fieldAddress = "web.base_url" // here, because the links in messages begin with it

	phone = "phone."
	email = "email."
)

type NotifyPageVM struct {
	Frame FrameVM
	Form  templ.Component
}

// NotifyVM is the form.
type NotifyVM struct {
	SaveURL, Version string
	Saved            string // when, right after it

	Topic                FieldVM
	MailTo, Server, User FieldVM
	MailHere             bool // nothing about the mail is locked
	MailLocks            []LockVM
	Extra                []string // the services, without their addresses
	ExtraLock            LockVM
	Phone, Email, Others TestVM
	Address              FieldVM

	Rules      []RuleVM
	RulesError string
	Missing    []string
	From, To   SelectVM
	QuietNote  string
	QuietLocks []LockVM
}

// FieldVM is a line of text.
type FieldVM struct {
	ID, Name, Label, Sample string
	Value                   string
	Locked                  bool
	Lock                    LockVM
	Error                   string
}

// ErrorID is the id of the error, or "" without one.
func (f FieldVM) ErrorID() string {
	if f.Error == "" {
		return ""
	}
	return f.ID + "-error"
}

// SelectVM is a choice from a list.
type SelectVM struct {
	ID, Name, Label, Error string
	Locked                 bool
	Options                []OptionVM
}

// TestVM is a button that sends a test, with the place for the result.
type TestVM struct {
	Button ui.Action
	Result ResultVM
}

// ResultVM is what became of the last message, or of a test. It is empty before there was one.
type ResultVM struct {
	ID, Text        string
	Ok, Bad, Partly bool
}

// RuleVM says which channels get an event.
type RuleVM struct {
	Event, Name, Note string
	Phone, Email      TickVM
	Off               bool // because of a variable, which Lock names
	Lock              LockVM
}

// TickVM is a checkbox.
type TickVM struct {
	Name, Label string
	On, Locked  bool
	Lock        LockVM
	Error       string
}

func newNotify(s config.Settings, last []notices.Last, e entry, now time.Time) NotifyVM {
	n, typed, wrong := s.Notify, e.typed, e.wrong
	server, user := mailServer(n.SMTPURL.Value)
	field := func(name, label, sample string, setting config.Setting[string], value string) FieldVM {
		f := FieldVM{
			ID: idOf(name), Name: name, Label: label, Sample: sample, Value: value,
			Locked: setting.Source == config.FromEnv, Lock: LockVM{setting.EnvVar}, Error: wrong[name],
		}
		if again, ok := typed[name]; ok && !f.Locked {
			f.Value = withoutSecret(again[0])
		}
		return f
	}
	vm := NotifyVM{
		SaveURL: routes.SettingsChange(), Version: versionOf(s, notifyPlaces), Saved: e.saved,

		Topic:  field(fieldTopic, copy.SettingsNotifyTopic, copy.SettingsNotifyTopicSample, n.NtfyURL.Setting, n.NtfyURL.Value),
		MailTo: field(fieldMailTo, copy.SettingsNotifyMailTo, copy.SettingsNotifyMailSample, n.MailTo.Setting, n.MailTo.Value),
		Server: field(fieldServer, copy.SettingsNotifyServer, copy.SettingsNotifyServerSample, n.SMTPURL.Setting, server),
		User:   field(fieldUser, copy.SettingsNotifyUser, copy.SettingsNotifyUserSample, n.SMTPURL.Setting, user),
		Extra:  n.ExtraURLs.Value, ExtraLock: LockVM{n.ExtraURLs.EnvVar},

		Address: field(fieldAddress, copy.SettingsNotifyAddress, copy.SettingsNotifyAddressSample, s.Web.BaseURL, s.Web.BaseURL.Value),

		Phone:  newTest(notify.Ntfy, copy.SettingsNotifyPhone, n.NtfyURL.Value != ""),
		Email:  newTest(notify.Email, copy.SettingsNotifyEmail, mailReady(n)),
		Others: newTest(notify.Extra, copy.SettingsNotifyExtra, true),

		From:       newTimes(fieldFrom, copy.SettingsNotifyQuiet, n.QuietFrom, typed, wrong),
		To:         newTimes(fieldTo, copy.SettingsNotifyQuietEnd, n.QuietTo, typed, wrong),
		QuietNote:  quietNote(n.QuietFrom.Value, n.QuietTo.Value),
		RulesError: wrong[fieldRules],
	}
	for _, t := range []*TestVM{&vm.Phone, &vm.Email, &vm.Others} {
		t.addLast(last, now)
	}
	vm.MailLocks = locks(n.MailTo.Setting, n.SMTPURL.Setting)
	vm.MailHere = len(vm.MailLocks) == 0
	vm.QuietLocks = locks(n.QuietFrom, n.QuietTo)

	anyPhone, anyEmail := false, false
	for _, rule := range effective(n) {
		if !s.Occurs(rule.Event) {
			continue // a save leaves its rule alone
		}
		row := newRule(rule, n, typed)
		anyPhone, anyEmail = anyPhone || row.Phone.On, anyEmail || row.Email.On
		vm.Rules = append(vm.Rules, row)
	}
	if anyPhone && n.NtfyURL.Value == "" {
		vm.Missing = append(vm.Missing, copy.SettingsNotifyMissing(copy.SettingsNotifyPhone))
	}
	if anyEmail && !mailReady(n) {
		vm.Missing = append(vm.Missing, copy.SettingsNotifyMissing(copy.SettingsNotifyEmail))
	}
	return vm
}

func idOf(name string) string {
	return notifyID + "-" + strings.NewReplacer("notify.", "", "web.", "", ".", "-", "_", "-").Replace(name)
}

func mailReady(n config.NotificationSettings) bool {
	return n.MailTo.Value != "" && n.SMTPURL.Value != ""
}

// locks has a line for each of the values that comes from a variable.
func locks(settings ...config.Setting[string]) []LockVM {
	var all []LockVM
	for _, s := range settings {
		if s.Source == config.FromEnv {
			all = append(all, LockVM{s.EnvVar})
		}
	}
	return all
}

func newTest(channel notify.Channel, name string, ready bool) TestVM {
	return TestVM{
		Button: ui.Action{
			Label: copy.SettingsNotifyTest, Of: name, URL: routes.SettingsNotifyTest(), Name: fieldChannel, Value: string(channel),
			Target: "#" + notifyID, Size: ui.Size40, Disabled: !ready,
		},
		Result: ResultVM{ID: testID(channel)},
	}
}

// addLast shows what became of the last message, if the channel is still set up.
func (t *TestVM) addLast(last []notices.Last, now time.Time) {
	i := slices.IndexFunc(last, func(m notices.Last) bool { return testID(m.Channel) == t.Result.ID })
	if i >= 0 && !t.Button.Disabled {
		t.Result = newLast(last[i], now)
	}
}

// PhoneTest is the button for the phone with its result, for a fragment of another page. Its
// template has TestResult, too.
func PhoneTest(s config.NotificationSettings, last []notices.Last, fragment string, now time.Time) TestVM {
	t := newTest(notify.Ntfy, copy.SettingsNotifyPhone, s.NtfyURL.Value != "")
	t.Button.Target = "#" + fragment
	t.addLast(last, now)
	return t
}

// newResult is for a test that has just ended.
func newResult(r notify.Result, now time.Time) ResultVM {
	return resultOf(r, timeOf(now), r.Detail)
}

// newLast is for the message that a channel got last, which nobody has to have watched.
func newLast(m notices.Last, now time.Time) ResultVM {
	text := copy.SettingsNotifyLast(m.Title, m.Detail)
	if m.Retries {
		text += copy.SettingsNotifyRetries
	}
	return resultOf(m.Result, format.DateTime(m.At, now), text)
}

func resultOf(r notify.Result, at, text string) ResultVM {
	vm := ResultVM{ID: testID(r.Channel), Text: text}
	switch r.Status {
	case notify.Sent:
		vm.Ok = true
	case notify.PartlySent:
		vm.Partly = true
	case notify.Failed:
		vm.Bad = true
	default: // notify.NotConfigured: nothing was tried
		return vm
	}
	vm.Text = copy.SettingsNotifyResult(vm.Ok, at, text)
	return vm
}

// newTimes has every full hour. Another value came from compose.yml or from the API, and
// stays until somebody chooses another one.
func newTimes(name, label string, setting config.Setting[string], typed url.Values, wrong map[string]string) SelectVM {
	vm := SelectVM{ID: idOf(name), Name: name, Label: label, Error: wrong[name], Locked: setting.Source == config.FromEnv}
	value := setting.Value
	if again, ok := typed[name]; ok && !vm.Locked {
		value = again[0]
	}
	times := []string{setting.Value}
	for hour := range 24 {
		times = append(times, fmt.Sprintf("%02d:00", hour))
	}
	slices.Sort(times)
	for _, t := range slices.Compact(times) {
		vm.Options = append(vm.Options, OptionVM{Value: t, Label: t, Selected: t == value})
	}
	return vm
}

func quietNote(from, to string) string {
	switch {
	case from == to:
		return copy.SettingsNotifyQuietNone
	case from > to: // over midnight
		return copy.SettingsNotifyQuietMorning
	}
	return copy.SettingsNotifyQuietUntil(to)
}

// effective returns the rules as they work: without the weekly summary, if it is
// switched off as a whole.
func effective(n config.NotificationSettings) []config.NotifyRule {
	rules := slices.Clone(n.Rules)
	for i := range rules {
		if rules[i].Event == config.EventWeeklySummary && !n.WeeklySummary.Value {
			rules[i].Phone, rules[i].Email = false, false
		}
	}
	return rules
}

func newRule(rule config.NotifyRule, n config.NotificationSettings, typed url.Values) RuleVM {
	event := string(rule.Event)
	vm := RuleVM{Event: event}
	vm.Name, vm.Note = copy.SettingsNotifyEvent(event)
	switch rule.Event {
	case config.EventJobFinished:
		longer := ""
		if rule.MinJobSeconds > 0 {
			longer = format.Duration(time.Duration(rule.MinJobSeconds) * time.Second)
		}
		vm.Note = copy.SettingsNotifyLonger(longer)
	case config.EventWeeklySummary:
		vm.Off = !n.WeeklySummary.Value && n.WeeklySummary.Source == config.FromEnv
		vm.Lock = LockVM{n.WeeklySummary.EnvVar}
	}
	tick := func(channel, name string, on bool) TickVM {
		t := TickVM{Name: channel + event, Label: copy.SettingsNotifyTick(vm.Name, name), On: on, Locked: vm.Off}
		if again, ok := ticked(typed, t.Name); ok && !vm.Off {
			t.On = again
		}
		return t
	}
	vm.Phone = tick(phone, copy.SettingsNotifyPhone, rule.Phone)
	vm.Email = tick(email, copy.SettingsNotifyEmail, rule.Email)
	return vm
}

func (h *NotifyHandler) changes(all config.Settings, v url.Values) changes {
	before, set := all.Notify, changes{}
	set.text(v, fieldTopic, before.NtfyURL.Setting)
	set.text(v, fieldMailTo, before.MailTo.Setting)
	set.text(v, fieldAddress, all.Web.BaseURL)
	set.text(v, fieldFrom, before.QuietFrom)
	set.text(v, fieldTo, before.QuietTo)

	if v.Has(fieldServer) || v.Has(fieldUser) {
		server, user := mailServer(before.SMTPURL.Value)
		newServer, newUser := strings.TrimSpace(v.Get(fieldServer)), strings.TrimSpace(v.Get(fieldUser))
		if newServer != server || newUser != user {
			set.put(fieldSMTP, mailURL(newServer, newUser))
		}
	}

	rules, changed := slices.Clone(before.Rules), false
	for i, works := range effective(before) {
		wanted := works
		if on, sent := ticked(v, phone+string(works.Event)); sent {
			wanted.Phone = on
		}
		if on, sent := ticked(v, email+string(works.Event)); sent {
			wanted.Email = on
		}
		if wanted == works {
			continue
		}
		rules[i], changed = wanted, true
		if works.Event == config.EventWeeklySummary && !before.WeeklySummary.Value {
			set.put(fieldWeekly, true) // a tick switches it on again
		}
	}
	if changed {
		set.put(fieldRules, rules)
	}
	return set
}

// mailServer divides the address of a mail server, which has no password. The server has
// its scheme only if its port does not imply it; see mailURL.
func mailServer(address string) (server, user string) {
	// A user that is masked (config.Settings.ForReaders) is no valid part of a URL.
	const masked = "://…@"
	u, err := url.Parse(strings.Replace(address, masked, "://masked@", 1))
	if err != nil || address == "" {
		return "", ""
	}
	server = u.Host
	if mailScheme(server) != u.Scheme {
		server = u.Scheme + "://" + server
	}
	if strings.Contains(address, masked) {
		return server, "…"
	}
	return server, u.User.Username()
}

// mailURL puts the two fields together. app checks the result.
func mailURL(server, user string) string {
	if server == "" && user == "" {
		return ""
	}
	scheme, host, found := strings.Cut(server, "://")
	if !found {
		scheme, host = mailScheme(server), server
	}
	if user != "" {
		host = url.User(user).String() + "@" + host
	}
	return scheme + "://" + host
}

// mailScheme is what a server without a scheme gets.
func mailScheme(server string) string {
	if u, err := url.Parse("//" + server); err == nil && u.Port() != "" && u.Port() != "465" {
		return "smtp"
	}
	return "smtps"
}

// withoutSecret is for a value that comes back with an error. If somebody has typed a
// password or a token into an address, it is not on the page again.
func withoutSecret(typed string) string {
	if i := strings.IndexAny(typed, "?#"); i >= 0 {
		typed = typed[:i]
	}
	scheme, rest, found := strings.Cut(typed, "://")
	if !found {
		scheme, rest = "", typed
	}
	user, host, signedIn := strings.Cut(rest, "@")
	if i := strings.LastIndex(rest, "@"); i >= 0 {
		user, host = rest[:i], rest[i+1:]
	}
	switch {
	case !signedIn || !found && !strings.Contains(user, ":"): // as in an email address
		return typed
	case found:
		return scheme + "://" + host
	}
	return host
}

func (h *NotifyHandler) places() map[string]place { return notifyPlaces }

var notifyPlaces = map[string]place{
	fieldTopic: {fieldTopic, copy.SettingsNotifyTopic}, fieldMailTo: {fieldMailTo, copy.SettingsNotifyMailTo},
	fieldSMTP: {fieldServer, copy.SettingsNotifyServer}, fieldFrom: {fieldFrom, copy.SettingsNotifyQuiet},
	fieldTo: {fieldTo, copy.SettingsNotifyQuietEnd}, fieldRules: {fieldRules, copy.SettingsNotifyWhat},
	fieldWeekly: {fieldRules, weeklyName()}, fieldAddress: {fieldAddress, copy.SettingsNotifyAddress},
}

func weeklyName() string {
	name, _ := copy.SettingsNotifyEvent(string(config.EventWeeklySummary))
	return name
}
