package e2e

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"strings"
	"testing"
	"time"

	"github.com/tapeshelf-org/tapeshelf/internal/api"
	"github.com/tapeshelf-org/tapeshelf/internal/collection"
	"github.com/tapeshelf-org/tapeshelf/test/userdocs"
)

// recorded is a request of curl.
type recorded struct{ method, uri, authorization, body string }

// requestsOf runs the commands of a page of docs/user in a shell, with a server that only writes
// down what it gets.
func requestsOf(t *testing.T, page string) []recorded {
	t.Helper()
	if _, err := exec.LookPath("curl"); err != nil {
		t.Fatal("this test runs an example with curl: install it")
	}
	got := make(chan recorded, 100)
	server := httptest.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		got <- recorded{r.Method, r.URL.RequestURI(), r.Header.Get("Authorization"), string(body)}
	}))
	defer server.Close()
	blocks, err := userdocs.Commands("../../docs/user/" + page)
	if err != nil {
		t.Fatal(err)
	}
	script := strings.Join(blocks, "")
	const address = "NAS=http://nas:8420\n"
	if !strings.Contains(script, address) {
		t.Fatalf("the example does not begin with %s", address)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
	defer cancel()
	command := exec.CommandContext(ctx, "sh", "-e")
	command.Stdin = strings.NewReader(strings.Replace(script, address, "NAS="+server.URL+"\n", 1))
	command.Env = append(command.Environ(), "no_proxy=*")
	if out, err := command.CombinedOutput(); err != nil {
		t.Fatalf("%v: %s", err, out)
	}
	close(got)
	var all []recorded
	for r := range got {
		all = append(all, r)
	}
	return all
}

// The example in docs/user/restore.md finds a deleted file and brings its folder back. The
// application runs on the fake clock, where curl cannot reach it, so it gets the requests that
// curl has sent to another server.
func TestTheExampleOfARestore(t *testing.T) {
	t.Parallel()
	requests := requestsOf(t, "restore.md")
	if len(requests) != 3 {
		t.Fatalf("the example sends %+v", requests)
	}
	for _, r := range requests {
		if r.authorization != "Bearer ts_..." {
			t.Errorf("%s %s has the authorization %q", r.method, r.uri, r.authorization)
		}
	}
	search, plan, restore := requests[0], requests[1], requests[2]
	playNow(t, setup{}, func(t *testing.T, s *scenario) {
		const receipt, taxes = "documents/taxes/receipt-118.txt", "documents/taxes/2024.txt"
		s.nas.write(receipt, []byte("receipt 118"))
		s.nas.write(taxes, []byte("taxes"))
		s.nas.write("documents/letters/bank.txt", []byte("a letter"))
		documents := s.collectSmall("Documents", collection.Archive, "documents")
		s.scan()
		s.first(documents)
		s.must(os.Remove(s.nas.path(receipt)))
		s.scan()

		found := send[struct{ Items []api.File }](s, search.method, search.uri, nil)
		if len(found.Items) != 1 || found.Items[0].Path != s.nas.path(receipt) {
			t.Errorf("%s finds %+v", search.uri, found.Items)
		}

		// The storage folder of the scenario is not /storage.
		var body object
		s.must(json.Unmarshal([]byte(strings.ReplaceAll(restore.body, "/storage", s.nas.root)), &body))
		if plan.body != restore.body || plan.uri != restore.uri+"?dry_run=true" {
			t.Errorf("the plan is for another request: %+v and %+v", plan, restore)
		}
		if p := send[api.RestorePlan](s, plan.method, plan.uri, body); p.Files != 2 || len(p.Tapes) != 1 || p.Tapes[0].ID != "T001" {
			t.Errorf("the plan is %+v", p)
		}
		if jobs := s.unfinished(); len(jobs) > 0 {
			t.Errorf("the plan has added %+v", jobs)
		}
		job := send[api.Job](s, restore.method, restore.uri, body)
		s.wait(job.ID, "done")
		folder := "restore/" + time.Now().Format(time.DateOnly) + "/"
		if got := string(s.nas.read(folder + receipt)); got != "receipt 118" {
			t.Errorf("the deleted file is back as %q", got)
		}
		if got := string(s.nas.read(folder + taxes)); got != "taxes" {
			t.Errorf("the other file is back as %q", got)
		}
	})
}
