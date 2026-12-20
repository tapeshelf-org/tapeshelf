package plan

import (
	"testing"
	"testing/synctest"
)

func TestDirect(t *testing.T) {
	for _, name := range []string{"a", "b"} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
		})
	}
}

func TestHelperOfTheCase(t *testing.T) {
	t.Run("a", func(t *testing.T) {
		with(t, func(r *rig) {})
	})
}

func TestHelperThatRunsTheCases(t *testing.T) {
	each(t, func(t *testing.T, _ int) { t.Parallel() })
}

func TestMethodOfARig(t *testing.T) {
	t.Run("a", func(t *testing.T) { newRig(t).start() })
}

func TestEmbedded(t *testing.T) {
	r := embedding{t}
	r.Run("a", func(t *testing.T) { embedding{t}.Parallel() })
}

func TestTable(t *testing.T) {
	for _, tt := range []struct {
		name string
		run  func(*testing.T)
	}{
		{"a", func(t *testing.T) {}},
		{"b", func(t *testing.T) { t.Parallel() }},
	} {
		t.Run(tt.name, tt.run)
	}
}

func TestVariableOfThePackage(t *testing.T) {
	for name, run := range cases {
		t.Run(name, run)
	}
}

func TestReturned(t *testing.T) {
	t.Run("a", fits(1))
}

func TestCaseOfACase(t *testing.T) {
	t.Run("group", func(t *testing.T) {
		t.Run("a", func(t *testing.T) { t.Parallel() })
	})
}

func TestClosure(t *testing.T) {
	check := func(name string) {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			synctest.Test(t, func(t *testing.T) {})
		})
	}
	check("a")
}

// Not parallel:
func TestWithoutAReason(t *testing.T) {
	t.Run("a", func(t *testing.T) { t.Parallel() })
}

// Not parallel: it was not at some time.
func TestParallelAfterAll(t *testing.T) {
	t.Parallel()
}

// This one is not parallel, but the comment does not say it in the way that counts.
func TestAnotherComment(t *testing.T) {
	t.Run("a", func(t *testing.T) { t.Parallel() })
}
