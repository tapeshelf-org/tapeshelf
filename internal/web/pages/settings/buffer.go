package settings

import (
	"context"
	"net/http"
	"net/url"
	"slices"
	"time"

	"github.com/a-h/templ"

	"github.com/tapeshelf-org/tapeshelf/internal/access"
	"github.com/tapeshelf-org/tapeshelf/internal/app"
	"github.com/tapeshelf-org/tapeshelf/internal/buffer"
	"github.com/tapeshelf-org/tapeshelf/internal/config"
	"github.com/tapeshelf-org/tapeshelf/internal/events"
	"github.com/tapeshelf-org/tapeshelf/internal/web/copy"
	"github.com/tapeshelf-org/tapeshelf/internal/web/layout"
	"github.com/tapeshelf-org/tapeshelf/internal/web/render"
	"github.com/tapeshelf-org/tapeshelf/internal/web/sse"
)

// BufferApp is what the page about the buffer needs.
type BufferApp interface {
	Buffer(ctx context.Context) (app.Buffer, error)
	CheckBuffer(ctx context.Context) (app.Buffer, error)
	AnswerBuffer(ctx context.Context, source string, answer buffer.Answer) (app.Buffer, error)
	Settings(ctx context.Context) (config.Settings, error)
	Storage(ctx context.Context) (app.Storage, error)
}

// The fragments. They are the ids of their elements.
const (
	bufferStepsID  = "settings-buffer-steps"
	bufferFolderID = "settings-buffer-folder"
	bufferOthersID = "settings-buffer-others"
	bufferMountsID = "settings-buffer-mounts"
)

// The fields of the buttons that change a setting. The first two have the name of theirs; the
// last one is a folder to add to writing.stage_always.
const (
	fieldStagingGB   = "writing.staging_gb"
	fieldStageBelow  = "writing.stage_below_mb_s"
	fieldStageSource = "source"
	stageAlways      = "writing.stage_always"
)

// BufferHandler has the page that says why the tape stops, and how to set up a buffer.
type BufferHandler struct {
	render render.Renderer
	live   *sse.Live
	app    BufferApp
	now    func() time.Time
}

// NewBuffer registers the fragments of the page. now is time.Now, except in tests.
func NewBuffer(rd render.Renderer, live *sse.Live, a BufferApp, now func() time.Time) *BufferHandler {
	h := &BufferHandler{render: rd, live: live, app: a, now: now}
	// The speeds of the mounts and the generation of the drive belong to the advice.
	on := []events.Event{events.BufferUpdated{}, events.SetupUpdated{}, events.DriveUpdated{}, events.SettingsUpdated{}}
	live.Add(bufferStepsID, access.Read, h.steps, on...)
	live.Add(bufferFolderID, access.Read, h.folder, on...)
	live.Add(bufferOthersID, access.Read, h.others, on...)
	live.Add(bufferMountsID, access.Read, h.mounts, events.SetupUpdated{}, events.DriveUpdated{})
	return h
}

func (h *BufferHandler) Page(w http.ResponseWriter, r *http.Request) {
	live := h.live.Page(r)
	vm := BufferPageVM{Steps: live.Fragment(bufferStepsID), Folder: live.Fragment(bufferFolderID), Others: live.Fragment(bufferOthersID), Mounts: live.Fragment(bufferMountsID)}
	vm.Shell = live.Shell(copy.BufferTitle, layout.Settings)
	h.render.OK(w, r, BufferPage(vm))
}

// Check looks at the folder again. It returns at once, and the events bring the speed.
func (h *BufferHandler) Check(w http.ResponseWriter, r *http.Request) {
	_, err := h.app.CheckBuffer(r.Context())
	h.live.Answer(w, r, bufferFolderID, err)
}

// Answer stores "not now", "never", or that the question may come again. Overview and Jobs have
// the buttons too.
func (h *BufferHandler) Answer(w http.ResponseWriter, r *http.Request) {
	_, err := h.app.AnswerBuffer(r.Context(), r.FormValue("source"), buffer.Answer(r.FormValue("answer")))
	h.live.Answer(w, r, bufferStepsID, err)
}

func (h *BufferHandler) steps(ctx context.Context) (templ.Component, error) {
	s, err := h.app.Settings(ctx)
	if err != nil {
		return nil, err
	}
	return h.answer(ctx, s, entry{})
}

func (h *BufferHandler) folder(ctx context.Context) (templ.Component, error) {
	b, err := h.app.Buffer(ctx)
	if err != nil {
		return nil, err
	}
	return BufferFolder(newBufferFolder(b)), nil
}

func (h *BufferHandler) others(ctx context.Context) (templ.Component, error) {
	b, err := h.app.Buffer(ctx)
	if err != nil {
		return nil, err
	}
	return BufferOthers(newBufferOthers(b.Sources, h.now())), nil
}

func (h *BufferHandler) mounts(ctx context.Context) (templ.Component, error) {
	s, err := h.app.Storage(ctx)
	if err != nil {
		return nil, err
	}
	return Mounts(NewMounts(s, bufferMountsID)), nil
}

// The buttons in the steps are a Form, because PATCH /settings is the only way to change a
// setting.

func (h *BufferHandler) formID() string { return bufferStepsID }

func (h *BufferHandler) answer(ctx context.Context, s config.Settings, e entry) (templ.Component, error) {
	b, err := h.app.Buffer(ctx)
	if err != nil {
		return nil, err
	}
	return BufferSteps(newBufferSteps(b, s, h.now(), e)), nil
}

func (h *BufferHandler) changes(before config.Settings, sent url.Values) changes {
	set := changes{}
	set.number(sent, fieldStagingGB, before.Writing.StagingGB)
	set.number(sent, fieldStageBelow, before.Writing.StageBelowMBps)
	if source := sent.Get(fieldStageSource); source != "" && !slices.Contains(before.Writing.StageAlways.Value, source) {
		set.put(stageAlways, append(slices.Clone(before.Writing.StageAlways.Value), source))
	}
	return set
}

// places is empty: a button has no field, so an error goes next to the steps.
func (h *BufferHandler) places() map[string]place { return nil }
