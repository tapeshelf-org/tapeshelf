package golden

import (
	"fmt"
	"strings"
)

// context is the number of unchanged lines around a change.
const context = 3

type edit struct {
	op   byte // ' ', '-' or '+'
	line string
}

// diff returns the changed lines from a to b with some lines around them.
func diff(a, b string) string {
	edits := compare(strings.Split(a, "\n"), strings.Split(b, "\n"))
	show := make([]bool, len(edits))
	for i, e := range edits {
		if e.op != ' ' {
			for j := max(0, i-context); j <= min(len(edits)-1, i+context); j++ {
				show[j] = true
			}
		}
	}
	var out strings.Builder
	line := 1 // in a
	for i, e := range edits {
		if show[i] {
			if i == 0 || !show[i-1] {
				fmt.Fprintf(&out, "@@ line %d @@\n", line)
			}
			fmt.Fprintf(&out, "%c %s\n", e.op, e.line)
		}
		if e.op != '+' {
			line++
		}
	}
	return out.String()
}

// compare finds a shortest list of edits from a to b through their longest
// common subsequence.
func compare(a, b []string) []edit {
	var head, tail []edit
	for len(a) > 0 && len(b) > 0 && a[0] == b[0] {
		head = append(head, edit{' ', a[0]})
		a, b = a[1:], b[1:]
	}
	for len(a) > 0 && len(b) > 0 && a[len(a)-1] == b[len(b)-1] {
		tail = append([]edit{{' ', a[len(a)-1]}}, tail...)
		a, b = a[:len(a)-1], b[:len(b)-1]
	}

	// common[i][j] is the length of that subsequence of a[i:] and b[j:].
	common := make([][]int, len(a)+1)
	for i := range common {
		common[i] = make([]int, len(b)+1)
	}
	for i := len(a) - 1; i >= 0; i-- {
		for j := len(b) - 1; j >= 0; j-- {
			if a[i] == b[j] {
				common[i][j] = common[i+1][j+1] + 1
			} else {
				common[i][j] = max(common[i+1][j], common[i][j+1])
			}
		}
	}
	edits := head
	i, j := 0, 0
	for i < len(a) || j < len(b) {
		switch {
		case i < len(a) && j < len(b) && a[i] == b[j]:
			edits = append(edits, edit{' ', a[i]})
			i, j = i+1, j+1
		case j == len(b) || i < len(a) && common[i+1][j] >= common[i][j+1]:
			edits = append(edits, edit{'-', a[i]})
			i++
		default:
			edits = append(edits, edit{'+', b[j]})
			j++
		}
	}
	return append(edits, tail...)
}
