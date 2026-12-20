package summaries

import (
	"net/url"
	"regexp"
	"strings"
	"testing"

	"github.com/mikolajmikolajczyk/tapeshelf/internal/catalog"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/web/routes"
)

// A link from Find and restore has a search, and the frame, its fragment and the menu with the
// tapes keep it.
func TestSearchOfTheFrame(t *testing.T) {
	long := strings.Repeat("ż", catalog.MaxSearch)
	for typed, want := range map[string]string{
		"tomb": "tomb", "  tomb   1998 ": "tomb 1998", "a&b=c#d+e?f%41": "a&b=c#d+e?f%41", "żółw „ala”": "żółw „ala”", "": "", " ": "", "a\xffb": "ab", long + "x": long,
	} {
		for _, argument := range []string{"retro-games", "retro-games?tape=T007"} {
			if arg := searching(argument, typed); searchIn(arg) != want || !strings.HasPrefix(arg, argument) {
				t.Errorf("%q with %q is %q, and has %q", argument, typed, arg, searchIn(arg))
			}
		}
		address := framed("/view/index.html", want)
		before, fragment, found := strings.Cut(address, "#q=")
		// The view reads it with decodeURIComponent, which leaves a plus as it is.
		if got, err := url.PathUnescape(fragment); err != nil || got != want || before != "/view/index.html" || found != (want != "") || strings.ContainsAny(fragment, "+&") {
			t.Errorf("the frame for %q has the address %s", want, address)
		}
	}

	frame := regexp.MustCompile(`<iframe[^>]* src="([^"#]*)(?:#q=([^"]*))?"`)
	for _, tape := range []string{"", "T007"} {
		a := everyday()
		address := routes.CollectionSummary("retro-games") + "?q=tomb+%26+raider"
		if tape != "" {
			address += "&tape=" + tape
		}
		body := get(a, address).Body.String()
		if m := frame.FindStringSubmatch(body); m == nil || m[2] != "tomb%20%26%20raider" {
			t.Errorf("%s: the frame is %q", address, m)
		}
		if !strings.Contains(body, `<input type="hidden" name="q" value="tomb &amp; raider"`) {
			t.Errorf("%s: another tape forgets the search", address)
		}
		if body := get(a, strings.Replace(address, "q=", "x=", 1)).Body.String(); frame.FindStringSubmatch(body)[2] != "" || strings.Contains(body, `name="q"`) {
			t.Errorf("%s: there is a search without one", address)
		}
	}
}
