package e2e

import (
	"bytes"
	"cmp"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/mikolajmikolajczyk/tapeshelf/internal/api"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/catalog/backup"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/collection"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/library"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/store"
)

// backups returns the names of the backups of the catalog in the backup folder, in order.
func (s *scenario) backups() []string {
	s.t.Helper()
	entries, err := os.ReadDir(cmp.Or(s.backupDir, filepath.Join(s.process.dir, "backup")))
	s.must(err)
	var names []string
	for _, e := range entries {
		names = append(names, e.Name())
	}
	return names
}

// A power cut leaves the old backup and an unfinished file on the NAS. The next backup
// removes that file, rotates only after success, and can replace a lost catalog.
func TestPowerCutDuringACatalogBackup(t *testing.T) {
	t.Parallel()
	for _, step := range []string{"write", "rename"} {
		t.Run(step, func(t *testing.T) {
			play(t, setup{backupsOnNAS: true, env: []string{"TAPESHELF_BACKUP_KEEP=1"}}, func(t *testing.T, s *scenario) {
				const file = "documents/letter.txt"
				content := noise(file, 4096)
				s.nas.write(file, content)
				slug := s.collect("Documents", collection.Archive, "documents")
				s.scan()
				fileURL := fmt.Sprintf("/api/v1/files/%d", s.file(slug, file))
				wantFile := get[api.File](s, fileURL)
				send[api.CatalogStatus](s, http.MethodPost, "/api/v1/catalog/backup", nil)
				s.pass(time.Second)
				before := get[api.CatalogStatus](s, "/api/v1/catalog").Backup
				if before.Running || before.Problem != "" || len(before.Files) != 1 {
					t.Fatalf("before the power cut: %+v", before)
				}
				old := before.Files[0].Name
				oldBytes := s.nas.read("backup/tapeshelf/" + old)

				// The cut is inside the backup goroutine, while writing the compressed bytes
				// or after syncing and reading them back, just before giving the file its name.
				p := s.process
				cut := &backupCut{step: step}
				if step == "write" {
					cut.skip.Store(1)
				}
				p.backupCut.Store(cut)
				_, err := p.request(http.MethodPost, "/api/v1/catalog/backup", nil)
				if err != nil && p.power.Err() == nil {
					t.Fatal(err)
				}
				s.awaitPowerCut()
				left := s.backups()
				var part string
				for _, name := range left {
					if strings.HasSuffix(name, ".part") && strings.TrimSuffix(name, ".part") != old {
						part = name
					}
				}
				if len(left) != 2 || part == "" || !slices.Contains(left, old) {
					t.Fatalf("after the power cut the backup folder has %q; want %s and a .part", left, old)
				}
				if !bytes.Equal(s.nas.read("backup/tapeshelf/"+old), oldBytes) {
					t.Fatal("the power cut changed the earlier backup")
				}
				partial := s.nas.read("backup/tapeshelf/" + part)
				if len(partial) == 0 {
					t.Fatalf("before %s the unfinished backup has %d bytes", step, len(partial))
				}
				if err := backup.Unpack(t.Context(), io.Discard, bytes.NewReader(partial)); (err != nil) != (step == "write") {
					t.Fatalf("before %s unpacking the unfinished backup gives %v", step, err)
				}
				after := get[api.CatalogStatus](s, "/api/v1/catalog").Backup
				if after.Running || after.LastAt == nil || before.LastAt == nil || !after.LastAt.Equal(*before.LastAt) || !slices.Equal(after.Files, before.Files) {
					t.Fatalf("the interrupted backup was counted: before %+v, after %+v", before, after)
				}

				// A change made after the cut must be in the next backup, so restoring the
				// earlier one by mistake cannot make this test pass.
				place := send[api.Place](s, http.MethodPost, "/api/v1/places", object{"name": "After the power cut"})
				send[api.CatalogStatus](s, http.MethodPost, "/api/v1/catalog/backup", nil)
				s.pass(time.Second)
				after = get[api.CatalogStatus](s, "/api/v1/catalog").Backup
				if after.Running || after.Problem != "" || after.FailedAt != nil || len(after.Files) != 1 || after.Files[0].Name == old {
					t.Fatalf("the next backup did not succeed: %+v", after)
				}
				name := after.Files[0].Name
				if left := s.backups(); !slices.Equal(left, []string{name}) {
					t.Fatalf("after the next backup the folder has %q, want only %s", left, name)
				}
				compressed, err := s.process.request(http.MethodGet, "/api/v1/catalog/backups/"+name, nil)
				s.must(err)
				var database bytes.Buffer
				s.must(backup.Unpack(t.Context(), &database, bytes.NewReader(compressed)))

				// Follow the manual recovery: stop, unpack into a fresh data folder and start.
				s.must(s.process.stop())
				// The source is gone, so the startup scan cannot recreate its catalog entry.
				s.must(os.Remove(s.nas.path(file)))
				dir := s.process.next()
				s.must(os.MkdirAll(filepath.Join(dir, "data"), 0o755))
				s.must(os.WriteFile(filepath.Join(dir, "data", store.FileName), database.Bytes(), 0o600))
				s.process = newProcess(s, dir)
				s.process.start()
				s.pass(3 * time.Second)
				if got := get[[]api.Place](s, "/api/v1/places"); !slices.Contains(got, place) {
					t.Errorf("the restored catalog has places %+v, want %+v among them", got, place)
				}
				gotFile := get[api.File](s, fileURL)
				if gotFile.ID != wantFile.ID || gotFile.Collection != slug || gotFile.Path != wantFile.Path ||
					gotFile.SizeBytes != wantFile.SizeBytes || gotFile.SHA256 != wantFile.SHA256 || !gotFile.ModifiedAt.Equal(wantFile.ModifiedAt) {
					t.Errorf("the restored catalog has file %+v, want %+v", gotFile, wantFile)
				}
			})
		})
	}
}

