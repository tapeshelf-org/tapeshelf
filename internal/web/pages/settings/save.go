package settings

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"maps"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/a-h/templ"

	"github.com/mikolajmikolajczyk/tapeshelf/internal/app"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/config"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/fault"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/web/copy"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/web/format"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/web/render"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/web/sse"
)

// Form is the form of one page. The forms of all pages go to the same address, as the
// changes do in the API. Each sends the id of its fragment along, so that Save finds it
// again: only the fields of this form count, and an error comes back in it. All settings
// have one version, but a form is refused only if one of its own has changed; see versionOf.
//
// The handler of a page implements this, and package web gives it to NewSave.
type Form interface {
	// formID is the id of the fragment.
	formID() string
	// changes returns the settings that differ from those before, so that a default stays
	// one until somebody changes it. The form does not send a locked value, and app
	// refuses one that comes anyway.
	changes(before config.Settings, sent url.Values) changes
	// places says where the error of each setting goes.
	places() map[string]place
	// answer returns the form as it is now, and everything else that the change has
	// touched. After a mistake, e has what was typed. ctx has the caller.
	answer(ctx context.Context, s config.Settings, e entry) (templ.Component, error)
}

// The fields that every form has.
const (
	fieldForm    = "part" // not "form", which would hide the property with which htmx finds the form
	fieldVersion = "version"
)

// entry is what became of a form that was sent. It is empty for a form that nobody has
// touched.
type entry struct {
	typed url.Values
	wrong map[string]string // messages by field
	saved string            // a sentence with the time
}

// place is a field of a form, with the name that it has on the page.
type place struct{ field, label string }

// SaveApp is what Save needs.
type SaveApp interface {
	Settings(ctx context.Context) (config.Settings, error)

	ChangeSettings(ctx context.Context, version int64, values map[string]json.RawMessage) (config.Settings, error)
}

// SaveHandler takes the changes of all pages.
type SaveHandler struct {
	render render.Renderer
	live   *sse.Live
	app    SaveApp
	now    func() time.Time
	forms  map[string]Form
}

func NewSave(rd render.Renderer, live *sse.Live, a SaveApp, now func() time.Time, forms ...Form) *SaveHandler {
	h := &SaveHandler{render: rd, live: live, app: a, now: now, forms: map[string]Form{}}
	for _, f := range forms {
		h.forms[f.formID()] = f
	}
	return h
}

// Save stores what was changed in one of the forms.
func (h *SaveHandler) Save(w http.ResponseWriter, r *http.Request) {
	r.ParseForm() // what cannot be read is missing, and app says so
	form := h.forms[r.Form.Get(fieldForm)]
	if form == nil {
		h.render.FailAction(w, r, r.Form.Get(fieldForm), fault.New(fault.BadRequest, "%s", copy.SettingsNoForm))
		return
	}
	before, err := h.settings(r.Context())
	if err != nil {
		h.live.Answer(w, r, form.formID(), err)
		return
	}
	version := basedOn(r.Form.Get(fieldVersion), before, form.places())
	after, err := h.app.ChangeSettings(r.Context(), version, form.changes(before, r.Form))
	if err != nil {
		h.refused(w, r, form, before, err)
		return
	}
	answer, err := form.answer(r.Context(), after, entry{saved: copy.SettingsSaved(timeOf(h.now()))})
	if err != nil {
		h.live.Answer(w, r, form.formID(), err)
		return
	}
	h.render.OK(w, r, answer)
}

// versionOf is the hidden field of a form: the version of all settings, and a mark of those that
// the form has. So somebody may save two forms one after the other, or go on typing while
// somebody else changes what is on another page.
func versionOf(s config.Settings, own map[string]place) string {
	return strconv.FormatInt(s.Version, 10) + "-" + markOf(s, own)
}

