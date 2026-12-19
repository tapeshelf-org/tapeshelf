package settings

import (
	"encoding/json"
	"fmt"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/a-h/templ"

	"github.com/mikolajmikolajczyk/tapeshelf/internal/app"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/config"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/notify"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/web/copy"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/web/format"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/web/routes"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/web/ui"
)

// The names of the fields are those of the settings, so an error finds its field by
// itself. The mail server is the exception: one setting has two fields. A tick of the
// rules is named by its channel and event, as in "phone.problem".
const (
	fieldVersion = "version"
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

// SelectVM is a time of day.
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

// ResultVM is what became of a test. It is empty before there was one.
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

type TickVM struct {
	Name, Label string
	On, Locked  bool
}

func newNotify(s config.Settings, typed url.Values, wrong map[string]string) NotifyVM {
	n := s.Notify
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
		SaveURL: routes.SettingsChange(), Version: strconv.FormatInt(s.Version, 10),

		Topic:  field(fieldTopic, copy.SettingsNotifyTopic, copy.SettingsNotifyTopicSample, n.NtfyURL, n.NtfyURL.Value),
		MailTo: field(fieldMailTo, copy.SettingsNotifyMailTo, copy.SettingsNotifyMailSample, n.MailTo, n.MailTo.Value),
		Server: field(fieldServer, copy.SettingsNotifyServer, copy.SettingsNotifyServerSample, n.SMTPURL, server),
		User:   field(fieldUser, copy.SettingsNotifyUser, copy.SettingsNotifyUserSample, n.SMTPURL, user),
		Extra:  n.ExtraURLs.Value, ExtraLock: LockVM{n.ExtraURLs.EnvVar},

		Phone:  newTest(notify.Ntfy, copy.SettingsNotifyPhone, n.NtfyURL.Value != ""),
		Email:  newTest(notify.Email, copy.SettingsNotifyEmail, mailReady(n)),
		Others: newTest(notify.Extra, copy.SettingsNotifyExtra, true),

		From:       newTimes(fieldFrom, copy.SettingsNotifyQuiet, n.QuietFrom, typed, wrong),
		To:         newTimes(fieldTo, copy.SettingsNotifyQuietEnd, n.QuietTo, typed, wrong),
		QuietNote:  quietNote(n.QuietFrom.Value, n.QuietTo.Value),
		RulesError: wrong[fieldRules],
	}
	vm.MailLocks = locks(n.MailTo, n.SMTPURL)
	vm.MailHere = len(vm.MailLocks) == 0
	vm.QuietLocks = locks(n.QuietFrom, n.QuietTo)

	anyPhone, anyEmail := false, false
	for _, rule := range effective(n) {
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
	return notifyID + "-" + strings.NewReplacer("notify.", "", ".", "-", "_", "-").Replace(name)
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

func newResult(r notify.Result, now time.Time) ResultVM {
	vm := ResultVM{ID: testID(r.Channel), Text: r.Detail}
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
	vm.Text = copy.SettingsNotifyResult(vm.Ok, timeOf(now), r.Detail)
	return vm
}

// timeOf is the time of something that has just happened: "21:02".
func timeOf(now time.Time) string {
	_, clock, _ := strings.Cut(format.DateTime(now, now), ", ")
	return clock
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

// ticked reads a checkbox. It has a hidden field with "false" before it, because a browser
// sends nothing for one without a tick.
func ticked(v url.Values, name string) (on, sent bool) {
	all := v[name]
	if len(all) == 0 {
		return false, false
	}
	return all[len(all)-1] == "true", true
}

// changes returns the settings that differ from those before, so that a default stays one
// until somebody changes it. The form does not send a locked value, and app refuses one
// that comes anyway.
func changes(before config.NotificationSettings, v url.Values) map[string]json.RawMessage {
	set := map[string]json.RawMessage{}
	put := func(name string, value any) {
		encoded, err := json.Marshal(value)
		if err != nil {
			panic(err) // text and truth values can always be encoded
		}
		set[name] = encoded
	}
	for _, one := range []struct {
		name   string
		before config.Setting[string]
	}{{fieldTopic, before.NtfyURL}, {fieldMailTo, before.MailTo}, {fieldFrom, before.QuietFrom}, {fieldTo, before.QuietTo}} {
		if !v.Has(one.name) {
			continue
		}
		if value := strings.TrimSpace(v.Get(one.name)); value != one.before.Value {
			put(one.name, value)
		}
	}

	if v.Has(fieldServer) || v.Has(fieldUser) {
		server, user := mailServer(before.SMTPURL.Value)
		newServer, newUser := strings.TrimSpace(v.Get(fieldServer)), strings.TrimSpace(v.Get(fieldUser))
		if newServer != server || newUser != user {
			put(fieldSMTP, mailURL(newServer, newUser))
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
			put(fieldWeekly, true) // a tick switches it on again
		}
	}
	if changed {
		put(fieldRules, rules)
	}
	return set
}

// mailServer divides the address of a mail server, which has no password. The server has
// its scheme only if its port does not imply it; see mailURL.
func mailServer(address string) (server, user string) {
	u, err := url.Parse(address)
	if err != nil || address == "" {
		return "", ""
	}
	server = u.Host
	if mailScheme(server) != u.Scheme {
		server = u.Scheme + "://" + server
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

// problemsOf returns the messages of an error by field, each with the name that the page
// gives to the field. It is empty if the error is about something else.
func problemsOf(err error) map[string]string {
	f := app.Explain(err)
	all, _ := f.Details["problems"].([]map[string]any)
	if len(all) == 0 {
		all = []map[string]any{{"field": f.Details["field"], "message": f.Message}}
	}
	labels := map[string]struct{ field, label string }{
		fieldTopic: {fieldTopic, copy.SettingsNotifyTopic}, fieldMailTo: {fieldMailTo, copy.SettingsNotifyMailTo},
		fieldSMTP: {fieldServer, copy.SettingsNotifyServer}, fieldFrom: {fieldFrom, copy.SettingsNotifyQuiet},
		fieldTo: {fieldTo, copy.SettingsNotifyQuietEnd}, fieldRules: {fieldRules, copy.SettingsNotifyWhat},
		fieldWeekly: {fieldRules, weeklyName()},
	}
	wrong := map[string]string{}
	for _, problem := range all {
		name, _ := problem["field"].(string)
		message, _ := problem["message"].(string)
		to, known := labels[name]
		if !known {
			return nil // the message next to the form has all of them
		}
		if reason, ok := strings.CutPrefix(message, name+" "); ok {
			message = copy.SettingsFieldError(to.label, reason)
		}
		wrong[to.field] = message
	}
	return wrong
}

func weeklyName() string {
	name, _ := copy.SettingsNotifyEvent(string(config.EventWeeklySummary))
	return name
}
