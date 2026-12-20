package app

import (
	"context"
	"encoding/json"
	"errors"
	"maps"
	"slices"
	"strings"

	"github.com/mikolajmikolajczyk/tapeshelf/internal/access"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/config"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/events"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/fault"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/settings"
)

// Settings returns the settings in effect, each with its source. They contain no
// secret.
func (a *App) Settings(ctx context.Context) (config.Settings, error) { return a.settings.Get(ctx) }

// ChangeSettings stores new values in JSON by the name of the setting, such as
// "numbering.digits", either all or none. null returns a setting to its default.
// version is the one of the settings on which the changes are based.
//
// A change of the sign-in is refused if it would lock out whoever makes it: the
// same request must still be let in afterwards. So a trusted proxy can be set
// through this proxy, which proves that it works, but not from elsewhere, unless
// access.proxy_only is false.
func (a *App) ChangeSettings(ctx context.Context, version int64, values map[string]json.RawMessage) (config.Settings, error) {
	changes := settings.Changes{}
	// The first one in alphabetical order. That is proxy_only if it is there, and
	// false would solve the problem.
	signIn := ""
	for _, name := range slices.Sorted(maps.Keys(values)) {
		changes[name] = values[name]
		if signIn == "" && strings.HasPrefix(name, "access.") {
			signIn = name
		}
	}
	after, err := a.settings.Update(ctx, version, changes, func(after config.Settings) error {
		if signIn == "" {
			return nil
		}
		return locksOut(signIn, access.RecheckWith(ctx, after.Access))
	})
	if err == nil && a.ejector != nil {
		a.ejector.Wake()
	}
	if err == nil && after.Version != version {
		a.publish(events.SettingsUpdated{})
	}
	if _, changed := values["catalog.keep_xattrs"]; err != nil || !changed || after.Catalog.KeepXattrs.Value || a.catalog.catalog == nil {
		return after, err
	}
	// They can be secret, so they go at once, also if the user does not wait for it. After
	// an error, the same request tries it again.
	return after, a.catalog.catalog.ForgetAttributes(context.WithoutCancel(ctx))
}

// locksOut explains why a change of field is refused. refusal is what the same
// request would get after it, or nil.
func locksOut(field string, refusal error) error {
	f, ok := errors.AsType[*fault.Error](refusal)
	if !ok {
		return refusal
	}
	locked := fault.Invalid(field, "cannot be changed like this, because it would lock you out. The answer to this request would then be: "+
		f.Message+" Make the change through a connection that tapeshelf accepts afterwards, such as the reverse proxy itself, or directly with access.proxy_only set to false.")
	locked.Cause = refusal
	return locked
}

// explainSettings returns one fault for all settings in err that cannot be changed,
// or nil if there are none.
func explainSettings(err error) *fault.Error {
	var result *fault.Error
	var messages []string
	var problems []map[string]any
	for _, err := range joined(err) {
		var f *fault.Error
		if locked, ok := errors.AsType[*config.LockedError](err); ok {
			f = fault.New(fault.LockedByEnv, "%s", locked.Error())
			f.Details = map[string]any{"field": locked.Field, "env_var": locked.EnvVar}
		} else if invalid, ok := errors.AsType[*config.InvalidError](err); ok {
			f = fault.Invalid(invalid.Field, invalid.Reason)
		} else {
			continue
		}
		messages = append(messages, f.Message)
		problem := maps.Clone(f.Details)
		problem["message"] = f.Message
		problems = append(problems, problem)
		// No other value helps against a lock, so it decides the code.
		if result == nil || result.Code != fault.LockedByEnv && f.Code == fault.LockedByEnv {
			result = f
		}
	}
	if len(problems) > 1 {
		result.Message = strings.Join(messages, " ")
		result.Details["problems"] = problems
	}
	return result
}

// joined returns the errors that errors.Join has put together in err.
func joined(err error) []error {
	if list, ok := errors.AsType[interface {
		error
		Unwrap() []error
	}](err); ok {
		return list.Unwrap()
	}
	return []error{err}
}
