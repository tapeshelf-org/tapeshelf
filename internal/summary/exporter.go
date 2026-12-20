package summary

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"iter"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"time"
)

// Request is the first line that an exporter gets.
type Request struct {
	Contract   int        `json:"contract"` // Export sets it
	Collection Collection `json:"collection"`
	Folders    []string   `json:"folders"`       // of the collection, below the storage folder
	Reason     string     `json:"reason"`        // one of the constants below
	Job        int64      `json:"job,omitempty"` // the number of the job that asks
}

// Why an exporter is asked. It is only for its log.
const (
	ForWrite  = "write"  // a job begins to write to a tape
	ForUpdate = "update" // somebody has pressed "Update now"
	ForCheck  = "check"  // tapeshelf exporter check
)

// Collection is the collection that the exporter has to describe.
type Collection struct {
	ID   string `json:"id"`
	Name string `json:"name"`
	Kind string `json:"kind"`
}

// Item is one of the other lines of the request: a file or a folder that is never split
// across tapes. A path that is not UTF-8 cannot be sent, so leave it out.
type Item struct {
	Path     string    `json:"path"`
	Size     int64     `json:"size"`
	Modified time.Time `json:"modified,omitzero"`
}

// About is the answer to GET.
type About struct {
	Exporter  string
	Version   string
	Contracts []int
}

// maxAnswer is for the answers that are not a bundle.
const maxAnswer = 64 << 10

// Exporter talks to an exporter. The context of a call is its only time limit.
type Exporter struct {
	address *url.URL
	client  *http.Client
}

// At returns the exporter at an address such as "http://films:8080". The error is for the
// user who has typed it.
func At(address string) (*Exporter, error) {
	u, err := url.Parse(address)
	if err != nil || u.Scheme != "http" && u.Scheme != "https" || u.Hostname() == "" || u.RawQuery != "" || u.Fragment != "" {
		return nil, errors.New("the address of an exporter looks like http://films:8080")
	}
	// The catalog has the address, and every tape has a copy of the catalog.
	if u.User != nil {
		return nil, errors.New("the address of an exporter cannot have a password in it")
	}
	return &Exporter{u, &http.Client{
		// Not the proxy of the environment: it does not know the names in a Docker network.
		Transport:     &http.Transport{DisableKeepAlives: true, MaxResponseHeaderBytes: maxAnswer},
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}}, nil
}

// About asks an exporter who it is, and fails if it does not know this contract.
func (e *Exporter) About(ctx context.Context) (About, error) {
	body, err := e.ask(ctx, http.MethodGet, "/", nil)
	if err != nil {
		return About{}, err
	}
	defer body.Close()
	text, err := io.ReadAll(io.LimitReader(body, maxAnswer))
	if err != nil {
		return About{}, unreachable(ctx, err)
	}
	o := parseObject(text)
	a := About{Exporter: o.text("exporter", maxLabel), Version: o.text("version", maxLabel)}
	if o.get("contracts", &a.Contracts, "a list of whole numbers"); a.Exporter == "" || a.Contracts == nil {
		o.wrong("exporter or contracts", "is missing")
	}
	if o.err != nil {
		return a, fmt.Errorf("something answers at this address, but it is not an exporter: %w", o.err)
	}
	if !slices.Contains(a.Contracts, Contract) {
		return a, fmt.Errorf("the exporter %s knows the contracts %v, and this tapeshelf only knows %d", a.Exporter, a.Contracts, Contract)
	}
	return a, nil
}

// Export asks for a bundle and reads it as ReadBundle does. Everything ends when the
// context does, also in the middle of the answer.
func (e *Exporter) Export(ctx context.Context, r Request, items iter.Seq[Item], limits Limits, to Handler) (Counts, error) {
	r.Contract = Contract
	if r.Folders == nil {
		r.Folders = []string{}
	}
	// In memory, so that the request has a Content-Length. Simple servers understand
	// nothing else, and there are thousands of items and not millions.
	var request bytes.Buffer
	out := json.NewEncoder(&request)
	out.SetEscapeHTML(false)
	err := out.Encode(r)
	for item := range items {
		err = errors.Join(err, out.Encode(item))
	}
	if err != nil {
		return Counts{}, err
	}
	body, err := e.ask(ctx, http.MethodPost, "/export", &request)
	if err != nil {
		return Counts{}, err
	}
	defer body.Close()
	return ReadBundle(ctx, body, limits, to)
}

// ask returns the body of an answer with the status 200.
func (e *Exporter) ask(ctx context.Context, method, path string, body io.Reader) (io.ReadCloser, error) {
	target := *e.address
	target.Path = strings.TrimSuffix(target.Path, "/") + path
	req, err := http.NewRequestWithContext(ctx, method, target.String(), body)
	if err != nil {
		return nil, err
	}
	req.Header.Set("User-Agent", "tapeshelf")
	// Without this, net/http would ask for gzip and unpack it, and a few bytes can become any
	// number of them.
	req.Header.Set("Accept-Encoding", "identity")
	if body != nil {
		req.Header.Set("Content-Type", "application/jsonl")
	}
	res, err := e.client.Do(req)
	if err != nil {
		return nil, unreachable(ctx, err)
	}
	if res.StatusCode != http.StatusOK {
		defer res.Body.Close()
		return nil, answered(res)
	}
	if encoding := res.Header.Get("Content-Encoding"); encoding != "" && encoding != "identity" {
		res.Body.Close()
		return nil, refused("it is compressed (Content-Encoding %s), and has to be sent without compression", quote(encoding))
	}
	return res.Body, nil
}

func unreachable(ctx context.Context, err error) error {
	if ctx.Err() != nil {
		return context.Cause(ctx)
	}
	var in *url.Error
	if errors.As(err, &in) {
		err = in.Err // without the address, which the user knows
	}
	return fmt.Errorf("the exporter does not answer: %w", err)
}

// answered explains an answer with another status. The text is from the exporter.
func answered(res *http.Response) error {
	status := strings.TrimSpace(fmt.Sprint(res.StatusCode, " ", http.StatusText(res.StatusCode)))
	if to := res.Header.Get("Location"); to != "" && res.StatusCode/100 == 3 {
		return fmt.Errorf("the exporter answered %s and has moved to %s; use that address", status, quote(to))
	}
	text, _ := io.ReadAll(io.LimitReader(res.Body, maxAnswer)) // what there is
	var why string
	if o := parseObject(text); o.err == nil {
		why = o.text("error", maxAnswer)
	}
	if len(why) > maxValue {
		why = strings.ToValidUTF8(why[:maxValue], "") + "…"
	}
	return fmt.Errorf("the exporter answered %s: %s", status, cmp.Or(why, "it does not say why"))
}
