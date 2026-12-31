package copy

import (
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"reflect"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"

	"go.yaml.in/yaml/v4"
)

// composeExamples returns every constant of compose.go, so that none can be forgotten.
func composeExamples(t *testing.T) map[string]string {
	t.Helper()
	file, err := parser.ParseFile(token.NewFileSet(), "compose.go", nil, 0)
	if err != nil {
		t.Fatal(err)
	}
	all := map[string]string{}
	ast.Inspect(file, func(n ast.Node) bool {
		if spec, ok := n.(*ast.ValueSpec); ok {
			text, err := strconv.Unquote(spec.Values[0].(*ast.BasicLit).Value)
			if err != nil {
				t.Fatal(err)
			}
			all[spec.Names[0].Name] = text
		}
		return true
	})
	return all
}

func readFile(t *testing.T, path string) string {
	t.Helper()
	content, err := os.ReadFile("../../../" + path)
	if err != nil {
		t.Fatal(err)
	}
	return string(content)
}

// TestComposeExamples compares what the pages show with docs/install.md, word for word,
// and with compose.yml, which has other comments.
func TestComposeExamples(t *testing.T) {
	parse := func(text string) (service map[string]any) {
		t.Helper()
		var file struct{ Services map[string]map[string]any }
		if err := yaml.Unmarshal([]byte(text), &file); err != nil {
			t.Fatal(err)
		}
		return file.Services["tapeshelf"]
	}
	install, compose := readFile(t, "docs/install.md"), readFile(t, "compose.yml")
	// With every variable that is only a comment there.
	everything := parse(regexp.MustCompile(`(?m)^( +)# (TAPESHELF_[A-Z0-9_]+: )`).ReplaceAllString(compose, "$1$2"))

	examples := composeExamples(t)
	if len(examples) < 4 {
		t.Fatalf("found only %d examples", len(examples))
	}
	for name, text := range examples {
		if !strings.Contains(install, "\n```yaml\n"+text+"\n```\n") {
			t.Errorf("docs/install.md does not have %s as it is in compose.go", name)
		}
		if name == "SetupCompose" {
			continue
		}
		// A part has the indentation of the file, so it can be pasted into it.
		part := parse("services:\n  tapeshelf:\n" + text)
		if len(part) == 0 {
			t.Errorf("%s is not a part of a service", name)
		}
		if err := within(part, everything); err != nil {
			t.Errorf("%s: compose.yml has other lines: %v", name, err)
		}
	}

	// The whole example works as it is, so it has everything from compose.yml, except the
	// folders for the backup and for restored files, which must exist before.
	want := parse(compose)
	want["volumes"] = slices.DeleteFunc(want["volumes"].([]any), func(v any) bool {
		return strings.Contains(v.(string), "backup") || strings.Contains(v.(string), "restore")
	})
	if got := parse(SetupCompose); !reflect.DeepEqual(got, want) {
		t.Errorf("the page shows\n%v\nand compose.yml has\n%v", got, want)
	}
	// The page about the buffer names one line of it.
	if line := BufferMount("/staging"); !strings.Contains(SetupCompose, "\n"+line+"\n") {
		t.Errorf("the example does not have the line %q", line)
	}
	if got := parse("services:\n  tapeshelf:\n" + DrivesCompose)["device_cgroup_rules"]; !reflect.DeepEqual(got, want["device_cgroup_rules"]) {
		t.Errorf("the rules for devices are %v, and compose.yml has %v", got, want["device_cgroup_rules"])
	}
}

// TestOneVersionOfTheImage compares every place that names the published image, so that a new
// version is written into all of them. In docs/install.md, what the commands print has it too.
func TestOneVersionOfTheImage(t *testing.T) {
	published := regexp.MustCompile(`ghcr\.io/tapeshelf-org/tapeshelf:([\w.-]+)`)
	version := regexp.MustCompile(`\bv\d+\.\d+\.\d+(?:-rc\d+)?\b`)
	want := version.FindString(readFile(t, "compose.yml"))
	if want == "" {
		t.Fatal("compose.yml names no version of the image")
	}
	for _, file := range []string{"compose.yml", "compose.agent.yml", "internal/web/copy/compose.go", "docs/install.md"} {
		text := readFile(t, file)
		found := published.FindAllStringSubmatch(text, -1)
		if len(found) == 0 {
			t.Errorf("%s does not name the published image", file)
		}
		for _, m := range found {
			if m[1] != want {
				t.Errorf("%s has %s, and compose.yml has the version %s", file, m[0], want)
			}
		}
		for _, other := range version.FindAllString(text, -1) {
			if other != want {
				t.Errorf("%s has the version %s, and compose.yml has %s", file, other, want)
			}
		}
	}
}

// TestTokenOfAComputer compares how the pages store the token of a drive agent with docs/install.md.
func TestTokenOfAComputer(t *testing.T) {
	if !strings.Contains(readFile(t, "docs/install.md"), "\n```bash\n"+ElsewhereTokenFile+" ") {
		t.Error("docs/install.md does not have ElsewhereTokenFile as it is on the page")
	}
}

// within says what of part is missing in whole. A list may have more there.
func within(part, whole any) error {
	switch part := part.(type) {
	case map[string]any:
		other, _ := whole.(map[string]any)
		for key, value := range part {
			if err := within(value, other[key]); err != nil {
				return fmt.Errorf("%s: %w", key, err)
			}
		}
	case []any:
		other, _ := whole.([]any)
		for _, value := range part {
			if !slices.Contains(other, value) {
				return fmt.Errorf("no %v", value)
			}
		}
	default:
		if part != whole {
			return fmt.Errorf("%v and not %v", part, whole)
		}
	}
	return nil
}
