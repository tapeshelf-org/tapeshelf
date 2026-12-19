package main

import (
	"bytes"
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/mikolajmikolajczyk/tapeshelf/internal/api"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/catalog/backup"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/store"
)

// The button works in the running program, and the program starts with what the
// backup has in it. The tokens are not.
func TestRunBacksUpTheCatalog(t *testing.T) {
	dir, folder := t.TempDir(), t.TempDir()
	environ := append(environment("127.0.0.1:0", dir), "TAPESHELF_BACKUP_DIR="+folder)
	send := func(method, url, body string, status int) (answer api.CatalogStatus) {
		t.Helper()
		r, err := http.NewRequest(method, url, strings.NewReader(body))
		if err != nil {
			t.Fatal(err)
		}
		res, err := http.DefaultClient.Do(r)
		if err != nil {
			t.Fatal(err)
		}
		defer res.Body.Close()
		if res.StatusCode != status {
			t.Fatalf("%s %s = %d, want %d", method, url, res.StatusCode, status)
		}
		if strings.Contains(url, "/catalog") {
			if err := json.NewDecoder(res.Body).Decode(&answer); err != nil {
				t.Fatal(err)
			}
		}
		return answer
	}
	var status api.CatalogStatus
	runUntilSIGTERM(t, environ, func(addr string) {
		url := "http://" + addr + "/api/v1/"
		send("POST", url+"tokens", `{"name":"script","scopes":["read"]}`, http.StatusCreated)
		send("POST", url+"catalog/backup", "", http.StatusAccepted)
		for deadline := time.Now().Add(10 * time.Second); ; time.Sleep(10 * time.Millisecond) {
			if status = send("GET", url+"catalog", "", http.StatusOK); !status.Backup.Running {
				return
			}
			if time.Now().After(deadline) {
				t.Fatalf("the backup did not end: %+v", status)
			}
		}
	})
	if status.Backup.Problem != "" || len(status.Backup.Files) != 1 {
		t.Fatalf("%+v", status.Backup)
	}

	packed, err := os.ReadFile(filepath.Join(folder, status.Backup.Files[0].Name))
	if err != nil {
		t.Fatal(err)
	}
	var database bytes.Buffer
	if err := backup.Unpack(t.Context(), &database, bytes.NewReader(packed)); err != nil {
		t.Fatal(err)
	}
	restored := t.TempDir()
	if err := os.WriteFile(filepath.Join(restored, store.FileName), database.Bytes(), 0o600); err != nil {
		t.Fatal(err)
	}
	environ = append(environment("127.0.0.1:0", restored), "TAPESHELF_BACKUP_DIR="+folder)
	runUntilSIGTERM(t, environ, func(addr string) {
		if s := send("GET", "http://"+addr+"/api/v1/catalog", "", http.StatusOK); len(s.Backup.Files) != 1 {
			t.Errorf("the restored catalog does not know its backup: %+v", s.Backup)
		}
		res, err := http.Get("http://" + addr + "/api/v1/tokens")
		if err != nil {
			t.Fatal(err)
		}
		defer res.Body.Close()
		var tokens []api.Token
		if err := json.NewDecoder(res.Body).Decode(&tokens); err != nil || len(tokens) != 0 {
			t.Errorf("the restored catalog has the tokens %+v, %v", tokens, err)
		}
	})
}
