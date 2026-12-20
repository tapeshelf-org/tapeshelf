package format

import "testing"

func TestPath(t *testing.T) {
	for name, want := range map[string]string{
		"/storage/Wakacje żółć <b>'\"": "/storage/Wakacje żółć <b>'\"",
		"two\nlines\r\t":               "two␊lines␍␉",
		"latin1-\xe9.txt":              "latin1-\uFFFD.txt",
		"photo\u202Egpj.exe\u2069":     "photo\uFFFDgpj.exe\uFFFD",
		"תמונה.jpg":                    "תמונה.jpg",
		"\x7f\u0085":                   "\uFFFD\uFFFD",
	} {
		if got := Path(name); got != want {
			t.Errorf("Path(%q) = %q, want %q", name, got, want)
		}
	}
}
