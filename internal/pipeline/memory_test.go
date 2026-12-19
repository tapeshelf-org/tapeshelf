package pipeline

import (
	"testing"
	"testing/fstest"
)

func TestFreeMemory(t *testing.T) {
	const meminfo = "MemTotal:       16000000 kB\nMemFree:          100000 kB\nMemAvailable:    8000000 kB\n"
	tests := []struct {
		name  string
		files map[string]string
		want  int64
	}{
		{"unknown", nil, 0},
		{"machine", map[string]string{"proc/meminfo": meminfo}, 8000000 * 1024},
		{"container without a limit", map[string]string{"proc/meminfo": meminfo, "sys/fs/cgroup/memory.max": "max\n", "sys/fs/cgroup/memory.current": "5\n"}, 8000000 * 1024},
		{"container with a limit", map[string]string{
			"proc/meminfo": meminfo, "sys/fs/cgroup/memory.max": "2000000000\n", "sys/fs/cgroup/memory.current": "1500000000\n",
			"sys/fs/cgroup/memory.stat": "anon 300000000\nfile 1200000000\ninactive_file 900000000\nactive_file 200000000\n",
		}, 1600000000},
		{"container that is full", map[string]string{
			"proc/meminfo": meminfo, "sys/fs/cgroup/memory.max": "1000\n", "sys/fs/cgroup/memory.current": "1000\n",
		}, 1},
		{"version 1", map[string]string{
			"proc/meminfo": meminfo, "sys/fs/cgroup/memory/memory.limit_in_bytes": "1000000000\n", "sys/fs/cgroup/memory/memory.usage_in_bytes": "400000000\n",
			"sys/fs/cgroup/memory/memory.stat": "inactive_file 5\ntotal_inactive_file 100000000\ntotal_active_file 50000000\n",
		}, 750000000},
		{"version 1 without a limit", map[string]string{
			"proc/meminfo": meminfo, "sys/fs/cgroup/memory/memory.limit_in_bytes": "9223372036854771712\n", "sys/fs/cgroup/memory/memory.usage_in_bytes": "400000000\n",
		}, 8000000 * 1024},
	}
	for _, tt := range tests {
		root := fstest.MapFS{}
		for name, content := range tt.files {
			root[name] = &fstest.MapFile{Data: []byte(content)}
		}
		if got := freeMemoryIn(root); got != tt.want {
			t.Errorf("%s: %d, want %d", tt.name, got, tt.want)
		}
	}
}

func TestBlocks(t *testing.T) {
	const MiB = 1 << 20
	for _, tt := range []struct {
		buffer, available int64
		want              int
	}{
		{2e9, 0, 1907}, // unknown
		{2e9, 16e9, 1907},
		{2e9, 2e9, 953}, // half of what is free
		{2e9, 1, leastBlocks},
		{4 * MiB, 1, 4}, // never more than configured
	} {
		if got := blocks(tt.buffer, MiB, tt.available); got != tt.want {
			t.Errorf("blocks(%d, %d) = %d, want %d", tt.buffer, tt.available, got, tt.want)
		}
	}
}

func TestSystemMemory(t *testing.T) {
	b, err := system{}.get(1 << 20)
	if err != nil {
		t.Fatal(err)
	}
	for i := range b {
		if b[i] != 0 {
			t.Fatal("new memory is not empty")
		}
		b[i] = 1
	}
	system{}.put(b)
	if _, err := (system{}).get(-1); err == nil {
		t.Error("get(-1) = nil")
	}
}
