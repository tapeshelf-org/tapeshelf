//go:build image

// Package image builds the production image and runs it with the settings of
// compose.yml and compose.agent.yml. It needs Docker with Compose, and no tape drive.
// TAPESHELF_TEST_IMAGE names an image to test instead of building one; the job `image`
// of .github/workflows/ci.yml tests what it pushes that way.
package image

import (
	"context"
	"debug/buildinfo"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"
)

const root = "../.."

// docker runs a command in the repository and returns its output.
func docker(t *testing.T, args ...string) string {
	t.Helper()
	return output(t, "docker", args...)
}

// output returns what a command prints that must not fail.
func output(t *testing.T, name string, args ...string) string {
	t.Helper()
	out, err := execute(name, args...)
	if err != nil {
		t.Fatalf("%s %s: %v\n%s", name, strings.Join(args, " "), err, out)
	}
	return out
}

func execute(name string, args ...string) (string, error) {
	cmd := exec.Command(name, args...)
	cmd.Dir = root
	out, err := cmd.CombinedOutput()
	return strings.TrimSpace(string(out)), err
}

// installation is a running container with the settings of compose.yml.
type installation struct {
	t       *testing.T
	compose []string // the start of every Compose command line
}

func (i installation) run(args ...string) string {
	i.t.Helper()
	return docker(i.t, append(i.compose, args...)...)
}

// shell runs a script in the container and fails the test when it fails.
func (i installation) shell(script string) string {
	i.t.Helper()
	return i.run("exec", "-T", "tapeshelf", "sh", "-euc", script)
}

func (i installation) container() string {
	i.t.Helper()
	return i.run("ps", "--all", "--quiet", "tapeshelf")
}

// install builds the image, unless there is one to test, and starts it.
func install(t *testing.T) installation {
	// One name per checkout, so that two of them do not disturb each other and a
	// run cleans up after one that was killed.
	checkout, err := filepath.Abs(root)
	if err != nil {
		t.Fatal(err)
	}
	name := "tapeshelf-image-test-" + regexp.MustCompile(`[^a-z0-9]+`).ReplaceAllString(strings.ToLower(filepath.Base(checkout)), "-")

	image := os.Getenv("TAPESHELF_TEST_IMAGE")
	if image == "" {
		image = name
		start := time.Now()
		if out, err := execute("make", "image", "IMAGE="+name, "PLATFORM=linux/amd64"); err != nil {
			t.Fatalf("make image: %v\n%s", err, out)
		}
		t.Logf("the build took %s", time.Since(start).Round(time.Second))
	}

	i := installation{t, []string{"compose", "--project-name", name, "--file", composeFile(t, image)}}
	i.run("down", "--volumes")
	t.Cleanup(func() {
		i.run("down", "--volumes")
		if image == name {
			docker(t, "image", "rm", name)
		}
	})
	if out, err := execute("docker", append(i.compose, "up", "--detach", "--wait", "--wait-timeout", "120")...); err != nil {
		t.Fatalf("the container did not become healthy: %v\n%s\n%s", err, out, i.run("logs"))
	}
	return i
}

// composeFile returns a copy of compose.yml for this machine: with the image
// under test, any free port, and an empty volume for every folder of the NAS.
// Everything else stays, because the test is about those settings too.
func composeFile(t *testing.T, image string) string {
	return changed(t, "compose.yml", "tapeshelf", image, func(_, service map[string]any) {
		service["ports"] = []string{"127.0.0.1::8420"}
	})
}

