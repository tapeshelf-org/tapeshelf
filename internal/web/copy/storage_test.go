package copy

import (
	"strings"
	"testing"

	"github.com/tapeshelf-org/tapeshelf/internal/storage"
)

func TestEveryAdviceHasWords(t *testing.T) {
	facts := StorageFacts{Folder: "/storage/cloud", Speed: "18 MB/s", Drive: "140 MB/s", Least: "47 MB/s", Staging: "/staging", Free: "1.2 TB", Tape: "1.50 TB", Backups: "/storage/backup/tapeshelf"}
	used := ""
	for _, advice := range storage.AllAdvice {
		title, text := StorageAdvice(advice, facts)
		if title == "" || text == "" || strings.HasSuffix(title, ".") || !strings.HasSuffix(text, ".") {
			t.Errorf("%s: %q, %q", advice, title, text)
		}
		used += title + text
	}
	for _, value := range []string{facts.Folder, facts.Speed, facts.Drive, facts.Least, facts.Staging, facts.Free, facts.Tape, facts.Backups} {
		if !strings.Contains(used, value) {
			t.Errorf("no advice has the value %s", value)
		}
	}
	facts.Folder, facts.Several = "3 folders", true
	for advice, want := range map[storage.Advice]string{
		storage.SlowerThanDrive: "3 folders read at 18 MB/s, the drive writes up to 140 MB/s", storage.ThroughStaging: "3 folders read at 18 MB/s",
		storage.CannotFreeze: "3 folders can't be frozen", storage.Writable: "3 folders are writable",
	} {
		if title, _ := StorageAdvice(advice, facts); title != want {
			t.Errorf("%s: %q, want %q", advice, title, want)
		}
	}
	if _, text := StorageAdvice(storage.SlowerThanDrive, StorageFacts{}); strings.Contains(text, "as long as") {
		t.Errorf("without staging: %q", text)
	}
}
