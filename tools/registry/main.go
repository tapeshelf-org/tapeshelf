// Command registry looks after the container package that the job `image` of
// .github/workflows/ci.yml fills:
//
//	go run ./tools/registry private ghcr.io/<organisation>/<name> [<tag>...]
//	go run ./tools/registry prune ghcr.io/<organisation>/<name>
//
// private fails unless the package exists, GitHub calls it private and it cannot be
// pulled without a login. If it can, the versions with the tags are deleted: the
// workflow names those that it has just pushed. The repository is public and the
// image must not be; "Passing on the image" in docs/dependencies.md says why.
//
// prune deletes old versions; see old.
//
// Both use the token in GITHUB_TOKEN, which needs admin rights to the package.
package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"regexp"
	"slices"
	"strings"
	"time"
)

func main() {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
	defer cancel()
	if err := run(ctx, os.Args[1:], os.Getenv("GITHUB_TOKEN"), os.Stdout); err != nil {
		// The first words make GitHub show the line on the page of the run.
		fmt.Printf("::error::%s\n", strings.ReplaceAll(err.Error(), "\n", "%0A"))
		os.Exit(1)
	}
}

func run(ctx context.Context, args []string, token string, out io.Writer) error {
	if len(args) < 2 || args[0] != "private" && (args[0] != "prune" || len(args) > 2) {
		return errors.New("usage: registry private <image> [<tag>...] | registry prune <image>")
	}
	name, ok := strings.CutPrefix(args[1], "ghcr.io/")
	org, pkg, both := strings.Cut(name, "/")
	if !ok || !both || org == "" || pkg == "" {
		return fmt.Errorf("%q is not ghcr.io/<organisation>/<name>", args[1])
	}
	if token == "" {
		return errors.New("GITHUB_TOKEN is empty")
	}
	p := &pack{org: org, name: pkg, token: token, api: "https://api.github.com", registry: "https://ghcr.io", out: out}
	if args[0] == "prune" {
		return p.prune(ctx, time.Now())
	}
	return p.private(ctx, args[2:])
}

// pack is a container package of an organisation.
type pack struct {
	org, name     string
	token         string
	api, registry string // the addresses of GitHub and its registry
	out           io.Writer
}

// private returns nil only if the package is certainly private. Anything unclear is an error.
func (p *pack) private(ctx context.Context, pushed []string) error {
	visibility, err := p.visibility(ctx)
	open, anonymousErr := p.anonymous(ctx)
	if !open && (visibility == "" || visibility == "private") {
		if err := errors.Join(err, anonymousErr); err != nil {
			return fmt.Errorf("it is not certain that the package is private: %w", err)
		}
		fmt.Fprintln(p.out, "The package is private, and a pull without a login is refused.")
		return nil
	}
	problem := fmt.Errorf(`ANYBODY MAY BE ABLE TO PULL THIS IMAGE: GitHub calls the package %q; a pull without a login is possible: %t.
Delete the variable PUSH_IMAGE of the repository, and then the whole package: a public one cannot be made private again. "The image" in AGENTS.md has the steps`, visibility, open)
	if len(pushed) == 0 {
		return problem
	}
	versions, err := p.versions(ctx)
	if err != nil {
		return errors.Join(problem, fmt.Errorf("what this run has pushed is still there: %w", err))
	}
	for _, v := range versions {
		if slices.ContainsFunc(v.tags(), func(tag string) bool { return slices.Contains(pushed, tag) }) {
			if err := p.remove(ctx, v); err != nil {
				problem = errors.Join(problem, err)
			}
		}
	}
	return problem
}

// visibility returns what GitHub says: private, internal or public.
func (p *pack) visibility(ctx context.Context) (string, error) {
	var answer struct{ Visibility string }
	if err := p.call(ctx, http.MethodGet, "", &answer); err != nil {
		return "", err
	}
	if answer.Visibility == "" {
		return "", errors.New("GitHub does not say whether the package is private")
	}
	return answer.Visibility, nil
}

