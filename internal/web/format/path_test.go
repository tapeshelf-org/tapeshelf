package format

import "testing"

func TestPath(t *testing.T) {
	for name, want := range map[string]string{
		"/storage/Wakacje żółć <b>'\"":     "/storage/Wakacje żółć <b>'\"",
		"two\nlines\r\t":                   "two␊lines␍␉",
		"latin1-\xe9.txt":                  "latin1-\uFFFD.txt",
		"photo\u202Egpj.exe\u2069":         "photo\uFFFDgpj.exe\uFFFD",
		"תמונה.jpg":                        "תמונה.jpg",
		"\uf021design/what\uf025/a\uf022b": "*design/what?/a:b", // as macOS writes them over SMB
		"why\uf03f\uf00a":                  "why?␊",
		"\uf8ff\ue000":                     "\uFFFD\uFFFD",
		"👩\u200d💻 e\u0301":                 "👩\u200d💻 e\u0301",
		"\x7f\u0085":                       "\uFFFD\uFFFD",
	} {
		if got := Path(name); got != want {
			t.Errorf("Path(%q) = %q, want %q", name, got, want)
		}
	}
}

func TestFolder(t *testing.T) {
	for _, tt := range []struct{ storage, folder, want string }{
		{"/storage", "/storage/cloud", "cloud"},
		{"/storage", "/storage/home/shared", "home/shared"},
		{"/storage", "/storage/home/mikolaj/Downloads", "Downloads"},
		{"/storage/", "/storage/home/shared", "home/shared"},
		{"/storage", "/storagex/home", "home"}, // not inside
		{"", "/storage/home/shared", "shared"},
		{"/storage", "/storage/a\nb/c", "a␊b/c"},
	} {
		if got := Folder(tt.storage, tt.folder); got != tt.want {
			t.Errorf("Folder(%q, %q) = %q, want %q", tt.storage, tt.folder, got, tt.want)
		}
	}
}
