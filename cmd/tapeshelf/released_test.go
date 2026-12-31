package main

import (
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"testing"

	"github.com/tapeshelf-org/tapeshelf/internal/store/storetest"
)

// The program starts with the databases of each release and understands what is in them, also the
// settings, the jobs and the JSON in them. That every row is still there is the test of storetest.
//
// Not parallel: the program is stopped with a signal.
func TestTheProgramStartsWithTheDatabasesOfARelease(t *testing.T) {
	for _, version := range storetest.Releases(t) {
		t.Run(version, func(t *testing.T) {
			log := &logWatcher{addr: make(chan string, 1)}
			runWithLog(t, environment("127.0.0.1:0", storetest.Released(t, version)), log, func(addr string) {
				read := func(path string) (answer any) {
					t.Helper()
					res, err := http.Get("http://" + addr + path)
					if err != nil {
						t.Fatal(err)
					}
					defer res.Body.Close()
					body, err := io.ReadAll(res.Body)
					if err != nil || res.StatusCode != http.StatusOK {
						t.Errorf("GET %s = %d %.300s, %v", path, res.StatusCode, body, err)
						return nil
					}
					if strings.HasPrefix(path, "/api/") {
						if err := json.Unmarshal(body, &answer); err != nil {
							t.Errorf("GET %s: %v", path, err)
						}
					}
					return answer
				}
				for _, path := range []string{"/", "/jobs", "/tapes", "/collections", "/drives", "/settings", "/api/v1/settings", "/api/v1/plan", "/api/v1/overview",
					"/api/v1/setup", "/api/v1/setup/suggestions", "/api/v1/storage/exclusions"} {
					read(path)
				}
				// The objects of a list, one by one, because more of each is read then.
				for _, path := range []string{"/api/v1/collections", "/api/v1/tapes", "/api/v1/jobs", "/api/v1/tokens"} {
					answer := read(path)
					if page, ok := answer.(map[string]any); ok {
						answer = page["items"]
					}
					list, _ := answer.([]any)
					if len(list) == 0 {
						t.Errorf("GET %s has nothing of what the release has written", path)
					}
					for _, one := range list {
						if id, _ := one.(map[string]any)["id"]; path != "/api/v1/tokens" {
							read(path + "/" + strings.Trim(jsonOf(t, id), `"`))
						}
					}
				}
			})
			if text := log.text.String(); strings.Contains(text, "level=ERROR") {
				t.Errorf("the log has an error:\n%s", text)
			}
		})
	}
}

func jsonOf(t *testing.T, value any) string {
	t.Helper()
	text, err := json.Marshal(value)
	if err != nil {
		t.Fatal(err)
	}
	return string(text)
}
