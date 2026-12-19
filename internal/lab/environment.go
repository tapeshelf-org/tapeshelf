package lab

import (
	"context"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
)

// environment says on what a measurement was made.
type environment struct {
	OS     string `json:"os"` // of the container: "Debian GNU/Linux 13 (trixie)"
	Kernel string `json:"kernel,omitempty"`
	Arch   string `json:"arch"`
	CPU    string `json:"cpu,omitempty"`
	Cores  int    `json:"cores"`
	// CPUFlags are those that matter for hashing.
	CPUFlags     []string `json:"cpu_flags,omitempty"`
	MemoryMB     int64    `json:"memory_mb,omitempty"`
	AvailableMB  int64    `json:"available_memory_mb,omitempty"`
	LTFS         string   `json:"ltfs_version"`
	Capabilities []string `json:"capabilities,omitempty"`
	AppArmor     string   `json:"apparmor,omitempty"`
	FUSE         string   `json:"fuse,omitempty"`
}

// capabilityBits has the capabilities that compose.yml or a lab command needs,
// from include/uapi/linux/capability.h.
var capabilityBits = []struct {
	name string
	bit  uint
}{{"CHOWN", 0}, {"DAC_OVERRIDE", 1}, {"FOWNER", 3}, {"SYS_RAWIO", 17}, {"SYS_ADMIN", 21}}

func (l *lab) environment(ctx context.Context) environment {
	e := environment{OS: runtime.GOOS, Arch: runtime.GOARCH, Cores: runtime.NumCPU(), Kernel: kernelRelease()}
	release, _ := os.ReadFile("/etc/os-release")
	if name := property(string(release), "PRETTY_NAME", "="); name != "" {
		e.OS = strings.Trim(name, `"`)
	}
	cpu, _ := os.ReadFile(filepath.Join(l.proc, "cpuinfo"))
	e.CPU = property(string(cpu), "model name", ":")
	flags := strings.Fields(property(string(cpu), "flags", ":"))
	for _, f := range []string{"aes", "avx2", "sha_ni"} {
		if slices.Contains(flags, f) {
			e.CPUFlags = append(e.CPUFlags, f)
		}
	}
	memory, _ := os.ReadFile(filepath.Join(l.proc, "meminfo"))
	e.MemoryMB, e.AvailableMB = kilobytes(string(memory), "MemTotal")/1000, kilobytes(string(memory), "MemAvailable")/1000
	status, _ := os.ReadFile(filepath.Join(l.proc, "self/status"))
	if caps, err := strconv.ParseUint(property(string(status), "CapEff", ":"), 16, 64); err == nil {
		for _, c := range capabilityBits {
			if caps&(1<<c.bit) != 0 {
				e.Capabilities = append(e.Capabilities, c.name)
			}
		}
	}
	profile, _ := os.ReadFile(filepath.Join(l.proc, "self/attr/current"))
	e.AppArmor = strings.Trim(string(profile), "\n\x00 ")
	if f, err := os.OpenFile(filepath.Join(l.dev, "fuse"), os.O_RDWR, 0); err == nil {
		e.FUSE = "can be opened"
		f.Close()
	} else {
		e.FUSE = err.Error()
	}
	version, err := l.ltfsVersion(ctx)
	if err != nil {
		version = err.Error()
	}
	e.LTFS = version
	return e
}

// property returns the value of the first line that starts with name.
func property(text, name, separator string) string {
	for line := range strings.Lines(text) {
		key, value, ok := strings.Cut(line, separator)
		if ok && strings.TrimSpace(key) == name {
			return strings.TrimSpace(value)
		}
	}
	return ""
}

func kilobytes(meminfo, name string) int64 {
	number, _, _ := strings.Cut(property(meminfo, name, ":"), " ")
	n, _ := strconv.ParseInt(number, 10, 64)
	return n * 1024 / 1000
}

// cpuTime is the time that a process has used, in seconds.
type cpuTime struct{ ltfs, self float64 }

// cpu reads the times of LTFS and of this process. Both are 0 where /proc does
// not exist.
func (l *lab) cpu() cpuTime {
	var t cpuTime
	self, _ := os.ReadFile(filepath.Join(l.proc, "self/stat"))
	t.self = cpuSeconds(string(self))
	stats, _ := filepath.Glob(filepath.Join(l.proc, "[0-9]*/stat"))
	for _, file := range stats {
		if stat, err := os.ReadFile(file); err == nil && strings.Contains(string(stat), " (ltfs) ") {
			t.ltfs += cpuSeconds(string(stat))
		}
	}
	return t
}

// cpuSeconds adds the fields utime and stime of /proc/<pid>/stat, which Linux
// counts in hundredths of a second.
func cpuSeconds(stat string) float64 {
	_, rest, _ := strings.Cut(stat, ") ")
	fields := strings.Fields(rest)
	if len(fields) < 13 {
		return 0
	}
	user, _ := strconv.ParseFloat(fields[11], 64)
	system, _ := strconv.ParseFloat(fields[12], 64)
	return (user + system) / 100
}
