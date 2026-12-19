package settings

import (
	"context"
	"encoding/json"
	"net/http"
	"net/url"
	"strconv"
	"time"

	"github.com/a-h/templ"

	"github.com/mikolajmikolajczyk/tapeshelf/internal/access"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/config"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/notify"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/web/copy"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/web/render"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/web/sse"
)

// NotifyApp is what the page Notifications needs.
type NotifyApp interface {
	Settings(ctx context.Context) (config.Settings, error)

	ChangeSettings(ctx context.Context, version int64, values map[string]json.RawMessage) (config.Settings, error)
	TestNotification(ctx context.Context, channel notify.Channel) (notify.Result, error)
}

// notifyID is the only fragment. All fields are in one form, because all settings have one
// version, which changes with every change.
const notifyID = "settings-notify"

// testID is the place for the result of a test.
func testID(channel notify.Channel) string { return notifyID + "-" + string(channel) + "-test" }

type NotifyHandler struct {
	render render.Renderer
	live   *sse.Live
	app    NotifyApp
	now    func() time.Time
}

// NewNotify registers the fragment of the page. now is time.Now, except in tests.
func NewNotify(rd render.Renderer, live *sse.Live, a NotifyApp, now func() time.Time) *NotifyHandler {
	h := &NotifyHandler{render: rd, live: live, app: a, now: now}
	live.Add(notifyID, access.Read, h.form)
	return h
}

func (h *NotifyHandler) Page(w http.ResponseWriter, r *http.Request) {
	live := h.live.Page(r)
	vm := NotifyPageVM{Form: live.Fragment(notifyID)}
	vm.Frame = newFrame(live, Notifications)
	vm.Frame.Sub = copy.SettingsNotifySub
	h.render.OK(w, r, NotifyPage(vm))
}

func (h *NotifyHandler) form(ctx context.Context) (templ.Component, error) {
	s, err := h.app.Settings(ctx)
	if err != nil {
		return nil, err
	}
	return NotifyForm(newNotify(s, nil, nil)), nil
}

// Save stores what was changed in the form.
func (h *NotifyHandler) Save(w http.ResponseWriter, r *http.Request) {
	r.ParseForm() // what cannot be read is missing, and app says so
	before, err := h.settings(r.Context())
	if err != nil {
		h.live.Answer(w, r, notifyID, err)
		return
	}
	version, _ := strconv.ParseInt(r.Form.Get(fieldVersion), 10, 64)
	after, err := h.app.ChangeSettings(r.Context(), version, changes(before.Notify, r.Form))
	if err != nil {
		h.refused(w, r, before, r.Form, err)
		return
	}
	vm := newNotify(after, nil, nil)
	vm.Saved = copy.SettingsSaved(timeOf(h.now()))
	h.render.OK(w, r, NotifyForm(vm))
}

func (h *NotifyHandler) settings(ctx context.Context) (config.Settings, error) {
	return h.app.Settings(ctx)
}

// refused puts an error next to its field, with everything that was typed. One that is
// about no field goes next to the form.
func (h *NotifyHandler) refused(w http.ResponseWriter, r *http.Request, before config.Settings, typed url.Values, err error) {
	wrong := problemsOf(err)
	if len(wrong) == 0 {
		h.live.Answer(w, r, notifyID, err)
		return
	}
	h.render.FailPage(w, r, err, func(string) templ.Component { return NotifyForm(newNotify(before, typed, wrong)) })
}

// Test sends a message to a channel as it is saved. That can take 15 seconds, in which
// somebody may go on typing. So the answer changes only the line with the result.
func (h *NotifyHandler) Test(w http.ResponseWriter, r *http.Request) {
	channel := notify.Channel(r.FormValue(fieldChannel))
	result, err := h.app.TestNotification(r.Context(), channel)
	if err != nil {
		h.live.Answer(w, r, notifyID, err)
		return
	}
	h.render.OK(w, r, render.Partial(testID(channel), TestResult(newResult(result, h.now()))))
}
