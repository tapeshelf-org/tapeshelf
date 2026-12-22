package storetest

import (
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/mikolajmikolajczyk/tapeshelf/internal/store"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/store/gen"
)

func TestNewReturnsSeparateMigratedDatabases(t *testing.T) {
	first, second := New(t), New(t)
	err := first.WriteTx(t.Context(), func(q *gen.Queries) error {
		return q.SetSetting(t.Context(), gen.SetSettingParams{Key: "k", Value: "v"})
	})
	if err != nil {
		t.Fatal(err)
	}
	got, err := second.Read().ListSettings(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 0 {
		t.Errorf("the second database has %v, want nothing", got)
	}
}

// Hundreds of tests call New, so it must not migrate each time. A limit in milliseconds
// would fail on a busy machine, so this compares with a migration at the same time.
func TestNewIsFast(t *testing.T) {
	dir := t.TempDir()
	started := time.Now()
	s, err := store.Open(t.Context(), dir)
	migrating := time.Since(started)
	if err != nil {
		t.Fatal(err)
	}
	s.Close()
	New(t) // migrates the template
	fastest := time.Hour
	for range 10 {
		started := time.Now()
		New(t)
		fastest = min(fastest, time.Since(started))
	}
	t.Logf("fastest call: %s, and %s with the migrations", fastest, migrating)
	if fastest > migrating/5 {
		t.Errorf("New takes %s, and the migrations take %s; want less than a fifth of it", fastest, migrating)
	}
}

func TestAfterCrashHasWhatWasCommitted(t *testing.T) {
	s := New(t)
	set := func(value string) error {
		return s.WriteTx(t.Context(), func(q *gen.Queries) error {
			return q.SetSetting(t.Context(), gen.SetSettingParams{Key: "k", Value: value})
		})
	}
	if err := set("before"); err != nil {
		t.Fatal(err)
	}
	crashed := AfterCrash(t, s)
	if err := set("after"); err != nil {
		t.Fatal(err)
	}
	for name, tt := range map[string]struct {
		got  *store.Store
		want string
	}{"crashed": {crashed, "before"}, "original": {s, "after"}, "crashed again": {AfterCrash(t, AfterCrash(t, s)), "after"}} {
		settings, err := tt.got.Read().ListSettings(t.Context())
		if err != nil || len(settings) != 1 || settings[0].Value != tt.want {
			t.Errorf("%s: the store has %v, %v, want %s", name, settings, err, tt.want)
		}
	}
}

// make test-scale times the migrations with them, and then the schema must be the one of today.
func TestWithoutMigrations(t *testing.T) {
	t.Parallel()
	for name, undo := range map[string]func(testing.TB, string){"moved tapes": WithoutMovedTapes, "kept files": WithoutKeptFiles} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			migratesAgain(t, undo)
		})
	}
}

func migratesAgain(t *testing.T, undo func(testing.TB, string)) {
	dir := t.TempDir()
	const schema = "SELECT type, name, sql FROM sqlite_schema ORDER BY name"
	s, err := store.Open(t.Context(), dir)
	if err == nil {
		err = s.Close()
	}
	if err != nil {
		t.Fatal(err)
	}
	before := Query(t, dir, schema)
	undo(t, dir)
	if older := Query(t, dir, schema); len(older) >= len(before) {
		t.Fatalf("the schema has %d entries before the migration, and %d after it", len(older), len(before))
	}
	s, err = store.Open(t.Context(), dir)
	if err == nil {
		err = s.Close()
	}
	if err != nil {
		t.Fatal(err)
	}
	if after := Query(t, dir, schema); !slices.Equal(after, before) {
		t.Errorf("the schema after the migrations differs:\n%s\nwant\n%s", strings.Join(after, "\n"), strings.Join(before, "\n"))
	}
}
