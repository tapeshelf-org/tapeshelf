// Command imagesources collects the source of everything in a container image of tapeshelf:
//
//	go run ./tools/imagesources <image> <folder>
//
// It makes the folder, with an OCI artifact in it: the source of each Debian package in
// exactly the version of the image, of LTFS and of tapeshelf. "Passing on the image" in
// docs/dependencies.md says why. It fails if anything cannot be found. It never starts the
// image, so that may be for another processor, and it pushes nothing.
//
// Each source is a layer of its own, a tar file that is the same byte for byte in every run.
// So a registry that has the sources of an older release gets only what has changed.
package main

import (
	"archive/tar"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"os/signal"
	"regexp"
	"strings"
	"time"
)

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()
	if err := run(ctx, os.Args[1:], os.Stdout); err != nil {
		fmt.Fprintln(os.Stderr, "imagesources:", err)
		os.Exit(1)
	}
}

func run(ctx context.Context, args []string, out io.Writer) error {
	if len(args) != 2 {
		return errors.New("usage: imagesources <image> <folder>")
	}
	version, packages, err := inspect(ctx, args[0])
	if err != nil {
		return err
	}
	// git understands what `git describe` has printed, unless there were changes.
	commit, err := output(ctx, "", "git", "rev-parse", "--verify", "--end-of-options", version+"^{commit}")
	if err != nil {
		return fmt.Errorf("the image has the version %q, which is no commit here, so nobody could get its source: %w", version, err)
	}
	commit = strings.TrimSpace(commit)
	dockerfile, err := output(ctx, "", "git", "show", commit+":Dockerfile")
	if err != nil {
		return err
	}
	ltfs := ltfsSource.FindStringSubmatch(dockerfile)
	if ltfs == nil {
		return errors.New("the Dockerfile of that commit does not say which commit of LTFS it takes")
	}

	l, err := newLayout(args[1])
	if err != nil {
		return err
	}
	if err := l.add("tapeshelf_"+version+".tar", func(w io.Writer) error {
		return command(ctx, "", w, "git", "archive", "--format=tar", "--prefix=tapeshelf-"+version+"/", commit)
	}); err != nil {
		return err
	}
	// As the image build gets it, with the submodule.
	if err := l.add("ltfs_"+ltfs[2]+".tar", func(w io.Writer) error {
		r, pipe := io.Pipe()
		go func() {
			pipe.CloseWithError(command(ctx, "FROM scratch\nADD "+ltfs[1]+"#"+ltfs[2]+" /\n", pipe, "docker", "build", "--quiet", "--output=type=tar,dest=-", "-"))
		}()
		err := normalise(r, w)
		r.CloseWithError(err)
		return err
	}); err != nil {
		return fmt.Errorf("LTFS: %w", err)
	}
	d := debian{
		pools:    []string{"https://deb.debian.org/debian/pool/main", "https://deb.debian.org/debian-security/pool/updates/main"},
		snapshot: "https://snapshot.debian.org", wait: 5 * time.Second, out: out,
	}
	if err := d.collect(ctx, l, packages); err != nil {
		return err
	}
	size, err := l.finish(version+"-sources", commit)
	if err != nil {
		return err
	}
	fmt.Fprintf(out, "%s has the source of %d Debian packages, of LTFS and of tapeshelf %s: %d MB\n", args[1], len(packages), version, size/1e6)
	return nil
}

var ltfsSource = regexp.MustCompile(`(?m)^ADD (https://\S+/ltfs\.git)#([0-9a-f]{40}) `)

// inspect returns the version of tapeshelf in an image and the source packages of Debian.
func inspect(ctx context.Context, image string) (version string, packages []source, err error) {
	version, err = output(ctx, "", "docker", "image", "inspect", "--format", `{{index .Config.Labels "org.opencontainers.image.version"}}`, image)
	if err != nil {
		return "", nil, err
	}
	// Creates a container only to copy a file out of it.
	id, err := output(ctx, "", "docker", "create", "--pull=never", image)
	if err != nil {
		return "", nil, err
	}
	id = strings.TrimSpace(id)
	defer func() {
		_, rmErr := output(context.WithoutCancel(ctx), "", "docker", "rm", id)
		err = errors.Join(err, rmErr)
	}()
	archive, err := output(ctx, "", "docker", "cp", id+":/var/lib/dpkg/status", "-")
	if err != nil {
		return "", nil, err
	}
	r := tar.NewReader(strings.NewReader(archive))
	if _, err := r.Next(); err != nil {
		return "", nil, err
	}
	status, err := io.ReadAll(r)
	if err != nil {
		return "", nil, err
	}
	packages, err = sourcePackages(string(status))
	return strings.TrimSpace(version), packages, err
}

// normalise copies a tar archive without what differs from one run to the next.
func normalise(r io.Reader, w io.Writer) error {
	in, out := tar.NewReader(r), tar.NewWriter(w)
	for {
		h, err := in.Next()
		if err == io.EOF {
			return out.Close()
		}
		if err != nil {
			return err
		}
		if err := out.WriteHeader(&tar.Header{Typeflag: h.Typeflag, Name: h.Name, Linkname: h.Linkname, Mode: h.Mode, Size: h.Size}); err != nil {
			return err
		}
		if _, err := io.Copy(out, in); err != nil {
			return err
		}
	}
}

func output(ctx context.Context, stdin, name string, args ...string) (string, error) {
	var out strings.Builder
	err := command(ctx, stdin, &out, name, args...)
	return out.String(), err
}

func command(ctx context.Context, stdin string, out io.Writer, name string, args ...string) error {
	cmd := exec.CommandContext(ctx, name, args...)
	var problem strings.Builder
	cmd.Stdin, cmd.Stdout, cmd.Stderr = strings.NewReader(stdin), out, &problem
	if err := cmd.Run(); err != nil {
		return fmt.Errorf("%s %s: %w: %s", name, strings.Join(args[:min(2, len(args))], " "), err, strings.TrimSpace(problem.String()))
	}
	return nil
}
