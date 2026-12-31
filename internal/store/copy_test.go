package store

import (
	"bytes"
	"context"
	"errors"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

// inCopies has the reason for every table to be in a copy of the catalog. A recovery
// begins with nothing but a copy.
var inCopies = map[string]string{
	"schema_migrations": "Open needs to know which migrations the copy has",
	"settings":          "a recovery brings back what the user has set; secrets are never in it",
	"jobs":              "the catalog says which job wrote a file, and their numbers must not be used again",
	"job_steps":         "they belong to the jobs",
	"job_log":           "it belongs to the jobs, and has at most 500 lines of each",
	"job_items":         "a job that writes goes on with them after a recovery; it is empty when no write job is in the queue",
	"restore_files":     "a job that restores goes on with them after a recovery; they are empty when there is no such job",
	"restore_reads":     "they belong to restore_files",
	"problems":          "a job that waits for an answer still waits after a recovery, and their numbers must not be used again",
	"drives":            "the user has accepted them and given them a role",
	"drive_reads":       "the history of the drives, which a recovered instance goes on with",
	"drive_writes":      "it belongs to that history",
	"drive_checks":      "it belongs to that history; nobody wants to fetch all tapes again",
	"catalog_backup":    "a recovered instance goes on with the backups of the lost one",

	"collections": "the catalog", "folders": "the catalog", "scans": "the catalog", "dirs": "the catalog",
	"volumes": "the tape registry", "tapes": "the tape registry; without it, a number could be used twice",
	"items": "the catalog", "contents": "the catalog", "files": "the catalog", "past_versions": "the catalog",
	"snapshots": "the catalog", "snapshot_changes": "the catalog; without it, nobody knows which files a snapshot has",
	"snapshot_copies":  "the catalog; without it, nobody knows the second chain of a collection",
	"snapshot_needs":   "the catalog; without it, nobody knows which tapes a snapshot needs without looking at each file",
	"snapshot_folders": "the sums of snapshot_changes; making them again needs all files of all snapshots",
	"packs":            "the catalog", "pack_members": "the catalog", "tape_files": "the catalog", "dir_tapes": "the catalog", "dir_moved_tapes": "the catalog", "shared_tapes": "the catalog",
	"owners": "they belong to the files", "content_types": "they belong to the contents",
	"attribute_sets":       "they belong to the files; whoever does not want them anywhere else switches them off, and then they are deleted",
	"exclusions":           "a recovered catalog must not archive folders that the user has left out on purpose",
	"left_out_patterns":    "nor names that the user leaves out everywhere",
	"total_changes":        "it is always empty",
	"moved_tape_changes":   "it is always empty",
	"kept_files":           "the files that dirs.kept_files counts; triggers keep both, so it must not be missing",
	"accepted_suggestions": "they belong to the collections, and say nothing that their folders do not say",

	"search": searchIndex, "search_data": searchIndex, "search_idx": searchIndex, "search_docsize": searchIndex, "search_config": searchIndex,
	"search_progress": searchIndex,

	"photo_details": "reading them again takes hours, and is impossible for photos that are only on tape",

	"photos":        "what the page Photos shows; making it again at the start would hold up the recovery",
	"photo_months":  "the sums of photos; triggers keep them, so they must not be missing",
	"photo_version": "it belongs to photo_months",
	"photo_changes": "it is always empty",

	"summaries":      "whoever recovers the catalog may not have the exporter any more",
	"summary_search": summaryIndex, "summary_search_data": summaryIndex, "summary_search_idx": summaryIndex, "summary_search_docsize": summaryIndex, "summary_search_config": summaryIndex,
	"summary_entries": "they say what the files on the tapes are, also those that are nowhere else",
	"tape_summaries":  "nobody could say of a tape in a cupboard whether it has a summary",

	"job_flows":      "they belong to the jobs, with a row for each mount, and say which sources need a buffer",
	"buffer_answers": "a recovered instance must not ask again for what the user has answered",

	"places": "they say where the tapes are, which matters most when the catalog of a burned house is recovered",
	"trips":  "a tape on the way is neither here nor there", "trip_tapes": "a tape on the way is neither here nor there",
	"copy_places": "they belong to the collections",

	"first_order":    "the user has chosen it",
	"write_holds":    "a recovered instance must not repeat a job that the user has cancelled",
	"snapshot_skips": "a recovered instance must not take the snapshot that the user has skipped",
	"copy_holds":     "the same for the jobs that copy a tape",
	"tape_marks":     "a recovered instance has to know which old tapes still need their note",
	"snapshot_holds": "the same for the jobs that write a snapshot to another chain",
	"blank_tapes":    "the user has counted them, and does not count them again only because the NAS has burned",
	"setup_state":    "a recovered instance must not ask again for what was done or closed",

	"generation_plan": "the user has chosen it, and the choices are in the collections and the tapes",

	"label_layouts":  "the sheets that the user has measured, and how far the one in the drawer is used",
	"case_form":      "the user has chosen it, and the cases in the cupboard have it",
	"printed_labels": "without them, a recovered instance would want to print the labels of all tapes again",

	"library_names":  "the tapes from before a recovery have them in their copies, and belong to the same library",
	"recovery_tapes": "they say what the catalog does not have, and the next recovery has to ask for them again",
	"missing_files":  "only this table says that a rebuilt tape lacks something, and what",

	"unreadable_files": "a recovered instance must not rely on what a check could not read",
	"tape_readings":    "without them, it would ask for a damaged tape that was read already",

	"scanned_mounts": "without them, the first scan after a recovery would take the empty folder of a share that is not mounted for its files",
	"folder_stats":   "they belong to the scans, and are at most 20,000 rows",
	"gone_totals":    "the sums of what files has; triggers keep them, so they must not be missing",
}

const searchIndex = "it needs 10 bytes for each file, and without it a recovered catalog could not be searched quickly at first"

const summaryIndex = "without it, a recovered catalog could not be searched quickly at first; the plan of a tape counts it"

func TestCopyDecidesAboutEveryTable(t *testing.T) {
	s := mustOpen(t, t.TempDir(), nil)
	names := query[string](t, s.readers, "SELECT group_concat(name) FROM sqlite_schema WHERE type = 'table' AND name NOT LIKE 'sqlite_%'")
	decided := slices.Concat(notInCopies, slices.Collect(maps.Keys(inCopies)))
	slices.Sort(decided)
	var tables []string
	for name := range bytes.SplitSeq([]byte(names), []byte(",")) {
		tables = append(tables, string(name))
	}
	slices.Sort(tables)
	if !slices.Equal(tables, decided) {
		t.Errorf("the database has the tables\n%q. This test and notInCopies have\n%q.\nDecide whether a new table belongs into a copy: can it have a secret, and does a recovery need it?", tables, decided)
	}
}

func TestCopyTo(t *testing.T) {
	s := smallCatalog(t)
	for _, q := range []string{
		"INSERT INTO settings VALUES ('kept', 'SETTING')",
		"INSERT INTO tokens VALUES ('tok_1', 'NAME-OF-TOKEN', 'admin', CAST('HASH-OF-TOKEN' AS BLOB), 1, 1)",
		"INSERT INTO idempotency_keys VALUES ('CALLER', 'KEY-OF-REQUEST', x'00', 1, 200, '', CAST('ANSWER' || hex(zeroblob(100000)) AS BLOB))",
	} {
		if _, err := s.writer.ExecContext(t.Context(), q); err != nil {
			t.Fatal(err)
		}
	}
	dir := t.TempDir()
	path := filepath.Join(dir, FileName)
	if err := s.CopyTo(t.Context(), path); err != nil {
		t.Fatal(err)
	}
	content, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	// Not even in pages that are free.
	for _, secret := range []string{"NAME-OF-TOKEN", "HASH-OF-TOKEN", "CALLER", "KEY-OF-REQUEST", "ANSWER"} {
		if bytes.Contains(content, []byte(secret)) {
			t.Errorf("the copy has %s", secret)
		}
	}
	// With 2 in these places, a reader would need a log next to the file, which it
	// cannot create on a tape.
	if content[18] != 1 || content[19] != 1 {
		t.Errorf("the copy is in WAL mode")
	}
	if info, err := os.Stat(path); err != nil || info.Mode().Perm() != 0o600 {
		t.Errorf("the copy has the mode %v, %v", info.Mode(), err)
	}
	if files, _ := os.ReadDir(dir); len(files) != 1 {
		t.Errorf("there are %v", files)
	}

	copied := mustOpen(t, dir, nil)
	for q, want := range map[string]int{
		"SELECT count(*) FROM files": 1, "SELECT count(*) FROM tape_files": 2, "SELECT count(*) FROM settings": 1,
		"SELECT count(*) FROM tokens": 0, "SELECT count(*) FROM idempotency_keys": 0,
	} {
		if got := query[int](t, copied.readers, q); got != want {
			t.Errorf("%s = %d, want %d", q, got, want)
		}
	}
	if got := query[int](t, s.readers, "SELECT count(*) FROM tokens"); got != 1 {
		t.Error("the copy has changed the original")
	}

	if err := s.CopyTo(t.Context(), path); !errors.Is(err, fs.ErrExist) {
		t.Errorf("over an existing file: %v", err)
	}
	if again, err := os.ReadFile(path); err != nil || len(again) == 0 {
		t.Errorf("the existing file is gone: %v", err)
	}
}

// What the user has typed for himself stays at home. A backup has it.
func TestCopyForTape(t *testing.T) {
	s := smallCatalog(t)
	long := strings.Repeat("x", 10_000) // so that it has pages of its own
	for _, q := range []string{
		"INSERT INTO settings VALUES ('notify.ntfy_url', 'SECRET-TOPIC" + long + "'), ('notify.added_later', 'SECRET-ADDRESS'), ('access.trusted_proxy', 'SECRET-PROXY'), ('numbering.digits', '4')",
		"INSERT INTO tokens VALUES ('tok_1', 'SECRET-TOKEN', 'admin', CAST('HASH' AS BLOB), 1, 1)",
		`INSERT INTO collections (slug, name, kind, label_name, created_at, settings)
			VALUES ('docs', 'Docs', 'snapshot', 'Docs', 1, '{"snapshot":{"every_months":3,"pre_command":"dump --password=SECRET-COMMAND"}}')`,
		`INSERT INTO jobs (id, kind, title, collection, tapes, params, added_by, automatic, state, rank, access, only_drive, created_at, finished_at)
			VALUES (901, 'snapshot', '', '', '[]', '{}', '', 0, 'done', 1, 'new', '', 1, 1), (902, 'write', '', '', '[]', '{}', '', 0, 'done', 2, 'new', '', 1, 1)`,
		"INSERT INTO job_log VALUES (901, 1, 1, '> SECRET-OUTPUT'), (902, 1, 1, 'Done.')",
		"INSERT INTO photo_details (content_id, version, taken, taken_from, latitude, longitude, with_gps) SELECT min(id), 1, 1, 0, 50.5, 19.5, 1 FROM contents",
	} {
		if _, err := s.writer.ExecContext(t.Context(), q); err != nil {
			t.Fatal(err)
		}
	}
	for name, test := range map[string]struct {
		copy     func(context.Context, string) error
		secrets  int
		position string
		private  string // the addresses and commands that a recovery with this copy finds
	}{"backup": {s.CopyTo, 5, "50.5", "3 1"}, "tape": {s.CopyForTape, 0, "none", "0 0"}} {
		dir := t.TempDir()
		path := filepath.Join(dir, FileName)
		if err := test.copy(t.Context(), path); err != nil {
			t.Fatal(err)
		}
		content, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		// Also in pages that are free.
		if got := bytes.Count(content, []byte("SECRET-")); got != test.secrets {
			t.Errorf("the copy for a %s has %d secrets, want %d", name, got, test.secrets)
		}
		copied := mustOpen(t, dir, nil)
		for q, want := range map[string]string{
			"SELECT value FROM settings WHERE key = 'numbering.digits'":                   "4",
			"SELECT settings ->> '$.snapshot.every_months' FROM collections WHERE id = 2": "3",
			"SELECT settings FROM collections WHERE id = 1":                               "{}",
			"SELECT text FROM job_log WHERE job = 902":                                    "Done.",
			"SELECT ifnull(latitude, 'none') FROM photo_details":                          test.position,
			`SELECT (SELECT count(*) FROM settings WHERE key GLOB 'notify.*' OR key GLOB 'access.*') || ' ' ||
				(SELECT count(settings ->> '$.snapshot.pre_command') FROM collections)`: test.private,
		} {
			if got := query[string](t, copied.readers, q); got != want {
				t.Errorf("%s: %s = %q, want %q", name, q, got, want)
			}
		}
	}
}

func TestCopyToLeavesNothingBehind(t *testing.T) {
	dir := t.TempDir()
	s := mustOpen(t, dir, nil)
	if _, err := s.writer.ExecContext(t.Context(), "WITH RECURSIVE n (i) AS (SELECT 1 UNION ALL SELECT i + 1 FROM n WHERE i < 20000) INSERT INTO settings SELECT i, hex(randomblob(100)) FROM n"); err != nil {
		t.Fatal(err)
	}
	to := t.TempDir()
	nothing := func(when string) {
		t.Helper()
		if files, err := os.ReadDir(to); err != nil || len(files) > 0 {
			t.Errorf("%s: there are %v, %v", when, files, err)
		}
	}
	ctx, cancel := context.WithTimeout(t.Context(), time.Millisecond)
	defer cancel()
	if err := s.CopyTo(ctx, filepath.Join(to, "copy")); !errors.Is(err, context.DeadlineExceeded) {
		t.Errorf("after the end of the context: %v", err)
	}
	nothing("after the end of the context")

	size, err := s.Size(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	// Half of the pages become nonsense.
	path := filepath.Join(dir, FileName)
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if info.Size() != size {
		t.Errorf("Size = %d, but the file has %d bytes", size, info.Size())
	}
	f, err := os.OpenFile(path, os.O_WRONLY, 0)
	if err != nil {
		t.Fatal(err)
	}
	_, err = f.WriteAt(bytes.Repeat([]byte{0xa5}, int(size/2)), size/2)
	if err := errors.Join(err, f.Close()); err != nil {
		t.Fatal(err)
	}
	s = mustOpen(t, dir, nil)
	if err := s.CopyTo(t.Context(), filepath.Join(to, "copy")); !errors.Is(err, ErrDamaged) {
		t.Errorf("a damaged database: %v", err)
	}
	nothing("after the copy of a damaged database")
}
