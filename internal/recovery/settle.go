package recovery

import (
	"context"
	"errors"
	"fmt"
	"os"
	"strings"

	"github.com/tapeshelf-org/tapeshelf/internal/events"
	"github.com/tapeshelf-org/tapeshelf/internal/fault"
	"github.com/tapeshelf-org/tapeshelf/internal/library"
	"github.com/tapeshelf-org/tapeshelf/internal/settings"
	"github.com/tapeshelf-org/tapeshelf/internal/store"
	"github.com/tapeshelf-org/tapeshelf/internal/store/gen"
)

// Settle puts the prepared catalog in the place of the one in use if it is complete and no tape
// is asked for. Call it before anything else uses the store, at every start: either Again has
// asked for it, or the process ended before it could.
//
// An error means that the catalog is the one from before. The instance can run with it, so the
// error is for Config.Failed. Only Log, Store, DataDir and Env are needed.
func Settle(ctx context.Context, c Config) error {
	r := New(c, nil)
	p, madeOf, err := r.phase(ctx)
	if err != nil {
		return err
	}
	job, err := r.working(ctx)
	if err != nil {
		return err
	}
	if job == 0 && (p == inUse || p == fresh) {
		return r.removeAll()
	}
	// A job that goes on needs what it has read, also to add a tape to the catalog in use.
	if err := tidy(c.DataDir); err != nil || job != 0 {
		return err
	}
	prepared, err := r.prepared()
	if err != nil {
		return err
	}
	ready, err := r.ready(prepared, madeOf)
	if err != nil {
		return err
	}
	dir := r.path(prepareFolder)
	if ready {
		if err := r.complete(ctx, dir, prepared); err != nil {
			return fmt.Errorf("complete the recovered catalog: %w", err)
		}
		if err := c.Store.Replace(ctx, r.path(prepareFolder, store.FileName)); err != nil {
			return err
		}
		c.Log.InfoContext(ctx, "the catalog in use was recovered from tapes", "tapes", len(prepared.Tapes), "empty", prepared.Fresh)
		madeOf = prepared.MadeOf
	}
	if prepared != nil && prepared.Fresh && prepared.MadeOf == madeOf {
		return r.removeAll()
	}
	if prepared != nil && prepared.MadeOf == madeOf {
		return os.RemoveAll(dir) // it is in use, and the rest says what the page shows
	}
	return nil
}

// complete adds to the prepared catalog what only the one in use knows, and what the user has
// decided about the tapes. It can be interrupted and done again.
func (r *Recovery) complete(ctx context.Context, dir string, p *prepared) (err error) {
	st, err := store.Open(ctx, dir)
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, st.Close()) }()
	if err := r.ownSignIn(ctx, st); err != nil {
		return err
	}
	if err := r.carryOver(ctx, st); err != nil {
		return err
	}
	if err := st.WriteTx(ctx, func(q *gen.Queries) error { return q.SetAllFoldersUnseen(ctx) }); err != nil {
		return err
	}
	current, err := settings.Open(ctx, r.Env, st)
	if err != nil {
		return err
	}
	all, err := r.tapes(p)
	if err != nil {
		return err
	}
	tapes := library.New(st, events.New(), current)
	for _, t := range all {
		if t.Has != Skipped && t.Has != Damaged {
			continue
		}
		since := t.FormattedAt
		if t.WrittenAt != nil {
			since = *t.WrittenAt
		}
		if p.Source != nil && p.Source.At.After(since) {
			since = p.Source.At
		}
		// Nothing is written behind files that the catalog does not know. A tape of which that cannot be
		// recorded holds up none of the others, and the catalog says all the same that it lacks something.
		err := tapes.Change(ctx, func(tx *library.Tx) error { return tx.FillUnlisted(t.ID) })
		if _, refused := errors.AsType[*fault.Error](err); refused {
			r.Log.ErrorContext(ctx, "cannot record that nothing more is written to a tape with unknown files", "tape", t.ID, "err", err)
		} else if err != nil {
			return err
		}
		err = st.WriteTx(ctx, func(q *gen.Queries) error {
			return q.SetRecoveryTape(ctx, gen.SetRecoveryTapeParams{VolumeUuid: t.UUID, State: string(t.Has), Since: since.Unix()})
		})
		if err != nil {
			return err
		}
	}
	return nil
}

