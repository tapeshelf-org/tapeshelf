package settings

import (
	"context"
	"net/http"
	"time"

	"github.com/a-h/templ"

	"github.com/mikolajmikolajczyk/tapeshelf/internal/access"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/config"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/events"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/notify"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/notify/notices"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/web/copy"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/web/render"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/web/routes"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/web/sse"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/web/ui"
)

// NotifyApp is what the page Notifications needs.
type NotifyApp interface {
	Settings(ctx context.Context) (config.Settings, error)

	// LastMessages has an entry for each channel that ever got a message, also a test.
	LastMessages(ctx context.Context) ([]notices.Last, error)

	TestNotification(ctx context.Context, channel notify.Channel) (notify.Result, error)
}

// notifyID is the only fragment. All fields of the page are in one form, because all
// settings have one version, which changes with every change.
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
	live.Add(notifyID, access.Read, h.form, events.SettingsUpdated{})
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
	return h.answer(ctx, s, entry{})
}

func (h *NotifyHandler) formID() string { return notifyID }

func (h *NotifyHandler) answer(ctx context.Context, s config.Settings, e entry) (templ.Component, error) {
	last, err := h.app.LastMessages(ctx)
	if err != nil {
		return nil, err
	}
	return NotifyForm(newNotify(Shown(ctx, s), last, e, h.now())), nil
}

// Shown returns the settings as the caller of ctx may see them: whole for whoever may
// save them, and otherwise as the API shows them to a token below admin
// (config.Settings.ForReaders). A fragment is loaded without a caller, so app cannot
// tell; the rendering of each scope is apart.
func Shown(ctx context.Context, s config.Settings) config.Settings {
	if ui.May(ctx, http.MethodPatch, routes.SettingsChange()) {
		return s
	}
	return s.ForReaders()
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
