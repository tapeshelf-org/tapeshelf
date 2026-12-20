package settings

import (
	"context"
	"net/url"
	"slices"
	"strconv"
	"strings"

	"github.com/a-h/templ"

	"github.com/mikolajmikolajczyk/tapeshelf/internal/config"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/web/copy"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/web/routes"
)

// writingID is the form with writing.* on the page Drives. The page about the buffer has
// buttons for some of the same settings, with the reason and a value for this household.
const writingID = "settings-writing"

// The fields, besides those that the page about the buffer sends as well. fieldStage is only on
// the page: the numbers -1 and 0 of writing.stage_below_mb_s are choices there.
const (
	fieldMemory = "writing.buffer_mb"
	fieldSync   = "writing.sync_every_gb"
	fieldStage  = "stage"
)

// The values of fieldStage.
const (
	stageSlowest = "slowest"
	stageOwn     = "own"
	stageNever   = "never"
)

// WritingVM is the form.
type WritingVM struct {
	SaveURL, Version, Saved string
	Open                    bool // something is not locked, so there is something to save

	Memory, Sync, Size FieldVM
	Stage              SelectVM
	Below              FieldVM // counts only with stageOwn
	Always             FieldVM // a folder on each line
}

func newWriting(s config.Settings, e entry) WritingVM {
	w := s.Writing
	vm := WritingVM{
		SaveURL: routes.SettingsChange(), Version: versionOf(s, writingPlaces), Saved: e.saved,
		Memory: newNumber(writingID, fieldMemory, copy.WritingMemory, w.BufferMB, e),
		Sync:   newNumber(writingID, fieldSync, copy.WritingSync, w.SyncEveryGB, e),
		Size:   newNumber(writingID, fieldStagingGB, copy.WritingSize, w.StagingGB, e),
		Below:  newNumber(writingID, fieldStageBelow, copy.WritingBelow, w.StageBelowMBps, e),
		Always: newField(writingID, stageAlways, copy.WritingAlways, "", config.Setting[string]{
			Value: strings.Join(w.StageAlways.Value, "\n"), Source: w.StageAlways.Source, EnvVar: w.StageAlways.EnvVar,
		}, e),
	}
	vm.Below.Sample = copy.WritingBelowSample
	chosen := stageOwn
	switch w.StageBelowMBps.Value {
	case config.StageBelowSlowest:
		chosen = stageSlowest
	case 0:
		chosen = stageNever
	}
	if chosen != stageOwn && !e.typed.Has(fieldStageBelow) {
		vm.Below.Value = ""
	}
	if again := e.typed.Get(fieldStage); again != "" && !vm.Below.Locked {
		chosen = again
	}
	vm.Stage = SelectVM{ID: writingID + "-stage", Name: fieldStage, Label: copy.WritingStage, Locked: vm.Below.Locked}
	for _, o := range []OptionVM{
		{Value: stageSlowest, Label: copy.WritingStageSlowest}, {Value: stageOwn, Label: copy.WritingStageOwn}, {Value: stageNever, Label: copy.WritingStageNever},
	} {
		o.Selected = o.Value == chosen
		vm.Stage.Options = append(vm.Stage.Options, o)
	}
	vm.Open = slices.ContainsFunc([]FieldVM{vm.Memory, vm.Sync, vm.Size, vm.Below, vm.Always}, func(f FieldVM) bool { return !f.Locked })
	return vm
}

// writingForm is the second form on the page Drives.
type writingForm struct{}

// Writing is the form for the settings of writing, for NewSave.
func (h *DrivesHandler) Writing() Form { return writingForm{} }

func (writingForm) formID() string { return writingID }

func (writingForm) answer(_ context.Context, s config.Settings, e entry) (templ.Component, error) {
	return WritingForm(newWriting(s, e)), nil
}

func (writingForm) changes(before config.Settings, sent url.Values) changes {
	set, w := changes{}, before.Writing
	set.number(sent, fieldMemory, w.BufferMB)
	set.number(sent, fieldSync, w.SyncEveryGB)
	set.number(sent, fieldStagingGB, w.StagingGB)
	below := url.Values{}
	switch sent.Get(fieldStage) {
	case stageSlowest:
		below.Set(fieldStageBelow, strconv.Itoa(config.StageBelowSlowest))
	case stageNever:
		below.Set(fieldStageBelow, "0")
	case stageOwn:
		below = sent
	}
	set.number(below, fieldStageBelow, w.StageBelowMBps)
	if sent.Has(stageAlways) {
		folders := []string{} // not nil, so that an empty list is one in JSON
		for line := range strings.Lines(sent.Get(stageAlways)) {
			if line = strings.TrimSpace(line); line != "" {
				folders = append(folders, line)
			}
		}
		slices.Sort(folders)
		if folders = slices.Compact(folders); !slices.Equal(folders, w.StageAlways.Value) {
			set.put(stageAlways, folders)
		}
	}
	return set
}

func (writingForm) places() map[string]place { return writingPlaces }

var writingPlaces = map[string]place{
	fieldMemory: {fieldMemory, copy.WritingMemory}, fieldSync: {fieldSync, copy.WritingSyncName}, fieldStagingGB: {fieldStagingGB, copy.WritingSizeName},
	fieldStageBelow: {fieldStageBelow, copy.WritingBelowName}, stageAlways: {stageAlways, copy.WritingAlways},
}
