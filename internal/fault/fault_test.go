package fault

import (
	"errors"
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"maps"
	"strings"
	"testing"
)

// A code without a status would make net/http panic.
func TestEveryCodeHasAStatus(t *testing.T) {
	file, err := parser.ParseFile(token.NewFileSet(), "fault.go", nil, 0)
	if err != nil {
		t.Fatal(err)
	}
	declared := 0
	ast.Inspect(file, func(n ast.Node) bool {
		spec, ok := n.(*ast.ValueSpec)
		if !ok || len(spec.Values) != 1 {
			return true
		}
		if value, ok := spec.Values[0].(*ast.BasicLit); ok {
			declared++
			if code := Code(strings.Trim(value.Value, `"`)); code.Status() < 400 {
				t.Errorf("%s has no status in statuses", code)
			}
		}
		return true
	})
	if declared != len(Codes()) || declared == 0 {
		t.Errorf("found %d constants for %d codes", declared, len(Codes()))
	}
}

func TestErrorKeepsTheCauseOutOfTheMessage(t *testing.T) {
	cause := errors.New("dial tcp 192.0.2.1:445: refused")
	err := New(SourceUnreachable, "%s cannot be read.", "/storage/photos")
	err.Cause = cause
	if want := "/storage/photos cannot be read."; err.Message != want {
		t.Errorf("Message = %q, want %q", err.Message, want)
	}
	if !errors.Is(fmt.Errorf("scan: %w", err), cause) || !strings.Contains(err.Error(), cause.Error()) {
		t.Errorf("the error %q does not lead to its cause", err)
	}
}

func TestInvalidNamesTheField(t *testing.T) {
	err := Invalid("copies", "must be 1, 2 or 3.")
	if err.Code != BadRequest || err.Message != "copies must be 1, 2 or 3." || !maps.Equal(err.Details, map[string]any{"field": "copies"}) {
		t.Errorf("Invalid = %+v", err)
	}
}

func TestCheckVersion(t *testing.T) {
	if err := CheckVersion(7, 7); err != nil {
		t.Errorf("the current version: %v, want nil", err)
	}
	for given, want := range map[int64]Code{0: BadRequest, 6: Conflict, 8: Conflict, -1: Conflict} {
		var err *Error
		if !errors.As(CheckVersion(7, given), &err) || err.Code != want {
			t.Errorf("version %d: %v, want the code %s", given, err, want)
		}
	}
	var err *Error
	if errors.As(CheckVersion(7, 6), &err); err.Details["version"] != int64(7) {
		t.Errorf("Details = %v, want the current version", err.Details)
	}
}
