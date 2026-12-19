package golden

import (
	"errors"
	"fmt"
	"io"
	"regexp"
	"strings"

	"golang.org/x/net/html"
)

// space stands for white space in the HTML. The line breaks and the indentation
// in a golden file are not in the HTML.
const space = "&#32;"

var blanks = regexp.MustCompile(`[ \t\r\n\f]+`)

var voidElements = map[string]bool{
	"area": true, "base": true, "br": true, "col": true, "embed": true, "hr": true, "img": true,
	"input": true, "link": true, "meta": true, "source": true, "track": true, "wbr": true,
}

// White space matters in these, so their content stays as it is.
var verbatim = map[string]bool{"pre": true, "textarea": true, "script": true, "style": true}

type token struct {
	kind html.TokenType
	tag  string
	raw  string
}

// pretty puts each element on its own line, and an element without children on
// one. It changes nothing but white space between elements and fails on tags
// that do not match.
func pretty(source string) (string, error) {
	tokens, err := tokenize(source)
	if err != nil {
		return "", err
	}
	var out strings.Builder
	var open []string
	line := func(s string) { out.WriteString(strings.Repeat("  ", len(open)) + s + "\n") }
	for i := 0; i < len(tokens); i++ {
		switch t := tokens[i]; t.kind {
		case html.StartTagToken:
			if end := endOfSimple(tokens, i); end > i {
				var s strings.Builder
				for _, part := range tokens[i : end+1] {
					s.WriteString(part.raw)
				}
				line(s.String())
				i = end
				continue
			}
			line(t.raw)
			if !voidElements[t.tag] {
				open = append(open, t.tag)
			}
		case html.EndTagToken:
			if len(open) == 0 || open[len(open)-1] != t.tag {
				return "", fmt.Errorf("the HTML has %s, but the open elements are %v", t.raw, open)
			}
			open = open[:len(open)-1]
			line(t.raw)
		default:
			line(t.raw)
		}
	}
	if len(open) > 0 {
		return "", fmt.Errorf("the HTML does not close %v", open)
	}
	return out.String(), nil
}

// endOfSimple returns the index of the end tag when the element that starts at i
// has no child elements, and i otherwise.
func endOfSimple(tokens []token, i int) int {
	if voidElements[tokens[i].tag] {
		return i
	}
	for j := i + 1; j < len(tokens); j++ {
		switch t := tokens[j]; {
		case t.kind == html.EndTagToken && t.tag == tokens[i].tag:
			return j
		case t.kind == html.TextToken:
		default:
			// In verbatim elements, everything up to the end tag belongs together.
			if !verbatim[tokens[i].tag] {
				return i
			}
		}
	}
	return i
}

func tokenize(source string) ([]token, error) {
	z := html.NewTokenizer(strings.NewReader(source))
	var tokens []token
	inVerbatim := ""
	for {
		kind := z.Next()
		if kind == html.ErrorToken {
			if errors.Is(z.Err(), io.EOF) {
				return tokens, nil
			}
			return nil, z.Err()
		}
		t := token{kind: kind, raw: string(z.Raw())}
		if kind == html.StartTagToken || kind == html.EndTagToken {
			name, _ := z.TagName()
			t.tag = string(name)
		}
		switch {
		case kind == html.StartTagToken && inVerbatim == "" && verbatim[t.tag]:
			inVerbatim = t.tag
		case kind == html.EndTagToken && inVerbatim == t.tag:
			inVerbatim = ""
		case kind == html.TextToken && inVerbatim == "":
			t.raw = blanks.ReplaceAllString(t.raw, " ")
			if inner, ok := strings.CutPrefix(t.raw, " "); ok {
				t.raw = space + inner
			}
			if inner, ok := strings.CutSuffix(t.raw, " "); ok {
				t.raw = inner + space
			}
			// White space between two tags goes to the end of the line before.
			if n := len(tokens); t.raw == space && n > 0 && tokens[n-1].kind != html.StartTagToken {
				tokens[n-1].raw += space
				continue
			}
		}
		tokens = append(tokens, t)
	}
}