// anonymous says whether somebody without a login may pull from the package. The registry
// gives a token for a public package to anybody, also for a tag that does not exist. For a
// private one, and for one that does not exist, it refuses.
func (p *pack) anonymous(ctx context.Context) (bool, error) {
	query := url.Values{"service": {"ghcr.io"}, "scope": {"repository:" + p.org + "/" + p.name + ":pull"}}
	var status int
	var err error
	for try := range 3 {
		if try > 0 {
			select {
			case <-ctx.Done():
				return false, ctx.Err()
			case <-time.After(retryAfter):
			}
		}
		if status, _, err = send(ctx, http.MethodGet, p.registry+"/token?"+query.Encode(), ""); err != nil {
			continue
		}
		switch status {
		case http.StatusOK:
			return true, nil
		case http.StatusUnauthorized, http.StatusForbidden:
			return false, nil
		}
		err = fmt.Errorf("the registry answered a request without a login with %d", status)
	}
	return false, err
}

// retryAfter is a variable for the tests.
var retryAfter = 5 * time.Second

// version is an image in the package.
type version struct {
	ID        int64     `json:"id"`
	CreatedAt time.Time `json:"created_at"`
	Metadata  struct {
		Container struct{ Tags []string }
	}
}

func (v version) tags() []string { return v.Metadata.Container.Tags }

func (p *pack) versions(ctx context.Context) ([]version, error) {
	const perPage = 100
	var all []version
	for page := 1; ; page++ {
		var some []version
		if err := p.call(ctx, http.MethodGet, fmt.Sprintf("/versions?per_page=%d&page=%d", perPage, page), &some); err != nil {
			return nil, err
		}
		all = append(all, some...)
		if len(some) < perPage {
			return all, nil
		}
	}
}

func (p *pack) remove(ctx context.Context, v version) error {
	if err := p.call(ctx, http.MethodDelete, fmt.Sprintf("/versions/%d", v.ID), nil); err != nil {
		return fmt.Errorf("version %d with the tags %q is still there: %w", v.ID, v.tags(), err)
	}
	fmt.Fprintf(p.out, "Deleted version %d of %s with the tags %q.\n", v.ID, v.CreatedAt.Format(time.DateOnly), v.tags())
	return nil
}

// An image stays for this long, and the newest ones stay however old they are.
const (
	keepFor    = 60 * 24 * time.Hour
	keepNewest = 20
)

// The tag of a version of tapeshelf, and the two tags that move.
var keepTag = regexp.MustCompile(`^(v[0-9].*|main|ltfs-cache)$`)

// old returns the versions to delete: those older than keepFor that are not among the
// newest and have no tag to keep.
func old(versions []version, now time.Time) []version {
	versions = slices.Clone(versions)
	slices.SortFunc(versions, func(a, b version) int { return b.CreatedAt.Compare(a.CreatedAt) })
	return slices.DeleteFunc(versions[min(keepNewest, len(versions)):], func(v version) bool {
		return now.Sub(v.CreatedAt) <= keepFor || slices.ContainsFunc(v.tags(), keepTag.MatchString)
	})
}

func (p *pack) prune(ctx context.Context, now time.Time) error {
	versions, err := p.versions(ctx)
	if err != nil {
		return err
	}
	var problems []error
	remove := old(versions, now)
	for _, v := range remove {
		problems = append(problems, p.remove(ctx, v))
	}
	fmt.Fprintf(p.out, "%d of %d versions were old.\n", len(remove), len(versions))
	return errors.Join(problems...)
}

// call sends a request about the package to the API of GitHub. A version that is already
// gone counts as deleted, because two runs may tidy up at the same time.
func (p *pack) call(ctx context.Context, method, path string, answer any) error {
	address := p.api + "/orgs/" + url.PathEscape(p.org) + "/packages/container/" + url.PathEscape(p.name) + path
	status, body, err := send(ctx, method, address, p.token)
	switch {
	case err != nil:
		return err
	case method == http.MethodDelete && (status == http.StatusNoContent || status == http.StatusNotFound):
		return nil
	case status != http.StatusOK || answer == nil:
		return fmt.Errorf("%s %s = %d %s", method, address, status, body)
	}
	return json.Unmarshal(body, answer)
}

func send(ctx context.Context, method, address, token string) (status int, body []byte, err error) {
	req, err := http.NewRequestWithContext(ctx, method, address, nil)
	if err != nil {
		return 0, nil, err
	}
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
		req.Header.Set("Accept", "application/vnd.github+json")
	}
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		return 0, nil, err
	}
	defer res.Body.Close()
	body, err = io.ReadAll(io.LimitReader(res.Body, 10<<20))
	return res.StatusCode, body, err
}
