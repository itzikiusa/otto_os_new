package skillevalcore

import (
	"fmt"
	"strings"
)

type diffOp struct {
	kind byte
	a, b int
}

func sourceLines(s string) []string {
	if s == "" {
		return nil
	}
	a := strings.Split(s, "\n")
	ended := strings.HasSuffix(s, "\n")
	if ended {
		a = a[:len(a)-1]
	}
	for i := range a {
		if i < len(a)-1 || ended {
			a[i] = strings.TrimSuffix(a[i], "\r")
		}
	}
	return a
}
func SimpleDiff(old, new string) string { return UnifiedDiff(old, new, 3) }

// UnifiedDiff ports the source LCS and hunk grouping literally, including its
// delete-first tie break and changed-middle whole replacement above4M cells.
func UnifiedDiff(old, new string, contextLines uint) string {
	a, b := sourceLines(old), sourceLines(new)
	n, m := len(a), len(b)
	ops := make([]diffOp, 0, n+m)
	pre := 0
	for pre < n && pre < m && a[pre] == b[pre] {
		pre++
	}
	suf := 0
	for suf < n-pre && suf < m-pre && a[n-1-suf] == b[m-1-suf] {
		suf++
	}
	for k := 0; k < pre; k++ {
		ops = append(ops, diffOp{'=', k, k})
	}
	an, bm := n-pre-suf, m-pre-suf
	if an == 0 || bm <= 4_000_000/an {
		lcs := make([][]uint32, an+1)
		for i := range lcs {
			lcs[i] = make([]uint32, bm+1)
		}
		for i := an - 1; i >= 0; i-- {
			for j := bm - 1; j >= 0; j-- {
				if a[pre+i] == b[pre+j] {
					lcs[i][j] = lcs[i+1][j+1] + 1
				} else {
					lcs[i][j] = max(lcs[i+1][j], lcs[i][j+1])
				}
			}
		}
		i, j := 0, 0
		for i < an && j < bm {
			if a[pre+i] == b[pre+j] {
				ops = append(ops, diffOp{'=', pre + i, pre + j})
				i++
				j++
			} else if lcs[i+1][j] >= lcs[i][j+1] {
				ops = append(ops, diffOp{'-', pre + i, 0})
				i++
			} else {
				ops = append(ops, diffOp{'+', 0, pre + j})
				j++
			}
		}
		for ; i < an; i++ {
			ops = append(ops, diffOp{'-', pre + i, 0})
		}
		for ; j < bm; j++ {
			ops = append(ops, diffOp{'+', 0, pre + j})
		}
	} else {
		for i := pre; i < pre+an; i++ {
			ops = append(ops, diffOp{'-', i, 0})
		}
		for j := pre; j < pre+bm; j++ {
			ops = append(ops, diffOp{'+', 0, j})
		}
	}
	for k := 0; k < suf; k++ {
		ops = append(ops, diffOp{'=', n - suf + k, m - suf + k})
	}
	if len(ops) == 0 {
		return ""
	}
	hunks := [][2]int{}
	start, last := -1, 0
	for idx, op := range ops {
		change := op.kind != '='
		if change {
			if start < 0 {
				start = 0
				if uint(idx) > contextLines {
					start = idx - int(contextLines)
				}
			}
			last = idx
		}
		if start >= 0 && !change && uint(idx-last) > contextLines {
			hunks = append(hunks, [2]int{start, idx})
			start = -1
		}
	}
	if start >= 0 {
		end := len(ops)
		if contextLines < uint(len(ops)-last-1) {
			end = last + int(contextLines) + 1
		}
		hunks = append(hunks, [2]int{start, end})
	}
	if len(hunks) == 0 {
		return ""
	}
	var out strings.Builder
	out.WriteString("--- a/SKILL.md\n+++ b/SKILL.md\n")
	for _, h := range hunks {
		slice := ops[h[0]:h[1]]
		oldCount, newCount := 0, 0
		for _, op := range slice {
			if op.kind != '+' {
				oldCount++
			}
			if op.kind != '-' {
				newCount++
			}
		}
		oldStart, newStart := 1, 1
		for _, op := range slice {
			if op.kind != '+' {
				oldStart = op.a + 1
				break
			}
		}
		for _, op := range slice {
			if op.kind != '-' {
				newStart = op.b + 1
				break
			}
		}
		fmt.Fprintf(&out, "@@ -%d,%d +%d,%d @@\n", oldStart, oldCount, newStart, newCount)
		for _, op := range slice {
			if op.kind == '=' {
				out.WriteByte(' ')
			} else {
				out.WriteByte(op.kind)
			}
			if op.kind == '+' {
				out.WriteString(b[op.b])
			} else {
				out.WriteString(a[op.a])
			}
			out.WriteByte('\n')
		}
	}
	return out.String()
}
