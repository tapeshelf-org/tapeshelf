package recovery

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/tapeshelf-org/tapeshelf/internal/collection"
	"github.com/tapeshelf-org/tapeshelf/internal/library"
	"github.com/tapeshelf-org/tapeshelf/internal/scan"
	"github.com/tapeshelf-org/tapeshelf/internal/store/gen"
	"github.com/tapeshelf-org/tapeshelf/internal/tape"
	"github.com/tapeshelf-org/tapeshelf/internal/tape/drives"
)

// compared checks what the scan with the recovered catalog has found: how many folders no scan
// has seen, and the problems. It has read nothing, and nothing waits for a tape or counts as
// deleted.
func (r *rig) compared(unseen int, problems ...string) {
	r.Helper()
	r.wait(time.Second)
	s, err := r.scanner.Status(r.Context())
	r.must(err)
	var got []string
	for _, p := range s.Problems {
		got = append(got, strings.TrimPrefix(p.Path, r.nas+"/")+" "+string(p.Reason))
	}
	if s.State != scan.Idle || s.Read.Files != 0 || s.Unread.Files != 0 || strings.Join(got, ", ") != strings.Join(problems, ", ") {
		r.Errorf("the scan has read %d files, %d are left, and its problems are %v, want %v", s.Read.Files, s.Unread.Files, got, problems)
	}
	if n := len(r.rows("SELECT * FROM folders WHERE unseen = 1")); n != unseen {
		r.Errorf("%d folders are unseen, want %d", n, unseen)
	}
	if bad := r.rows("SELECT name FROM files WHERE nas <> 0"); len(bad) > 0 {
		r.Errorf("these files are not there any more: %v", bad)
	}
	waits, err := r.collections.NotQueued(r.Context(), collection.TapesFor([]drives.Drive{{Role: drives.RoleAll, DriveInfo: tape.DriveInfo{Generation: 5}}}))
	r.must(err)
	if len(waits) > 0 {
		r.Errorf("something waits for a tape: %+v", waits)
	}
}

// Whatever the NAS looks like at this moment, nothing of what is on tape is queued again or
// counts as deleted. As soon as it is complete, everything is as it was.
func TestComparesWithTheNAS(t *testing.T) {
	t.Parallel()
	for name, c := range map[string]struct {
		unseen   int
		lose     func(nas string) error
		problems []string
	}{
		"complete":       {0, func(string) error { return nil }, nil},
		"one is missing": {1, func(nas string) error { return os.Rename(nas+"/docs", nas+"/elsewhere") }, []string{"docs mostly_gone"}},
		"empty": {3, func(nas string) error {
			return errors.Join(os.Mkdir(nas+"/elsewhere", 0o755), os.Rename(nas+"/docs", nas+"/elsewhere/docs"),
				os.Rename(nas+"/games", nas+"/elsewhere/games"), os.Rename(nas+"/music", nas+"/elsewhere/music"))
		}, []string{"docs mostly_gone", "games mostly_gone", "music mostly_gone"}},
	} {
		t.Run(name, func(t *testing.T) {
			with(t, func(r *rig) {
				r.compares = true
				games, docs, music := r.three()
				want := r.onTapes()
				r.must(c.lose(r.nas))
				r.lose()
				r.read(games)
				if s := r.has(true, "T001 source"); !s.Possible || !s.InUse || !s.Compared {
					r.Errorf("after the first tape, the state is %+v", s)
				}
				r.read(music)
				if s := r.has(true, "T001 read, T002 wanted, T003 source"); s.InUse || s.Compared {
					r.Errorf("while a tape is asked for, the state is %+v", s)
				}
				r.read(docs)
				if s := r.has(true, "T001 read, T002 read, T003 source"); !s.InUse || !s.Compared {
					r.Errorf("after the last tape, the state is %+v", s)
				}
				r.compared(c.unseen, c.problems...)
				if got := r.onTapes(); got != want {
					r.Errorf("the catalog has\n%s\nwant\n%s", got, want)
				}
				scans := len(r.rows("SELECT * FROM scans"))
				r.restart()
				r.compared(c.unseen, c.problems...)
				if n := len(r.rows("SELECT * FROM scans")); n != scans {
					r.Errorf("after a restart there are %d scans instead of %d", n, scans)
				}
				r.must(r.setup.End(r.Context()))
				r.compared(c.unseen, c.problems...)
				if len(c.problems) == 1 {
					r.must(os.Rename(r.nas+"/elsewhere", r.nas+"/docs"))
				} else if c.unseen > 0 {
					for _, name := range []string{"docs", "games", "music"} {
						r.must(os.Rename(filepath.Join(r.nas, "elsewhere", name), filepath.Join(r.nas, name)))
					}
				}
				_, err := r.scanner.Start(r.Context(), scan.Options{})
				r.must(err)
				r.compared(0)
				if s := r.has(false, ""); s.Possible {
					r.Error("a tape could replace the catalog after the setup")
				}
			})
		})
	}
}

