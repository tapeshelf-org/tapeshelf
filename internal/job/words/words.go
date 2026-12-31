// Package words has the numbers and lists in the texts of jobs: in their logs, their steps and
// their problems. The pages have package web/format, which writes some of them differently.
package words

import (
	"fmt"
	"strings"
)

// Listed is such as "T001, T002 and T003".
func Listed(all []string) string {
	if len(all) < 2 {
		return strings.Join(all, "")
	}
	return strings.Join(all[:len(all)-1], ", ") + " and " + all[len(all)-1]
}

// Count is such as "1 file" or "3 files".
func Count[N int | int64](n N, what string) string {
	if n == 1 {
		return "1 " + what
	}
	return fmt.Sprintf("%d %ss", n, what)
}

// Size is such as "96 GB".
func Size(bytes int64) string {
	unit, name := int64(1), "bytes"
	for _, next := range []string{"kB", "MB", "GB", "TB"} {
		if bytes < 1000*unit {
			break
		}
		unit, name = 1000*unit, next
	}
	if unit == 1 || bytes >= 10*unit && name != "TB" {
		return fmt.Sprintf("%d %s", (bytes+unit/2)/unit, name)
	}
	return strings.Replace(fmt.Sprintf("%.1f %s", float64(bytes)/float64(unit), name), ".0 ", " ", 1)
}