// A backup of the catalog follows every tape that a job has finished: one that a write job has
// written, and one that was made in the place of a lost tape, as copies are. Neither waits for
// the night.
func TestABackupAfterEveryTape(t *testing.T) {
	play(t, setup{}, func(t *testing.T, s *scenario) {
		// The backup that comes some minutes after every start is over, and the next one by
		// itself is at 04:00. So any other backup before that is one for a tape.
		s.pass(6 * time.Minute)
		before := s.backups()
		if len(before) != 1 {
			t.Fatalf("after the start, the backups are %q", before)
		}
		night := time.Date(2000, 1, 1, 4, 0, 0, 0, time.Local)
		// wantOneMore checks that a job has made one more backup.
		wantOneMore := func(job int64, what string) {
			t.Helper()
			ended := s.wait(job, "done").FinishedAt
			s.pass(time.Minute)
			now := s.backups()
			if len(now) != len(before)+1 || !slices.Equal(now[:len(before)], before) {
				t.Errorf("after %s, the backups are %q, and they were %q", what, now, before)
			}
			if ended == nil || !time.Now().Before(night) {
				t.Errorf("%s has ended at %v, and the time is %v, so the backup can be the one of the night", what, ended, time.Now())
			}
			before = now
		}

		s.nas.games("games", 2)
		games := s.collect("PS5", collection.Archive, "games")
		s.scan()
		s.insert(s.blank())
		wantOneMore(s.archive(games), "a write job")
		s.wantArchived(games)

		s.drive.eject()
		send[api.Tape](s, http.MethodPost, "/api/v1/tapes/T001/lost", object{"reason": library.Lost})
		rebuild := send[api.Job](s, http.MethodPost, "/api/v1/tapes/T001/rebuild", nil)
		s.insert(s.blank())
		wantOneMore(rebuild.ID, "a rebuild")
		s.wantArchived(games)
	})
}
