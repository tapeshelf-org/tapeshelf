// Package settings gives the rest of the application the settings that are in
// effect, and stores the ones changed in the user interface.
package settings

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strconv"

	"github.com/mikolajmikolajczyk/tapeshelf/internal/config"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/fault"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/store"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/store/gen"
)

// versionKey is the row with the version of all settings together. No setting can
// have this name, because the names of settings contain a dot. The version is in
// the same table so that one query reads both.
const versionKey = "version"

// Service merges the environment, the values changed in the user interface and
// the defaults, in this order of precedence. It is safe for concurrent use.
type Service struct {
	cfg   *config.Config
	store *store.Store
}

// Open returns the service. It fails when the catalog holds a value that this
// version does not accept, so that nothing runs with a setting nobody chose.
func Open(ctx context.Context, cfg *config.Config, st *store.Store) (*Service, error) {
	s := &Service{cfg, st}
	if _, err := s.Get(ctx); err != nil {
		return nil, err
	}
	return s, nil
}

// Get returns the settings in effect now. Call it when a value is needed and do
// not keep the result, because the user can change settings at any time.
func (s *Service) Get(ctx context.Context) (config.Settings, error) {
	return s.read(ctx, s.store.Read())
}

// In is Get in a transaction of somebody else. With Get, the transaction would need a second
// connection to the database, and as soon as transactions have all of them, each waits for
// the others for ever.
func (s *Service) In(ctx context.Context, q *gen.Queries) (config.Settings, error) {
	return s.read(ctx, q)
}

func (s *Service) read(ctx context.Context, q *gen.Queries) (config.Settings, error) {
	rows, err := q.ListSettings(ctx)
	if err != nil {
		return config.Settings{}, fmt.Errorf("read settings: %w", err)
	}
	version := int64(1)
	stored := make(map[string]string, len(rows))
	for _, row := range rows {
		if row.Key != versionKey {
			stored[row.Key] = row.Value
		} else if version, err = strconv.ParseInt(row.Value, 10, 64); err != nil {
			return config.Settings{}, fmt.Errorf("read the version of the settings: %w", err)
		}
	}
	settings, err := s.cfg.WithUI(stored)
	if err != nil {
		return config.Settings{}, err
	}
	settings.Version = version
	return settings, nil
}

// Changes maps the name of a setting, such as "numbering.digits", to its new
// value: a Go value of the right type or a json.RawMessage. nil, or null in
// JSON, returns the setting to its default.
type Changes map[string]any

// Update stores the changes, either all or none, and returns the settings that are
// in effect then. Without any change, the settings and their version stay.
//
// version is the one on which the changes are based; see fault.CheckVersion. allow
// may be nil. Otherwise it gets the settings as they would be, and its error
// prevents the change. It runs in a transaction, so it must not write.
//
// The error joins a *config.LockedError for every setting that an environment
// variable sets and a *config.InvalidError for every value that is not acceptable,
// or has one for values that do not go together.
func (s *Service) Update(ctx context.Context, version int64, changes Changes, allow func(config.Settings) error) (config.Settings, error) {
	names := slices.Sorted(maps.Keys(changes))
	store := map[string]string{} // without the ones to reset
	var problems []error
	for _, name := range names {
		value, err := json.Marshal(changes[name])
		if err != nil {
			problems = append(problems, &config.InvalidError{Field: name, Reason: "must be valid JSON."})
			continue
		}
		if string(value) == "null" {
			err = s.cfg.CheckReset(name)
		} else {
			store[name], err = s.cfg.CheckUI(name, value)
		}
		if err != nil {
			problems = append(problems, err)
		}
	}
	if len(problems) > 0 {
		return config.Settings{}, errors.Join(problems...)
	}

	var after config.Settings
	err := s.store.WriteTx(ctx, func(q *gen.Queries) error {
		before, err := s.read(ctx, q)
		if err != nil {
			return err
		}
		if err := fault.CheckVersion(before.Version, version); err != nil {
			return err
		}
		if len(changes) == 0 {
			after = before
			return nil
		}
		for _, name := range names {
			var err error
			if value, ok := store[name]; ok {
				err = q.SetSetting(ctx, gen.SetSettingParams{Key: name, Value: value})
			} else {
				err = q.DeleteSetting(ctx, name)
			}
			if err != nil {
				return err
			}
		}
		next := strconv.FormatInt(before.Version+1, 10)
		if err := q.SetSetting(ctx, gen.SetSettingParams{Key: versionKey, Value: next}); err != nil {
			return err
		}
		// Values that are valid alone can still not go together. Such settings would
		// stop the next start.
		if after, err = s.read(ctx, q); err != nil || allow == nil {
			return err
		}
		return allow(after)
	})
	if err != nil {
		return config.Settings{}, fmt.Errorf("store settings: %w", err)
	}
	return after, nil
}