// The process ends during the comparison. The next one goes on with it.
func TestComparesAfterARestart(t *testing.T) {
	with(t, func(r *rig) {
		r.compares = true
		tp := r.one()
		r.lose()
		begin := r.recovery.Again
		r.recovery.Again = func() {}
		r.read(tp)
		r.recovery.Again = begin
		// The catalog is in place, and the process has ended before the scan has begun.
		r.compares = false
		r.restart()
		if s := r.has(true, "T001 source"); !s.InUse || s.Compared {
			r.Errorf("the state is %+v", s)
		}
		r.compares = true
		r.restart()
		if s := r.has(true, "T001 source"); !s.Compared {
			r.Errorf("after the next start, the state is %+v", s)
		}
		r.compared(0)
		// It ends in the middle of the scan, which then has no end.
		r.must(r.store.WriteTx(r.Context(), func(q *gen.Queries) error {
			_, err := q.AddScan(r.Context(), time.Now().Unix())
			return err
		}))
		r.restart()
		r.compared(0)
		if open := r.rows("SELECT id FROM scans WHERE finished_at IS NULL"); len(open) != 1 {
			r.Errorf("the scans without an end are %v", open)
		}
	})
}

// An empty drive is no reason to say that there is nothing to recover.
func TestPossible(t *testing.T) {
	with(t, func(r *rig) {
		r.lose()
		if s := r.has(false, ""); !s.Possible || s.InUse {
			r.Errorf("the state is %+v", s)
		}
	})
}

// Addresses that the user has set before the catalog was there stay, and what the old ones were
// tested with does not count.
func TestNotificationsStay(t *testing.T) {
	with(t, func(r *rig) {
		set := func(tested, url string) {
			r.must(r.store.WriteTx(r.Context(), func(q *gen.Queries) error {
				_, err := q.SetTestedChannel(r.Context(), tested)
				return errors.Join(err, q.SetSetting(r.Context(), gen.SetSettingParams{Key: "notify.ntfy_url", Value: fmt.Sprintf("%q", url)}))
			}))
		}
		set("email", "https://ntfy.example/old")
		tp := r.one()
		r.lose()
		r.read(tp)
		if got := r.rows("SELECT tested_channel FROM setup_state WHERE tested_channel <> ''"); len(got) > 0 {
			r.Errorf("tested: %v", got)
		}
		if got := r.rows("SELECT * FROM settings WHERE key GLOB 'notify.*'"); len(got) > 0 {
			r.Errorf("the settings are %v", got)
		}
		r.must(r.recovery.StartFresh(r.Context(), Word))
		r.wait(time.Second)
		set("ntfy", "https://ntfy.example/new")
		r.read(tp)
		if got := strings.Join(r.rows("SELECT value, tested_channel FROM settings, setup_state WHERE key = 'notify.ntfy_url'"), " "); !strings.Contains(got, "/new") || !strings.Contains(got, "=ntfy") {
			r.Errorf("the settings are %s", got)
		}
	})
}

// Who may enter is decided here, whatever the tape says about it, and also if nobody has decided it yet.
func TestTheSignInStays(t *testing.T) {
	t.Parallel()
	const (
		none  = ""
		old   = `access.proxy_only=false access.trusted_proxy="192.0.2.1" access.user_header="X-Old"`
		other = `access.trusted_proxy="192.0.2.2"`
	)
	for name, test := range map[string]struct {
		tape, here string
		env        []string // of the new instance
	}{
		"other values on the tape": {tape: old, here: other},
		"none on the tape":         {tape: none, here: other},
		"none here":                {tape: old, here: none},
		"none at all":              {tape: none, here: none},
		// Without the proxy of this instance, nobody could sign in, and tapeshelf would not start.
		"together with a variable": {tape: none, here: other, env: []string{"TAPESHELF_PROXY_ONLY=true"}},
	} {
		t.Run(name, func(t *testing.T) {
			with(t, func(r *rig) {
				set := func(all string) {
					r.must(r.store.WriteTx(r.Context(), func(q *gen.Queries) error {
						for one := range strings.FieldsSeq(all) {
							key, value, _ := strings.Cut(one, "=")
							if err := q.SetSetting(r.Context(), gen.SetSettingParams{Key: key, Value: value}); err != nil {
								return err
							}
						}
						return nil
					}))
				}
				is := func(when string) {
					r.Helper()
					rows, err := r.store.Read().ListSettings(r.Context())
					r.must(err)
					var all []string
					for _, s := range rows {
						if strings.HasPrefix(s.Key, "access.") {
							all = append(all, s.Key+"="+s.Value)
						}
					}
					if got := strings.Join(all, " "); got != test.here {
						r.Errorf("%s, the sign-in is %s, want %s", when, got, test.here)
					}
				}
				set(test.tape)
				tp := r.one()
				r.lose()
				set(test.here)
				r.env = test.env
				r.restart()
				r.read(tp)
				if s := r.has(true, "T001 source"); !s.InUse {
					r.Errorf("the recovered catalog is not in use: %+v", s)
				}
				is("after the recovery")
				r.must(r.recovery.StartFresh(r.Context(), Word))
				r.wait(time.Second)
				is("after FRESH")
			})
		})
	}
}

// A recovered catalog knows that its tapes were read back, also when they are lost later. So it has no first day.
func TestReadBackBeforeTheRecovery(t *testing.T) {
	with(t, func(r *rig) {
		ever := func(when string, want bool) {
			r.Helper()
			if got, err := r.library.HadTapes(r.Context()); err != nil || got != want {
				r.Errorf("%s: %t, %v", when, got, err)
			}
		}
		tp := r.one()
		r.lose()
		ever("before", false)
		r.read(tp)
		ever("while the tape is there", false)
		r.must(r.library.Change(r.Context(), func(tx *library.Tx) error { return tx.Lose("T001") }))
		ever("after it was lost", true)
	})
}
