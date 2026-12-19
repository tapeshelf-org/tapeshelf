package settings

import (
	"strconv"
	"strings"

	"github.com/mikolajmikolajczyk/tapeshelf/internal/config"
)

// The fields of the forms have the names of their settings, such as "numbering.prefix", so
// an error finds its field by itself.

// fieldID is the id of a field: "settings-catalog-backup-dir" for "catalog.backup_dir".
func fieldID(form, name string) string {
	_, own, _ := strings.Cut(name, ".")
	return form + "-" + strings.ReplaceAll(own, "_", "-")
}

// newField is the line of text for a setting. What was typed into it stays after a mistake.
func newField(form, name, label, sample string, setting config.Setting[string], e entry) FieldVM {
	f := FieldVM{
		ID: fieldID(form, name), Name: name, Label: label, Sample: sample, Value: setting.Value,
		Locked: setting.Source == config.FromEnv, Lock: LockVM{setting.EnvVar}, Error: e.wrong[name],
	}
	if again, ok := e.typed[name]; ok && !f.Locked {
		f.Value = again[0]
	}
	return f
}

func newNumber(form, name, label string, setting config.Setting[int], e entry) FieldVM {
	text := config.Setting[string]{Value: strconv.Itoa(setting.Value), Source: setting.Source, EnvVar: setting.EnvVar}
	return newField(form, name, label, "", text, e)
}

// newTick is a checkbox. Its name on the page is next to it, so Label is only for a table.
func newTick(name, label string, setting config.Setting[bool], e entry) TickVM {
	t := TickVM{
		Name: name, Label: label, On: setting.Value,
		Locked: setting.Source == config.FromEnv, Lock: LockVM{setting.EnvVar}, Error: e.wrong[name],
	}
	if again, ok := ticked(e.typed, name); ok && !t.Locked {
		t.On = again
	}
	return t
}
