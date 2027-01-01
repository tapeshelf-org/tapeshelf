package scan

import (
	"fmt"
	"testing"

	"golang.org/x/sys/unix"
)

// What the last scan could not look at is where nobody knows whether a file is still on the NAS.
func TestDoubts(t *testing.T) {
	t.Parallel()
	test(t, func(r *rig) {
		want := func(when, want string) {
			r.t.Helper()
			d, err := DoubtsOf(r.t.Context(), r.Catalog, "/storage")
			if got := fmt.Sprint(d.Everything, d.Paths); err != nil || got != want {
				r.t.Errorf("%s: the doubts are %s, %v; want %s", when, got, err, want)
			}
		}
		r.write("a/x=one", "a/sub/y=two")
		want("before the first scan", "true []")
		r.scan()
		want("after a complete scan", "false []")
		r.fault("a/sub", unix.EIO)
		r.scan()
		want("one folder could not be read", "false [a/sub]")
		if d, err := DoubtsOf(r.t.Context(), r.Catalog, "/volume1"); err != nil || !d.Everything {
			r.t.Errorf("with another storage folder, the doubts are %+v, %v", d, err)
		}

		// While a scan runs, the one before it counts. Two without an end are too many.
		_, err := r.Catalog.StartScan(r.t.Context(), old)
		r.must(err)
		want("the next scan runs", "false [a/sub]")
		_, err = r.Catalog.StartScan(r.t.Context(), old)
		r.must(err)
		want("and was interrupted before", "true []")
		r.fault("a/sub", nil)
		r.scan()
		want("after a complete scan again", "false []")

		for report, all := range map[string]string{
			`{"result":"cancelled"}`: "true []",
			`{"result":"failed"}`:    "true []",
			`{"result":"incomplete","problems":[{"path":"/storage/a/x"}],"more_problems":1}`:      "true []",
			`{"result":"incomplete","problems":[{"path":"/storage"},{"path":"/storage/a/x"}]}`:    "false [ a/x]",
			`{"result":"incomplete","problems":[{"path":"/storage/a/x"},{"path":"/storage2/b"}]}`: "true []",
		} {
			id, err := r.Catalog.StartScan(r.t.Context(), old)
			r.must(err)
			r.must(r.Catalog.SetScanResult(r.t.Context(), id, report))
			r.must(r.Catalog.FinishScan(r.t.Context(), id, old, nil))
			want(report, all)
		}
	})
}