// ownSignIn gives a catalog from a tape the settings of the sign-in that this instance has, and no
// others, also if it has none. Who may enter belongs to the instance: the proxy of the lost one may be
// gone, and an instance that has a sign-in must not lose it because the lost one had none.
//
// Call it before settings.Open: a value from the environment can be valid only together with these.
func (r *Recovery) ownSignIn(ctx context.Context, st *store.Store) error {
	here, err := r.Store.Read().ListSettings(ctx)
	if err != nil {
		return err
	}
	return st.WriteTx(ctx, func(q *gen.Queries) error {
		there, err := q.ListSettings(ctx)
		if err != nil {
			return err
		}
		for _, s := range there {
			if strings.HasPrefix(s.Key, "access.") {
				if err := q.DeleteSetting(ctx, s.Key); err != nil {
					return err
				}
			}
		}
		for _, s := range here {
			if strings.HasPrefix(s.Key, "access.") {
				if err := q.SetSetting(ctx, gen.SetSettingParams(s)); err != nil {
					return err
				}
			}
		}
		return nil
	})
}

// carryOver keeps what belongs to this instance and not to the catalog: the tokens, also those that
// were revoked and those that somebody has accepted from a computer that had them already, and the
// addresses for notifications, which are on no tape, so that a script that recovers the catalog
// can go on and nobody sets them twice; and which drive gets the jobs, because the one of the
// lost instance may be gone. The sign-in is a matter of ownSignIn.
func (r *Recovery) carryOver(ctx context.Context, st *store.Store) error {
	tokens, err := r.Store.Read().ListTokens(ctx)
	if err != nil {
		return err
	}
	revoked, err := r.Store.Read().ListRevokedTokens(ctx)
	if err != nil {
		return err
	}
	here, err := r.Store.Read().ListDrives(ctx)
	if err != nil {
		return err
	}
	chosen, err := r.Store.Read().ListSettings(ctx)
	if err != nil {
		return err
	}
	state, err := r.Store.Read().GetSetupState(ctx)
	if err != nil {
		return err
	}
	return st.WriteTx(ctx, func(q *gen.Queries) error {
		for _, s := range chosen {
			if !strings.HasPrefix(s.Key, "notify.") {
				continue
			}
			if err := q.SetSetting(ctx, gen.SetSettingParams(s)); err != nil {
				return err
			}
		}
		if _, err := q.SetTestedChannel(ctx, state.TestedChannel); err != nil {
			return err
		}
		for _, t := range tokens {
			if _, err := q.DeleteToken(ctx, t.ID); err != nil {
				return err
			}
			if err := q.AddToken(ctx, gen.AddTokenParams{ID: t.ID, Name: t.Name, Scope: t.Scope, Hash: t.Hash, CreatedAt: t.CreatedAt}); err != nil {
				return err
			}
		}
		for _, t := range revoked {
			if err := q.AddRevokedToken(ctx, gen.AddRevokedTokenParams(t)); err != nil {
				return err
			}
		}
		return carryDrives(ctx, q, here)
	})
}

func carryDrives(ctx context.Context, q *gen.Queries, here []gen.Drive) error {
	there, err := q.ListDrives(ctx)
	if err != nil {
		return err
	}
	known := map[string]gen.Drive{}
	for _, d := range there {
		known[d.Serial] = d
	}
	chosen := false
	for _, d := range here {
		old, ok := known[d.Serial]
		if !ok {
			old, err = q.AddDrive(ctx, gen.AddDriveParams{
				Serial: d.Serial, Vendor: d.Vendor, Model: d.Model, Firmware: d.Firmware, Device: d.Device,
				Generation: d.Generation, Simulated: d.Simulated, AddedAt: d.AddedAt,
			})
			if err != nil {
				return err
			}
		}
		delete(known, d.Serial)
		chosen = chosen || d.Role != nil
		if !same(old.Role, d.Role) {
			if err := q.SetDriveRole(ctx, gen.SetDriveRoleParams{Role: d.Role, Serial: d.Serial}); err != nil {
				return err
			}
		}
	}
	for _, d := range known {
		if chosen && d.Role != nil {
			if err := q.SetDriveRole(ctx, gen.SetDriveRoleParams{Serial: d.Serial}); err != nil {
				return err
			}
		}
	}
	return nil
}

func same(a, b *string) bool { return a == b || a != nil && b != nil && *a == *b }
