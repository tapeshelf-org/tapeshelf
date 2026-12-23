package jobs

import (
	"context"

	"github.com/a-h/templ"

	"github.com/tapeshelf-org/tapeshelf/internal/app"
	"github.com/tapeshelf-org/tapeshelf/internal/web/copy"
	"github.com/tapeshelf-org/tapeshelf/internal/web/format"
)

// NotifyVM has a line for every channel that gets messages.
type NotifyVM struct{ Lines []NotifyLineVM }

type NotifyLineVM struct{ Channel, What string }

func (h *Handler) blank(ctx context.Context) (templ.Component, error) {
	o, err := h.app.Overview(ctx)
	if err != nil {
		return nil, err
	}
	return Blank(BlankOf(o, "jobs-blank", blankID)), nil
}

func (h *Handler) notify(ctx context.Context) (templ.Component, error) {
	all, err := h.app.Messages(ctx)
	if err != nil {
		return nil, err
	}
	return Notify(newNotify(all)), nil
}

func countOfBlank(b app.BlankTapes) string {
	if b.NotCounted {
		return copy.BlankTapesNone
	}
	return format.Count(b.Blank)
}

func newNotify(all []app.Messages) NotifyVM {
	var vm NotifyVM
	for _, m := range all {
		var what []string
		for _, e := range m.Events {
			what = append(what, copy.JobsNotifyEvent(string(e)))
		}
		vm.Lines = append(vm.Lines, NotifyLineVM{Channel: copy.JobsNotifyChannel(string(m.Channel)), What: copy.JobsNotifyWhat(what)})
	}
	return vm
}
