package main

import (
	"archive/tar"
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
)

// source is a source package of Debian.
type source struct{ name, version string }

// fileVersion is the version in the names of its files, which have no epoch.
func (s source) fileVersion() string {
	if _, after, ok := strings.Cut(s.version, ":"); ok {
		return after
	}
	return s.version
}

var (
	validSource = regexp.MustCompile(`^[a-z0-9][a-z0-9+.-]*$`)
	validName   = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9+.~_:-]*$`) // of a file, or a version
	builtUsing  = regexp.MustCompile(`(\S+) \(= (\S+)\)`)
)

// fields reads a paragraph of Debian's files. The further lines of a field stay lines.
func fields(paragraph string) map[string]string {
	all, last := map[string]string{}, ""
	for line := range strings.Lines(paragraph) {
		line = strings.TrimRight(line, "\r\n")
		if name, value, ok := strings.Cut(line, ":"); ok && !strings.HasPrefix(line, " ") {
			last = name
			all[last] = strings.TrimSpace(value)
		} else if strings.HasPrefix(line, " ") && last != "" {
			all[last] += "\n" + line[1:]
		}
	}
	return all
}

// sourcePackages reads the list of installed packages, /var/lib/dpkg/status. Built-Using
// names what a package contains of others, whose licence asks for the source.
func sourcePackages(status string) ([]source, error) {
	var all []source
	for paragraph := range strings.SplitSeq(status, "\n\n") {
		f := fields(paragraph)
		if f["Package"] == "" || strings.HasSuffix(f["Status"], " config-files") {
			continue
		}
		s := source{f["Package"], f["Version"]}
		if f["Source"] != "" {
			name, version, _ := strings.Cut(f["Source"], " ")
			s = source{name, cmp.Or(strings.Trim(version, "()"), s.version)}
		}
		all = append(all, s)
		for _, m := range builtUsing.FindAllStringSubmatch(f["Built-Using"]+", "+f["Static-Built-Using"], -1) {
			all = append(all, source{m[1], m[2]})
		}
	}
	if len(all) == 0 {
		return nil, errors.New("the image has no Debian packages")
	}
	for _, s := range all {
		if !validSource.MatchString(s.name) || !validName.MatchString(s.version) {
			return nil, fmt.Errorf("the source package %q has the version %q", s.name, s.version)
		}
	}
	slices.SortFunc(all, func(a, b source) int {
		return cmp.Or(strings.Compare(a.name, b.name), strings.Compare(a.version, b.version))
	})
	return slices.Compact(all), nil
}

// debian gets source packages from the servers of Debian, one file after the other.
type debian struct {
	pools    []string // the mirrors, which have only current versions
	snapshot string   // https://snapshot.debian.org, which has all, but is slow
	wait     time.Duration
	out      io.Writer
}

// file is a file of a source package, as the .dsc describes it.
type file struct {
	name, sha256 string
	size         int64
}

// collect adds a layer for each package. Only one package at a time is on the disk twice.
func (d debian) collect(ctx context.Context, l *layout, packages []source) error {
	for i, s := range packages {
		fmt.Fprintf(d.out, "%d/%d %s %s\n", i+1, len(packages), s.name, s.version)
		if err := d.add(ctx, l, s); err != nil {
			return fmt.Errorf("the source of %s %s: %w", s.name, s.version, err)
		}
	}
	return nil
}

func (d debian) add(ctx context.Context, l *layout, s source) error {
	dir, err := os.MkdirTemp(l.dir, "download-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(dir)

	base := s.name + "_" + s.fileVersion()
	var files []file
	if err := d.download(ctx, s, dir, base+".dsc", func(f file, content string) (err error) {
		if files, err = readDSC(content, s); err != nil {
			return err
		}
		files = append(files, f)
		return nil
	}); err != nil {
		return err
	}
	slices.SortFunc(files, func(a, b file) int { return strings.Compare(a.name, b.name) })
	for _, want := range files {
		if want.name == base+".dsc" {
			continue
		}
		if err := d.download(ctx, s, dir, want.name, func(got file, _ string) error {
			if got != want {
				return fmt.Errorf("it has %d bytes and the SHA-256 %s, but the .dsc says %d and %s", got.size, got.sha256, want.size, want.sha256)
			}
			return nil
		}); err != nil {
			return err
		}
	}

	return l.add(base+".tar", func(w io.Writer) error {
		archive := tar.NewWriter(w)
		for _, f := range files {
			l.list = append(l.list, strings.Join([]string{base + ".tar", s.name, s.version, f.name, strconv.FormatInt(f.size, 10), f.sha256}, "\t"))
			if err := archive.WriteHeader(&tar.Header{Name: f.name, Mode: 0o644, Size: f.size}); err != nil {
				return err
			}
			r, err := os.Open(filepath.Join(dir, f.name))
			if err != nil {
				return err
			}
			_, err = io.Copy(archive, r)
			if err := errors.Join(err, r.Close()); err != nil {
				return err
			}
		}
		return archive.Close()
	})
}

// readDSC returns the files that a .dsc names, if it is that of the package.
func readDSC(text string, s source) ([]file, error) {
	text, _, _ = strings.Cut(text, "-----BEGIN PGP SIGNATURE")
	f := fields(text)
	if f["Source"] != s.name || f["Version"] != s.version {
		return nil, fmt.Errorf("the .dsc is that of %q %q", f["Source"], f["Version"])
	}
	var files []file
	for line := range strings.SplitSeq(strings.TrimSpace(f["Checksums-Sha256"]), "\n") {
		part := strings.Fields(line)
		if len(part) != 3 || !validName.MatchString(part[2]) {
			return nil, fmt.Errorf("the .dsc has the line %q", line)
		}
		size, err := strconv.ParseInt(part[1], 10, 64)
		if err != nil {
			return nil, err
		}
		files = append(files, file{part[2], part[0], size})
	}
	return files, nil
}

// download gets a file of a package from the first server that has it as check wants it. The
// second argument of check is the content of a .dsc.
func (d debian) download(ctx context.Context, s source, dir, name string, check func(file, string) error) error {
	letter := s.name[:1]
	if strings.HasPrefix(s.name, "lib") {
		letter = s.name[:min(4, len(s.name))]
	}
	var problems []error
	for _, pool := range d.pools {
		err := d.save(ctx, pool+"/"+path.Join(letter, s.name, url.PathEscape(name)), filepath.Join(dir, name), check)
		if err == nil {
			return nil
		}
		problems = append(problems, err)
	}
	address, err := d.inSnapshot(ctx, s, name)
	if err == nil {
		fmt.Fprintf(d.out, "  %s is only in the archive of old versions\n", name)
		err = d.save(ctx, address, filepath.Join(dir, name), check)
	}
	if err == nil {
		return nil
	}
	return errors.Join(append(problems, err)...)
}

func (d debian) save(ctx context.Context, address, to string, check func(file, string) error) error {
	got := file{name: filepath.Base(to)}
	if err := d.get(ctx, address, func(body io.Reader) error {
		f, err := os.Create(to)
		if err != nil {
			return err
		}
		hash := sha256.New()
		got.size, err = io.Copy(io.MultiWriter(f, hash), body)
		got.sha256 = hex.EncodeToString(hash.Sum(nil))
		return errors.Join(err, f.Close())
	}); err != nil {
		return err
	}
	var content []byte
	if strings.HasSuffix(to, ".dsc") {
		var err error
		if content, err = os.ReadFile(to); err != nil {
			return err
		}
	}
	if err := check(got, string(content)); err != nil {
		return fmt.Errorf("%s: %w", address, err)
	}
	return nil
}

// inSnapshot returns the address of a file in the archive of all versions.
func (d debian) inSnapshot(ctx context.Context, s source, name string) (string, error) {
	var answer struct {
		FileInfo map[string][]struct{ Name string } // by SHA-1
	}
	address := d.snapshot + "/mr/package/" + url.PathEscape(s.name) + "/" + url.PathEscape(s.version) + "/srcfiles?fileinfo=1"
	if err := d.get(ctx, address, func(body io.Reader) error { return json.NewDecoder(body).Decode(&answer) }); err != nil {
		return "", err
	}
	for hash, files := range answer.FileInfo {
		for _, f := range files {
			if f.Name == name {
				return d.snapshot + "/file/" + url.PathEscape(hash), nil
			}
		}
	}
	return "", fmt.Errorf("%s has no %s", d.snapshot, name)
}

// final is an error that another try would not change.
type final struct{ error }

// get reads an address. It tries again, and waits longer each time, when the server or the
// network has a problem.
func (d debian) get(ctx context.Context, address string, read func(io.Reader) error) error {
	const tries = 5
	for try := 1; ; try++ {
		err := getOnce(ctx, address, read)
		if err == nil || try == tries || errors.As(err, new(final)) {
			return err
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(d.wait << (try - 1)):
		}
	}
}

func getOnce(ctx context.Context, address string, read func(io.Reader) error) error {
	ctx, cancel := context.WithTimeout(ctx, 15*time.Minute)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, address, nil)
	if err != nil {
		return final{err}
	}
	req.Header.Set("User-Agent", "tapeshelf-image-sources")
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		return err
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		err := fmt.Errorf("%s: %s", address, res.Status)
		if res.StatusCode < 500 && res.StatusCode != http.StatusTooManyRequests {
			return final{err}
		}
		return err
	}
	return read(res.Body)
}
