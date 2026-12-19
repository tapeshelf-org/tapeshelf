package copy

import (
	"strings"
	"testing"

	"github.com/mikolajmikolajczyk/tapeshelf/internal/storage"
)

func TestEveryAdviceHasWords(t *testing.T) {
	facts := StorageFacts{Folder: "/storage/cloud", Speed: "18 MB/s", Drive: "140 MB/s", Least: "47 MB/s", Staging: "/staging", Free: "1.2 TB", Tape: "1.50 TB"}
	used := ""
	for _, advice := range storage.AllAdvice {
		title, text := StorageAdvice(advice, facts)
		if title == "" || text == "" || strings.HasSuffix(title, ".") || !strings.HasSuffix(text, ".") {
			t.Errorf("%s: %q, %q", advice, title, text)
		}
		used += title + text
	}
	for _, value := range []string{facts.Folder, facts.Speed, facts.Drive, facts.Least, facts.Staging, facts.Free, facts.Tape} {
		if !strings.Contains(used, value) {
			t.Errorf("no advice has the value %s", value)
		}
	}
	if _, text := StorageAdvice(storage.SlowerThanDrive, StorageFacts{}); strings.Contains(text, "as long as") {
		t.Errorf("without staging: %q", text)
	}
}
