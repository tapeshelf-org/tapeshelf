package api

import (
	"encoding/json"
	"net/http"
	"time"

	"github.com/mikolajmikolajczyk/tapeshelf/internal/idempotency"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/paging"
)

// response is the answer of a handler. Make one with a function from this file.
type response = idempotency.Answer

// ok answers with a resource.
func ok(body any) (*response, error) { return asJSON(http.StatusOK, body) }

// created answers with a new resource.
func created(body any) (*response, error) { return asJSON(http.StatusCreated, body) }

// createdOnce is created for a resource with a secret that is shown only now. The
// answer is not stored, so an Idempotency-Key cannot replay it.
func createdOnce(body any) (*response, error) {
	res, err := created(body)
	if err != nil {
		return nil, err
	}
	res.Secret = true
	return res, nil
}

// accepted answers with the job that does the work, or for work without a job with
// the resource that changes when it is done.
func accepted(body any) (*response, error) { return asJSON(http.StatusAccepted, body) }

// done answers without a body.
func done() (*response, error) { return &response{Status: http.StatusNoContent}, nil }

// file answers with something other than JSON, such as application/pdf.
func file(contentType string, content []byte) (*response, error) {
	return &response{Status: http.StatusOK, ContentType: contentType, Body: content}, nil
}

// okPage answers with one page of a long list.
func okPage[T, U any](page paging.Page[T], convert func(T) U) (*response, error) {
	body := struct {
		Items      []U     `json:"items"`
		NextCursor *string `json:"next_cursor"`
	}{Items: each(page.Items, convert)}
	if page.Next != "" {
		body.NextCursor = &page.Next
	}
	return ok(body)
}

// each converts the entries of a list. The result is never nil, because that
// would be null in JSON and not [].
func each[T, U any](list []T, convert func(T) U) []U {
	result := make([]U, 0, len(list))
	for _, entry := range list {
		result = append(result, convert(entry))
	}
	return result
}

// same is for each with a list that stays as it is.
func same[T any](v T) T { return v }

// utc converts a time that may be missing.
func utc(t *time.Time) *time.Time {
	if t == nil {
		return nil
	}
	u := t.UTC()
	return &u
}

func asJSON(status int, body any) (*response, error) {
	content, err := json.Marshal(body)
	if err != nil {
		return nil, err
	}
	return &response{Status: status, ContentType: "application/json", Body: content}, nil
}

func write(w http.ResponseWriter, res *response) {
	for name, value := range res.Header {
		w.Header().Set(name, value)
	}
	if res.ContentType != "" {
		w.Header().Set("Content-Type", res.ContentType)
	}
	if res.Replayed {
		w.Header().Set("Idempotency-Replayed", "true")
	}
	if res.Status == http.StatusUnauthorized {
		w.Header().Set("WWW-Authenticate", "Bearer")
	}
	w.WriteHeader(res.Status)
	w.Write(res.Body) // fails only when the client is gone
}
