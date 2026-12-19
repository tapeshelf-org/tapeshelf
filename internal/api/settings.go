package api

import (
	"encoding/json"
	"errors"
	"maps"
	"net/http"
	"slices"

	"github.com/mikolajmikolajczyk/tapeshelf/internal/config"
)

// The JSON of the settings comes from config.Settings, which has the names and is
// made for it. It never contains a secret.

func (a *API) getSettings(r *http.Request) (*response, error) {
	settings, err := a.app.Settings(r.Context())
	if err != nil {
		return nil, err
	}
	return ok(settings)
}

func (a *API) changeSettings(r *http.Request) (*response, error) {
	var body map[string]json.RawMessage
	if err := readBody(r, &body); err != nil {
		return nil, err
	}
	version, values, err := toSettingValues(body)
	if err != nil {
		return nil, err
	}
	settings, err := a.app.ChangeSettings(r.Context(), version, values)
	if err != nil {
		return nil, err
	}
	return ok(settings)
}

// toSettingValues turns {"version": 3, "numbering": {"digits": 4}} into 3 and
// {"numbering.digits": 4}. It knows no names: config says which ones exist.
func toSettingValues(body map[string]json.RawMessage) (version int64, values map[string]json.RawMessage, err error) {
	values = map[string]json.RawMessage{}
	var problems []error
	for _, group := range slices.Sorted(maps.Keys(body)) {
		if group == "version" {
			if json.Unmarshal(body[group], &version) != nil {
				problems = append(problems, &config.InvalidError{Field: group, Reason: "must be a whole number."})
			}
			continue
		}
		var fields map[string]json.RawMessage
		if json.Unmarshal(body[group], &fields) != nil || len(fields) == 0 {
			problems = append(problems, &config.InvalidError{Field: group, Reason: "must be an object with the settings to change."})
		}
		for name, value := range fields {
			values[group+"."+name] = value
		}
	}
	return version, values, errors.Join(problems...)
}