// basedOn returns the version on which the changes of a form are based. If none of its settings
// has changed since, that is the one of now.
func basedOn(sent string, now config.Settings, own map[string]place) int64 {
	number, mark, marked := strings.Cut(sent, "-")
	if marked && mark == markOf(now, own) {
		return now.Version
	}
	version, _ := strconv.ParseInt(number, 10, 64)
	return version
}

func markOf(s config.Settings, own map[string]place) string {
	encoded, err := json.Marshal(s)
	if err != nil {
		panic(err) // the API sends the same
	}
	var groups map[string]json.RawMessage
	json.Unmarshal(encoded, &groups)
	sum := sha256.New()
	for _, name := range slices.Sorted(maps.Keys(own)) {
		group, key, _ := strings.Cut(name, ".")
		var all map[string]json.RawMessage
		json.Unmarshal(groups[group], &all)
		if all[key] == nil {
			panic("there is no setting " + name)
		}
		fmt.Fprintf(sum, "%s %s\n", name, all[key])
	}
	return hex.EncodeToString(sum.Sum(nil)[:8])
}

func (h *SaveHandler) settings(ctx context.Context) (config.Settings, error) {
	return h.app.Settings(ctx)
}

// refused puts an error next to its field, with everything that was typed. One that is
// about no field goes next to the form.
func (h *SaveHandler) refused(w http.ResponseWriter, r *http.Request, form Form, before config.Settings, refusal error) {
	if wrong := problemsOf(refusal, form.places()); len(wrong) > 0 {
		answer, err := form.answer(r.Context(), before, entry{typed: r.Form, wrong: wrong})
		if err == nil {
			h.render.FailPage(w, r, refusal, func(string) templ.Component { return answer })
			return
		}
	}
	h.live.Answer(w, r, form.formID(), refusal)
}

// problemsOf returns the messages of an error by field, each with the names that the page
// gives to the settings. It is empty if the error is about something else.
func problemsOf(err error, places map[string]place) map[string]string {
	f := app.Explain(err)
	all, _ := f.Details["problems"].([]map[string]any)
	if len(all) == 0 {
		all = []map[string]any{{"field": f.Details["field"], "message": f.Message}}
	}
	wrong := map[string]string{}
	for _, problem := range all {
		name, _ := problem["field"].(string)
		message, _ := problem["message"].(string)
		to, known := places[name]
		if !known {
			return nil // the message next to the form has all of them
		}
		if reason, ok := strings.CutPrefix(message, name+" "); ok {
			message = copy.SettingsFieldError(to.label, reason)
		}
		// An error can mention another field.
		for name, other := range places {
			message = strings.ReplaceAll(message, name, copy.SettingsFieldName(other.label))
		}
		wrong[to.field] = message
	}
	return wrong
}

// changes are settings by name, in JSON.
type changes map[string]json.RawMessage

func (c changes) put(name string, value any) {
	encoded, err := json.Marshal(value)
	if err != nil {
		panic(err) // text, numbers and truth values can always be encoded
	}
	c[name] = encoded
}

// text compares a field that has the name of its setting.
func (c changes) text(sent url.Values, name string, before config.Setting[string]) {
	if !sent.Has(name) {
		return
	}
	if value := strings.TrimSpace(sent.Get(name)); value != before.Value {
		c.put(name, value)
	}
}

// number does the same. app has the message for something that is no number.
func (c changes) number(sent url.Values, name string, before config.Setting[int]) {
	if !sent.Has(name) {
		return
	}
	typed := strings.TrimSpace(sent.Get(name))
	value, err := strconv.Atoi(typed)
	switch {
	case err != nil:
		c.put(name, typed)
	case value != before.Value:
		c.put(name, value)
	}
}

func (c changes) tick(sent url.Values, name string, before config.Setting[bool]) {
	if on, ok := ticked(sent, name); ok && on != before.Value {
		c.put(name, on)
	}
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

// timeOf is the time of something that has just happened: "21:02".
func timeOf(now time.Time) string {
	_, clock, _ := strings.Cut(format.DateTime(now, now), ", ")
	return clock
}
