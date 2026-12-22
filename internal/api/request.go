package api

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"

	"github.com/tapeshelf-org/tapeshelf/internal/fault"
	"github.com/tapeshelf-org/tapeshelf/internal/paging"
)

// readBody decodes the JSON object in the body into a struct. It refuses fields
// that the struct does not have. An empty body is the same as {}.
func readBody(r *http.Request, into any) error {
	body, err := io.ReadAll(r.Body)
	if err != nil {
		return err
	}
	if body = bytes.TrimSpace(body); len(body) == 0 {
		return nil
	}
	// null would be accepted otherwise.
	if body[0] != '{' {
		return fault.New(fault.BadRequest, "The body must be a JSON object.")
	}
	decoder := json.NewDecoder(bytes.NewReader(body))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(into); err != nil {
		return bodyError(err)
	}
	if _, err := decoder.Token(); err != io.EOF {
		return fault.New(fault.BadRequest, "The body must be a single JSON object.")
	}
	return nil
}

func bodyError(err error) error {
	if named, ok := errors.AsType[*fault.Error](err); ok {
		return named // from inField
	}
	if wrongType, ok := errors.AsType[*json.UnmarshalTypeError](err); ok {
		return isWrongType(wrongType.Field, wrongType)
	}
	// encoding/json has no type for this error.
	if quoted, ok := strings.CutPrefix(err.Error(), "json: unknown field "); ok {
		if name, unquoteErr := strconv.Unquote(quoted); unquoteErr == nil {
			return fault.Invalid(name, "is not a field of this request.")
		}
	}
	if _, ok := errors.AsType[*json.SyntaxError](err); ok || errors.Is(err, io.ErrUnexpectedEOF) {
		return fault.New(fault.BadRequest, "The body is not valid JSON.")
	}
	// From a type with its own decoder, such as time.Time.
	return fault.New(fault.BadRequest, "A value in the body does not have the expected form.")
}

func isWrongType(field string, err *json.UnmarshalTypeError) error {
	return fault.Invalid(field, "has the wrong type ("+err.Value+").")
}

// inField gives an error of a type with its own decoder the name of the field that has
// this type. Since Go 1.27, encoding/json does not add it.
func inField(name string, err error) error {
	wrongType, ok := errors.AsType[*json.UnmarshalTypeError](err)
	if !ok {
		return err
	}
	if wrongType.Field != "" {
		name += "." + wrongType.Field
	}
	return isWrongType(name, wrongType)
}

// checkQuery refuses parameters that would be ignored in a request that changes
// something, because ?dryrun=true would carry it out.
func checkQuery(r *http.Request) error {
	query, err := url.ParseQuery(r.URL.RawQuery)
	if err != nil {
		return fault.New(fault.BadRequest, "The parameters in the URL are not valid.")
	}
	if r.Method == http.MethodGet || r.Method == http.MethodHead {
		return nil
	}
	for name := range query {
		if name != "dry_run" {
			return fault.Invalid(name, "is not a parameter of this request.")
		}
	}
	return nil
}

// readPage reads ?limit= and ?cursor= for a list that comes in pages.
func readPage(r *http.Request) (paging.Request, error) {
	query := r.URL.Query()
	page := paging.Request{Limit: paging.DefaultLimit, Cursor: query.Get("cursor")}
	if query.Has("limit") {
		limit, err := strconv.Atoi(query.Get("limit"))
		if err != nil || limit < 1 || limit > paging.MaxLimit {
			return page, fault.Invalid("limit", "must be a whole number from 1 to "+strconv.Itoa(paging.MaxLimit)+".")
		}
		page.Limit = limit
	}
	return page, nil
}

// readBool reads a query parameter. One that is missing is false.
func readBool(r *http.Request, name string) (bool, error) {
	query := r.URL.Query()
	switch value := query.Get(name); {
	case value == "true":
		return true, nil
	case value == "false", !query.Has(name):
		return false, nil
	}
	return false, fault.Invalid(name, "must be true or false.")
}

// readID reads a number from the path, such as {id} in /api/v1/jobs/{id}. A
// resource whose id is not a number does not exist.
func readID(r *http.Request, name string) (int64, error) {
	id, err := strconv.ParseInt(r.PathValue(name), 10, 64)
	if err != nil {
		return 0, fault.New(fault.NotFound, "There is no %s.", r.URL.Path)
	}
	return id, nil
}