// changed returns a copy of a compose file of the repository, with the image under test,
// an empty volume for every folder of the host, and what change does.
func changed(t *testing.T, file, name, image string, change func(project, service map[string]any)) string {
	t.Helper()
	var project map[string]any
	config := docker(t, "compose", "--file", file, "config", "--format", "json")
	if err := json.Unmarshal([]byte(config), &project); err != nil {
		t.Fatalf("docker compose config: %v\n%s", err, config)
	}
	delete(project, "name")
	service := project["services"].(map[string]any)[name].(map[string]any)
	service["image"] = image
	service["platform"] = "linux/amd64"
	service["pull_policy"] = "never"
	var volumes []any
	// Each has a name, because Docker 28 refuses a read-only volume without one.
	named := map[string]any{}
	for i, v := range service["volumes"].([]any) {
		volume := v.(map[string]any)
		if volume["source"] != "/dev" {
			source := fmt.Sprintf("folder-%d", i)
			named[source] = map[string]any{}
			volume = map[string]any{"type": "volume", "source": source, "target": volume["target"], "read_only": volume["read_only"] == true}
		}
		volumes = append(volumes, volume)
	}
	service["volumes"] = volumes
	project["volumes"] = named
	change(project, service)

	content, err := json.Marshal(project)
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "compose.json")
	if err := os.WriteFile(path, content, 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestImage(t *testing.T) {
	i := install(t)

	t.Run("tools", func(t *testing.T) {
		i := installation{t, i.compose}
		for command, want := range map[string]string{
			"ltfs --version":               "LTFS version 2.4.9.0",
			"mkltfs --version":             "mkltfs version 2.4.9.0",
			"ltfsck --version":             "ltfsck version 2.4.9.0",
			"exiftool -ver":                "13.",
			"vipsthumbnail --vips-version": "libvips 8.",
			"ffmpeg -version":              "ffmpeg version 7.",
			"tapeshelf version":            "LTFS 2.4.9.0",
			// Loads the plugin for real drives and looks for them in /dev.
			"ltfs -o device_list": "Tape Device list",
		} {
			if got := i.shell(command + " 2>&1"); !strings.Contains(got, want) {
				t.Errorf("%s printed %q, want %q in it", command, got, want)
			}
		}
	})

	t.Run("no build tools", func(t *testing.T) {
		i := installation{t, i.compose}
		found := i.shell("for c in cc gcc g++ c++ cpp clang as ld make cmake go rustc node npm; do command -v $c || true; done")
		if found != "" {
			t.Errorf("the image contains:\n%s", found)
		}
		packages := i.shell("dpkg-query --show --showformat '${Package}\\n'")
		toolchain := regexp.MustCompile(`(?m)^(gcc(-\d+)?|g\+\+.*|cpp.*|clang.*|binutils.*|make|npm|nodejs|golang.*|.*-dev)$`)
		if found := toolchain.FindAllString(packages, -1); found != nil {
			t.Errorf("the image contains the packages %q", found)
		}
	})

	t.Run("licences of LTFS", func(t *testing.T) {
		installation{t, i.compose}.shell("cd /usr/local/share/doc/ltfs && grep -q 'IBM Corp' LICENSE && test -s NOTICES && test -s LICENSE.uthash")
	})

	t.Run("licences of the program", func(t *testing.T) {
		i := installation{t, i.compose}
		binary := filepath.Join(t.TempDir(), "tapeshelf")
		i.run("cp", "tapeshelf:/usr/local/bin/tapeshelf", binary)
		info, err := buildinfo.ReadFile(binary)
		if err != nil {
			t.Fatal(err)
		}
		texts := i.shell("cat /usr/local/share/doc/tapeshelf/THIRD-PARTY.txt")
		want := []string{"Go " + info.GoVersion + ": "}
		for _, m := range info.Deps {
			want = append(want, m.Path+" "+m.Version+": ")
		}
		for _, title := range want {
			if !strings.Contains(texts, "\n"+title) {
				t.Errorf("there is no licence of %s", title)
			}
		}
		i.shell("cd /usr/local/share/doc/tapeshelf && grep -q 'GNU AFFERO' LICENSE && grep -qF \"tapeshelf $(tapeshelf version | sed -n '1s/tapeshelf //p'),\" SOURCE.txt")
	})

	t.Run("server", func(t *testing.T) {
		i := installation{t, i.compose}
		address := "http://" + i.run("port", "tapeshelf", "8420")
		if got := get(t, address+"/healthz"); got != `{"ok":true}` {
			t.Errorf("/healthz = %s", got)
		}
		var versions struct {
			Version     string `json:"version"`
			LTFSVersion string `json:"ltfs_version"`
		}
		body := get(t, address+"/api/v1/version")
		if err := json.Unmarshal([]byte(body), &versions); err != nil {
			t.Fatalf("%v: %s", err, body)
		}
		if versions.LTFSVersion != "2.4.9.0" {
			t.Errorf("ltfs_version = %q, want 2.4.9.0", versions.LTFSVersion)
		}
		// The command of `make image`.
		if want := output(t, "git", "describe", "--always", "--dirty", "--abbrev=12"); versions.Version != want {
			t.Errorf("version = %q, want %q", versions.Version, want)
		}
	})

	// The same image with compose.agent.yml, in the network of the server.
	t.Run("drive agent", func(t *testing.T) {
		i := installation{t, i.compose}
		res, err := http.PostForm("http://"+i.run("port", "tapeshelf", "8420")+"/tokens", url.Values{"name": {"Workshop"}, "scopes": {"drive"}})
		if err != nil {
			t.Fatal(err)
		}
		defer res.Body.Close()
		page, err := io.ReadAll(res.Body)
		if err != nil {
			t.Fatal(err)
		}
		secret := regexp.MustCompile(`ts_[A-Z0-9]{26}`).Find(page)
		if secret == nil {
			t.Fatalf("no token: %s\n%s", res.Status, page)
		}
		token := filepath.Join(t.TempDir(), "token")
		// Root in the container may not read a file that only another user can read.
		if err := os.WriteFile(token, secret, 0o644); err != nil {
			t.Fatal(err)
		}
		image := docker(t, "inspect", "--format", "{{.Image}}", i.container())
		file := changed(t, "compose.agent.yml", "tapeshelf-drive-agent", image, func(project, service map[string]any) {
			project["secrets"] = map[string]any{"drive_token": map[string]any{"file": token}}
			service["environment"].(map[string]any)["TAPESHELF_AGENT_SERVER"] = "http://localhost:8420"
			service["network_mode"] = "container:" + i.container()
			delete(service, "hostname") // it is that of the server
			delete(service, "networks")
		})
		agent := installation{t, []string{"compose", "--project-name", i.compose[2] + "-agent", "--file", file}}
		agent.run("down", "--volumes")
		t.Cleanup(func() { agent.run("down", "--volumes") })
		agent.run("up", "--detach")
		for deadline := time.Now().Add(time.Minute); ; time.Sleep(200 * time.Millisecond) {
			logs := agent.run("logs", "--no-color")
			if strings.Contains(logs, "connected to tapeshelf") {
				break
			}
			if time.Now().After(deadline) {
				t.Fatalf("the agent has no connection:\n%s", logs)
			}
		}
		agent.run("exec", "-T", "tapeshelf-drive-agent", "tapeshelf", "healthcheck")
	})

	// The directory backend of LTFS replaces the drive. The rest is real: the
	// format, the FUSE mount and the privileges that compose.yml grants.
	t.Run("tape", func(t *testing.T) {
		i := installation{t, i.compose}
		i.shell(`
			mkdir -p /tmp/tape /tmp/mnt
			mkltfs --backend=file --device=/tmp/tape --tape-serial=TEST01 --volume-name='Próba' 2>&1`)
		mount := "ltfs -o tape_backend=file -o devname=/tmp/tape /tmp/mnt 2>&1"
		i.shell(mount)
		i.shell("echo hello > '/tmp/mnt/zażółć.txt' && umount /tmp/mnt")
		i.waitForLTFS()
		i.shell(mount)
		if got := i.shell("cat '/tmp/mnt/zażółć.txt' && umount /tmp/mnt"); got != "hello" {
			t.Errorf("the file on the tape contains %q, want hello", got)
		}
		i.waitForLTFS()
	})

	// The hw test of the wrappers, with the directory backend.
	t.Run("ltfs package", func(t *testing.T) {
		i := installation{t, i.compose}
		binary := filepath.Join(t.TempDir(), "ltfs.test")
		build := exec.Command("go", "test", "-c", "-tags", "hw", "-o", binary, "./internal/tape/ltfs")
		build.Dir = root
		build.Env = append(os.Environ(), "GOOS=linux", "GOARCH=amd64", "CGO_ENABLED=0")
		if out, err := build.CombinedOutput(); err != nil {
			t.Fatalf("go test -c: %v\n%s", err, out)
		}
		i.run("cp", binary, "tapeshelf:/tmp/ltfs.test")
		out := i.shell(`
			mkdir /tmp/hw-tape
			export TAPESHELF_HW_DEVICE=/tmp/hw-tape TAPESHELF_HW_BACKEND=file TAPESHELF_HW_ERASE=TEST02
			/tmp/ltfs.test -test.v -test.run '^(TestRealPrograms|TestRealDrive)$' 2>&1`)
		for _, name := range []string{"TestRealPrograms", "TestRealDrive"} {
			if !strings.Contains(out, "--- PASS: "+name+" ") {
				t.Errorf("%s did not run:\n%s", name, out)
			}
		}
	})

	// The commands for the hardware runs, with the directory backend and the report
	// on the volume for /data.
	t.Run("lab", func(t *testing.T) {
		i := installation{t, i.compose}
		lab := func(args string) string { return i.shell("tapeshelf lab " + args + " --ltfs-dir /data/lab-tape 2>&1") }
		for args, want := range map[string]string{
			"roundtrip --total 20MB --file-size 10MB":                         "read back after a new mount and the same as written",
			"throughput --rates 50 --buffers 8MB --case-size 50MB":            "LTFS compression: true, block size on the tape: 524288",
			"sgio --phase 1s --interval 250ms --rate 5 --file-size 2MB":       "read back, 0 of them damaged",
			"powercut write --during sync --file-size 5MB --for 2s --rate 20": "The tape was unmounted properly",
		} {
			if out := lab(args); !strings.Contains(out, want) {
				t.Errorf("lab %s: no %q in\n%s", args, want, out)
			}
		}
		if out := i.shell("tapeshelf lab probe --dir /data/lab-trial"); !strings.Contains(out, "There is no drive in this run") {
			t.Errorf("lab probe:\n%s", out)
		}
		// The limit also holds for what LTFS makes of the files.
		out := i.shell(`
			if tapeshelf lab roundtrip --total 100MB --file-size 10MB --limit 30MB --ltfs-dir /data/lab-tape 2>&1; then exit 1; fi
			test "$(du -sm /data/lab-tape | cut -f1)" -lt 40`)
		if !strings.Contains(out, "may hold 30MB") {
			t.Errorf("lab with a limit:\n%s", out)
		}

		// Both processes die in the middle of a file. The last command changes the
		// volume change reference in the cartridge memory, as a drive does when it
		// writes; LTFS would not look for a newer index otherwise.
		i.shell(`
			tapeshelf lab powercut write --ltfs-dir /data/lab-tape --sync 1s --file-size 20MB --rate 40 --report /data/lab/cut > /tmp/cut.log 2>&1 &
			for n in $(seq 100); do
				test "$(grep -c sync-end /data/lab/cut/powercut.jsonl 2> /dev/null)" = 2 && break
				sleep 0.1
			done
			sleep 0.3
			kill -9 $!
			for p in /proc/[0-9]*; do
				if [ "$(cat $p/comm 2> /dev/null)" = ltfs ]; then kill -9 ${p#/proc/}; fi
			done
			printf '\0\0\0\0\0\0\0\143' > /data/lab-tape/tape/attr_0_9`)
		out = lab("powercut verify --repair --log /data/lab/cut --read all")
		for _, want := range []string{"At the end of the log: writing", "ltfsck before the repair: needs a repair", "repair (back to the last index): ok", " and 0 LOST", "of them 0 damaged"} {
			if !strings.Contains(out, want) {
				t.Errorf("after the kill: no %q in\n%s", want, out)
			}
		}
	})

	t.Run("files of any owner", func(t *testing.T) {
		installation{t, i.compose}.shell(`
			cd /staging && touch f && chown 1000:1000 f
			chmod 600 f && touch -d 2020-01-01 f && cat f`)
	})

	t.Run("disks of the host are out of reach", func(t *testing.T) {
		i := installation{t, i.compose}
		// Opens every block device in /dev and expects to be refused.
		opened := i.shell(`for d in $(find /dev -maxdepth 1 -type b); do if head -c 1 $d > /dev/null 2>&1; then echo $d; fi; done`)
		if opened != "" {
			t.Errorf("the container can read:\n%s", opened)
		}
	})

	// Last, because it stops the container.
	t.Run("stop", func(t *testing.T) {
		i := installation{t, i.compose}
		id := i.container()
		i.run("stop")
		if code := docker(t, "inspect", "--format", "{{.State.ExitCode}}", id); code != "0" {
			t.Errorf("exit code = %s, want 0", code)
		}
		if logs := i.run("logs", "--no-color"); !strings.Contains(logs, "msg=stopped") {
			t.Errorf("the server did not shut down by itself:\n%s", logs)
		}
	})
}

// waitForLTFS waits until the ltfs process has written the index and is gone.
// It moved to the background, so a process that stays as a zombie means that
// the container has no working init.
func (i installation) waitForLTFS() {
	i.t.Helper()
	i.shell(`
		for n in $(seq 100); do
			grep -qx ltfs /proc/[0-9]*/comm 2> /dev/null || exit 0
			sleep 0.1
		done
		echo 'ltfs is still there:'
		grep -l -x ltfs /proc/[0-9]*/comm | while read f; do grep State "$(dirname "$f")/status"; done
		exit 1`)
}

func get(t *testing.T, url string) string {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		t.Fatal(err)
	}
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	body, err := io.ReadAll(res.Body)
	if err != nil || res.StatusCode != http.StatusOK {
		t.Fatalf("GET %s = %s, %v", url, res.Status, err)
	}
	return strings.TrimSpace(string(body))
}
