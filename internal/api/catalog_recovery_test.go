package api

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/tapeshelf-org/tapeshelf/internal/access"
)

const recoveryURL = "/api/v1/recovery"

const notNeeded = `{"needed":false,"read":null,"found":null,"tapes_seen":[],"tapes_missing":[],"job":null,` + notReady + `,"problem":""}`

const notReady = `"ready":false,"match":"waits","matched":{"files":0,"bytes":0},"waiting":{"files":0,"bytes":0},"folders_not_found":[]`

func TestCatalogRecoveryIsNotNeeded(t *testing.T) {
	t.Parallel()
	withWorkshop(t, nil, func(t *testing.T, w *workshop) {
		w.want(200, notNeeded, "GET", recoveryURL, "")
		w.wantError(400, "confirm_required", "POST", recoveryURL+"/start-fresh", `{"confirm":"fresh"}`)
		w.wantError(400, "confirm_required", "POST", recoveryURL+"/start-fresh", `{}`)
		w.wantError(409, "conflict", "POST", recoveryURL+"/start-fresh", `{"confirm":"FRESH"}`)
		w.wantError(409, "conflict", "POST", recoveryURL+"/skip-tape", `{"tape":"T001"}`)

		// A tape that was left out can be read at any time.
		w.insertBlank()
		id := w.job("POST", recoveryURL+"/read-tape", "").ID
		for j := w.job("GET", jobURL(id, ""), ""); j.State != "done"; j = w.job("GET", jobURL(id, ""), "") {
			w.pass(1e9)
		}
		w.want(200, strings.Replace(notNeeded, `"found":null`, `"found":{"kind":"blank","tape":"","name":"","barcode":"","written_at":null}`, 1), "GET", recoveryURL, "")

		// The kind needs the scope of the endpoint.
		w.caller = withScope(access.Manage)
		w.wantError(403, "forbidden_scope", "POST", jobsURL, `{"kind":"catalog_rebuild"}`)
		w.wantError(403, "forbidden_scope", "POST", recoveryURL+"/read-tape", "")
	})
}

// Two tapes were read before, as internal/recovery keeps them. One of them may have more.
func TestCatalogRecovery(t *testing.T) {
	t.Parallel()
	inSetup(t, nil, func(t *testing.T, w *workshop) {
		write := func(name string, content any) {
			text, err := json.Marshal(content)
			w.must(err)
			path := filepath.Join(w.data, "recovery", name)
			w.must(os.MkdirAll(filepath.Dir(path), 0o700))
			w.must(os.WriteFile(path, text, 0o600))
		}
		type fields = map[string]any
		at := "2026-12-12T21:40:00Z"
		tape := func(id, has string) fields {
			return fields{"ID": id, "Name": "Games Vol. 1", "UUID": id, "Place": "home", "WrittenAt": at, "Condition": "ok", "Has": has}
		}
		write("tapes/one/tape.json", fields{"Info": fields{"volume_uuid": "T002"}})
		write("prepared.json", fields{
			"MadeOf": "x", "Tapes": []fields{tape("T001", "wanted"), tape("T002", "source"), tape("T003", "known")},
			"Source": fields{"Tape": "T002", "Name": "Games Vol. 1", "At": at, "Tapes": 3, "Files": 7, "Collections": 1},
		})
		state := func(first string) string {
			return `{"needed":true,"read":{"tape":"T002","name":"Games Vol. 1","written_at":"` + at + `","tapes":3,"files":7,"collections":1},"found":null,` +
				`"tapes_seen":[{"tape":"T002","name":"Games Vol. 1","place":"home","written_at":"` + at + `","state":"source"}],` +
				`"tapes_missing":[{"tape":"T001","name":"Games Vol. 1","place":"home","written_at":"` + at + `","state":"` + first + `"}],"job":null,` + notReady + `,"problem":""}`
		}
		w.want(200, state("wanted"), "GET", recoveryURL, "")
		w.wantSetup("while the catalog comes back", inStep("recovery"))
		w.wantError(409, "conflict", "POST", completeURL, `{"start_first_tape":false}`)
		w.wantError(404, "not_found", "POST", recoveryURL+"/skip-tape", `{"tape":"T009"}`)
		w.wantError(409, "conflict", "POST", recoveryURL+"/skip-tape", `{"tape":"T002"}`)
		w.want(200, state("skipped"), "POST", recoveryURL+"/skip-tape", `{"tape":"T001"}`)

		w.want(200, notNeeded, "POST", recoveryURL+"/start-fresh", `{"confirm":"FRESH"}`)
		w.wantSetup("after that", inStep("drive"))
	})
}
