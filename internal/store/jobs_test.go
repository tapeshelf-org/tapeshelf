package store

import (
	"os"
	"regexp"
	"strings"
	"testing"
)

// The history of jobs grows for years, and the workers ask for the unfinished
// jobs every few seconds. So these queries must not read the whole table.
func TestJobQueriesUseTheirIndexes(t *testing.T) {
	s, err := Open(t.Context(), t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	content, err := os.ReadFile("queries/jobs.sql")
	if err != nil {
		t.Fatal(err)
	}
	queries := map[string]string{}
	for _, part := range strings.Split(string(content), "-- name: ")[1:] {
		name, rest, _ := strings.Cut(part, " ")
		_, query, _ := strings.Cut(rest, "\n")
		query, _, _ = strings.Cut(query, ";")
		queries[name] = slicePattern.ReplaceAllString(query, "?")
	}
	for name, index := range map[string]string{
		"ListUnfinishedJobs": "jobs_unfinished",
		"ListFinishedJobs":   "jobs_finished",
		"ListJobsToCleanUp":  "jobs_to_clean_up",
	} {
		query, ok := queries[name]
		if !ok {
			t.Errorf("there is no query %s", name)
			continue
		}
		args := make([]any, strings.Count(query, "?"))
		for i := range args {
			args[i] = 1
		}
		rows, err := s.readers.QueryContext(t.Context(), "EXPLAIN QUERY PLAN "+query, args...)
		if err != nil {
			t.Errorf("%s: %v", name, err)
			continue
		}
		var plan []string
		for rows.Next() {
			var id, parent, unused int
			var detail string
			if err := rows.Scan(&id, &parent, &unused, &detail); err != nil {
				t.Fatal(err)
			}
			plan = append(plan, detail)
		}
		if err := rows.Close(); err != nil {
			t.Fatal(err)
		}
		got := strings.Join(plan, "; ")
		if !strings.Contains(got, "INDEX "+index) || strings.Contains(got, "TEMP B-TREE") {
			t.Errorf("%s: %s, want only the index %s", name, got, index)
		}
	}
}

var slicePattern = regexp.MustCompile(`sqlc\.slice\(\w+\)`)
