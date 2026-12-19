package main

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
)

// systems are checked on every machine: the product runs on Linux, and it is
// also developed on macOS.
var systems = []string{"linux", "darwin"}

func gofmt(ctx context.Context, root string) (string, error) {
	files, err := listFiles(root, ".go", true)
	if err != nil || len(files) == 0 {
		return "", err
	}
	out, err := output(command(ctx, root, "gofmt", append([]string{"-l"}, files...)...))
	if out == "" || err != nil {
		return out, err
	}
	return "These files need gofmt -w:\n" + out, nil
}

// templFmt formats each template through standard input, because `templ fmt
// -fail` changes the files and does not name them.
func templFmt(ctx context.Context, root string) (string, error) {
	templ, err := pinnedTool(ctx, root, "templ")
	if err != nil {
		return "", err
	}
	files, err := listFiles(root, ".templ", false)
	if err != nil {
		return "", err
	}
	problems, errs := make([]string, len(files)), make([]error, len(files))
	var wg sync.WaitGroup
	for i, file := range files {
		wg.Go(func() {
			source, err := os.ReadFile(filepath.Join(root, file))
			if err != nil {
				errs[i] = err
				return
			}
			cmd := command(ctx, root, templ, "fmt")
			cmd.Stdin = bytes.NewReader(source)
			formatted, err := output(cmd)
			switch {
			case err != nil:
				problems[i] = fmt.Sprintf("%s: %s%v\n", file, formatted, err)
			case formatted != string(source):
				problems[i] = fmt.Sprintf("%s:%d: differs from what templ fmt writes\n", file, firstDifference(formatted, string(source)))
			}
		})
	}
	wg.Wait()
	found := strings.Join(problems, "")
	if found != "" {
		found += "To format all templates: go -C tools/templ tool templ fmt ../../internal/web\n"
	}
	return found, errors.Join(errs...)
}

// firstDifference returns the number of the first line that differs.
func firstDifference(a, b string) int {
	as, bs := strings.Split(a, "\n"), strings.Split(b, "\n")
	for i := range min(len(as), len(bs)) {
		if as[i] != bs[i] {
			return i + 1
		}
	}
	return min(len(as), len(bs))
}

func vet(ctx context.Context, root string) (string, error) {
	outs, errs := make([]string, len(systems)), make([]error, len(systems))
	var wg sync.WaitGroup
	for i, system := range systems {
		wg.Go(func() {
			cmd := command(ctx, root, "go", "vet", "./...")
			cmd.Env = append(cmd.Env, "GOOS="+system)
			outs[i], errs[i] = output(cmd)
		})
	}
	wg.Wait()
	var problems strings.Builder
	for i, out := range outs {
		// Most problems are the same on every system.
		if errs[i] != nil && !slices.Contains(outs[:i], out) {
			fmt.Fprintf(&problems, "with GOOS=%s:\n%s", systems[i], out)
		}
	}
	return problems.String(), errors.Join(errs...)
}

// staticcheck checks all systems in one run. So it knows that code is used if
// it is used on one of them.
func staticcheck(ctx context.Context, root string) (string, error) {
	tool, err := pinnedTool(ctx, root, "staticcheck")
	if err != nil {
		return "", err
	}
	cmd := command(ctx, root, tool, "-matrix", "./...")
	var matrix strings.Builder
	for _, system := range systems {
		fmt.Fprintf(&matrix, "%s: GOOS=%s\n", system, system)
	}
	cmd.Stdin = strings.NewReader(matrix.String())
	out, err := output(cmd)
	if err != nil {
		return out + "https://staticcheck.dev/docs/checks explains the codes in brackets.\n", err
	}
	return "", nil
}

// htmxCheck runs the upgrade check of htmx, which finds syntax of htmx 2. It is
// a Python script in the npm package. tools/htmx pins the package, so npm needs
// the network only when its version is neither installed nor in npm's cache.
func htmxCheck(required bool) func(context.Context, string) (string, error) {
	return func(ctx context.Context, root string) (string, error) {
		if err := installHTMX(ctx, root); err != nil {
			if required || ctx.Err() != nil {
				return "", err
			}
			return "", skipped(err.Error())
		}
		// Without --ext it reads no templates and reports success.
		cmd := command(ctx, root, filepath.Join("tools", "htmx", "node_modules", ".bin", "upgrade-check"),
			"--no-color", "--ext", ".templ", filepath.Join("internal", "web"))
		var stdout, stderr bytes.Buffer
		cmd.Stdout, cmd.Stderr = &stdout, &stderr
		err := cmd.Run()
		if err == nil || stdout.Len() > 0 {
			return stdout.String(), nil
		}
		return "", fmt.Errorf("%s%w", stderr.String(), err)
	}
}

func installHTMX(ctx context.Context, root string) error {
	// The tool calls Python only after it was installed, and reports a missing
	// one with the same exit code as a problem in a template.
	for _, tool := range []string{"npm", "node", "python3"} {
		if _, err := exec.LookPath(tool); err != nil {
			return fmt.Errorf("the htmx upgrade check needs %s, which is not installed; `make ci` fails without it", tool)
		}
	}
	dir := filepath.Join(root, "tools", "htmx")
	lock, err := os.ReadFile(filepath.Join(dir, "package-lock.json"))
	if err != nil {
		return err
	}
	// The copy says which lock file the installed packages belong to.
	installed := filepath.Join(dir, "node_modules", ".installed-lock.json")
	if have, err := os.ReadFile(installed); err == nil && bytes.Equal(have, lock) {
		return nil
	}
	out, err := output(command(ctx, dir, "npm", "ci", "--prefer-offline", "--ignore-scripts", "--no-audit", "--no-fund"))
	if err != nil {
		return fmt.Errorf("npm could not install the htmx upgrade check: %w\n%s", err, out)
	}
	return os.WriteFile(installed, lock, 0o644)
}

// pinnedTool builds the tool that the module tools/<name> pins, or takes it from
// the build cache, and returns the path of the program.
func pinnedTool(ctx context.Context, root, name string) (string, error) {
	cmd := command(ctx, root, "go", "-C", "tools/"+name, "tool", "-n", name)
	cmd.Env = append(cmd.Env, "CGO_ENABLED=0")
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	path, err := cmd.Output()
	if err != nil {
		return "", fmt.Errorf("cannot build %s: %w\n%s", name, err, stderr.String())
	}
	return strings.TrimSpace(string(path)), nil
}

func command(ctx context.Context, dir, name string, args ...string) *exec.Cmd {
	cmd := exec.CommandContext(ctx, name, args...)
	cmd.Dir = dir
	cmd.Env = os.Environ()
	return cmd
}

// output runs a command and returns everything that it printed.
func output(cmd *exec.Cmd) (string, error) {
	out, err := cmd.CombinedOutput()
	if err != nil {
		err = fmt.Errorf("%s: %w", filepath.Base(cmd.Path), err)
	}
	return string(out), err
}

// listFiles returns the files under root with the extension ext, relative to
// root and with slashes. Hidden directories hold other checkouts, and
// node_modules holds the code of others.
func listFiles(root, ext string, testdata bool) ([]string, error) {
	var files []string
	err := filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			name := d.Name()
			if path != root && (strings.HasPrefix(name, ".") || name == "node_modules" || name == "testdata" && !testdata) {
				return filepath.SkipDir
			}
			return nil
		}
		if filepath.Ext(path) != ext {
			return nil
		}
		rel, err := filepath.Rel(root, path)
		files = append(files, filepath.ToSlash(rel))
		return err
	})
	return files, err
}
