// Command licences writes what the licences of others ask to come with the program. The image
// build runs it, with GOOS, GOARCH and CGO_ENABLED as for the program:
//
//	licences <version> <package> <folder>
//
// THIRD-PARTY.txt gets the texts of Go, of every Go module that the package is compiled from,
// and of the fonts and scripts that are embedded in it. SOURCE.txt says where the source of
// this version is. A module without a licence file is an error.
package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
)

func main() {
	if err := run(os.Args[1:]); err != nil {
		fmt.Fprintln(os.Stderr, "licences:", err)
		os.Exit(1)
	}
}

func run(args []string) error {
	if len(args) != 3 {
		return errors.New("usage: licences <version> <package> <folder>")
	}
	texts, err := thirdParty(args[1])
	if err != nil {
		return err
	}
	if err := os.MkdirAll(args[2], 0o755); err != nil {
		return err
	}
	if err := os.WriteFile(filepath.Join(args[2], "THIRD-PARTY.txt"), []byte(texts), 0o644); err != nil {
		return err
	}
	return os.WriteFile(filepath.Join(args[2], "SOURCE.txt"), []byte(strings.ReplaceAll(source, "VERSION", args[0])), 0o644)
}

const source = `This image has tapeshelf VERSION, which has the licence AGPL-3.0-only; see LICENSE.

Its source: https://github.com/tapeshelf-org/tapeshelf
"git checkout VERSION" gives exactly this version there. If the version ends in "-dirty" or
is empty, the image was built from files that are not there: ask whoever gave it to you.

Its go.mod names the Go modules that are compiled into it, and "go mod download" gets them.

The source of LTFS and of the Debian packages is published beside each released image, under
the tag of the image with "-sources" at the end:

    oras pull ghcr.io/tapeshelf-org/tapeshelf:VERSION-sources

oras is a free program, see https://oras.land. SOURCES.tsv in it lists every file. If you
built the image yourself, "make image-sources" collects the same.

The licences of others:
  THIRD-PARTY.txt                  what is compiled into tapeshelf
  /usr/local/share/doc/ltfs        LTFS
  /usr/share/doc/*/copyright       the packages of Debian
  /usr/share/common-licenses       the texts that those files name
`

// goPackage is what `go list` says about a package.
type goPackage struct {
	Dir        string
	Standard   bool
	EmbedFiles []string
	Module     *struct {
		Path, Version, Dir string
		Main               bool
	}
}

var (
	isLicence = regexp.MustCompile(`(?i)^(licen[cs]e|copying)`)
	// Files that belong to a licence. The licence of paho.golang only names edl-v10 and epl-v20.
	isLegal = regexp.MustCompile(`(?i)^(licen[cs]e|copying|copyright|notice|patents|authors|e[dp]l-v)`)
)

// The licence file of a fork may not name the author of the original.
var original = map[string]string{
	"github.com/nicholas-fedor/shoutrrr": "It is a fork of github.com/containrrr/shoutrrr, which has the same licence with the line:\n\nCopyright (c) 2019 Containrrr\n",
}

// thirdParty returns the texts for the program that the package makes.
func thirdParty(pkg string) (string, error) {
	env, err := goCommand("env", "GOROOT", "GOVERSION")
	if err != nil {
		return "", err
	}
	goroot, version, _ := strings.Cut(strings.TrimSpace(env), "\n")
	list, err := goCommand("list", "-deps", "-json=Dir,Standard,EmbedFiles,Module", pkg)
	if err != nil {
		return "", err
	}

	texts := map[string]string{} // by title
	add := func(owner, file, path string) error {
		text, err := os.ReadFile(path)
		texts[owner+": "+filepath.ToSlash(file)] = string(text)
		return err
	}
	// The standard library, also what it has from golang.org/x.
	for _, file := range []string{"LICENSE", "PATENTS"} {
		if err := add("Go "+version, file, filepath.Join(goroot, file)); err != nil {
			return "", err
		}
	}
	for d := json.NewDecoder(strings.NewReader(list)); ; {
		var p goPackage
		if err := d.Decode(&p); err == io.EOF {
			break
		} else if err != nil {
			return "", err
		}
		switch {
		case p.Standard:
		case p.Module.Main:
			for _, file := range p.EmbedFiles {
				if strings.Contains(file, "LICENSE") {
					if err := add("Embedded files", filepath.Base(file), filepath.Join(p.Dir, file)); err != nil {
						return "", err
					}
				}
			}
		default:
			if err := moduleTexts(p, add); err != nil {
				return "", err
			}
			if line, ok := original[p.Module.Path]; ok {
				texts[p.Module.Path+" "+p.Module.Version+": the original"] = line
			}
		}
	}

	titles := make([]string, 0, len(texts))
	for title := range texts {
		titles = append(titles, title)
	}
	slices.Sort(titles)
	var b strings.Builder
	b.WriteString("What others have written and what is compiled into tapeshelf, with the licence of each.\n")
	for _, title := range titles {
		fmt.Fprintf(&b, "\n%s\n%s\n\n%s\n", strings.Repeat("=", 80), title, strings.TrimSpace(texts[title]))
	}
	return b.String(), nil
}

// moduleTexts adds the files of a module that are in the folder of the package or above it.
// Those of its other folders belong to code that is not compiled.
func moduleTexts(p goPackage, add func(owner, file, path string) error) error {
	m := p.Module
	for dir := p.Dir; ; dir = filepath.Dir(dir) {
		files, err := os.ReadDir(dir)
		if err != nil {
			return err
		}
		licensed := false
		for _, f := range files {
			if f.IsDir() || !isLegal.MatchString(f.Name()) || strings.HasSuffix(f.Name(), ".go") {
				continue
			}
			licensed = licensed || isLicence.MatchString(f.Name())
			path := filepath.Join(dir, f.Name())
			file, err := filepath.Rel(m.Dir, path)
			if err != nil {
				return err
			}
			if err := add(m.Path+" "+m.Version, file, path); err != nil {
				return err
			}
		}
		if dir == m.Dir {
			if !licensed {
				return fmt.Errorf("the module %s %s has no licence file", m.Path, m.Version)
			}
			return nil
		}
	}
}

func goCommand(args ...string) (string, error) {
	cmd := exec.Command("go", args...)
	cmd.Stderr = os.Stderr
	out, err := cmd.Output()
	if err != nil {
		return "", fmt.Errorf("go %s: %w", args[0], err)
	}
	return string(out), nil
}
