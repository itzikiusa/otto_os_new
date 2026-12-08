package workbench

import "strings"

const maxDiffEdits = 2000
const maxDiffLines = 20000

func rustLines(s string) []string {
	if s == "" {
		return nil
	}
	v := strings.Split(s, "\n")
	if v[len(v)-1] == "" {
		v = v[:len(v)-1]
	}
	for i := range v {
		if i < len(v)-1 || strings.HasSuffix(s, "\n") {
			v[i] = strings.TrimSuffix(v[i], "\r")
		}
	}
	return v
}
func line(op, text string, old, new int) DiffLine {
	v := DiffLine{Op: op, Text: text}
	if old > 0 {
		v.OldLine = &old
	}
	if new > 0 {
		v.NewLine = &new
	}
	return v
}

type edit struct {
	op   byte
	a, b int
}

// LineDiff uses the source bounded Myers shortest edit script. Common prefix
// and suffix always survive; excessive edits/lines replace the changed middle.
func LineDiff(old, new string) []DiffLine {
	a, b := rustLines(old), rustLines(new)
	pre := 0
	for pre < len(a) && pre < len(b) && a[pre] == b[pre] {
		pre++
	}
	suf := 0
	for suf < min(len(a), len(b))-pre && a[len(a)-suf-1] == b[len(b)-suf-1] {
		suf++
	}
	am, bm := a[pre:len(a)-suf], b[pre:len(b)-suf]
	out := []DiffLine{}
	for i, l := range a[:pre] {
		out = append(out, line("eq", l, i+1, i+1))
	}
	var ops []edit
	var ok bool
	if len(am) <= maxDiffLines && len(bm) <= maxDiffLines {
		ops, ok = myers(am, bm)
	}
	if !ok {
		for i := range am {
			ops = append(ops, edit{'d', i, 0})
		}
		for j := range bm {
			ops = append(ops, edit{'a', 0, j})
		}
	}
	for _, v := range ops {
		switch v.op {
		case 'e':
			out = append(out, line("eq", am[v.a], pre+v.a+1, pre+v.b+1))
		case 'd':
			out = append(out, line("del", am[v.a], pre+v.a+1, 0))
		default:
			out = append(out, line("add", bm[v.b], 0, pre+v.b+1))
		}
	}
	for k := 0; k < suf; k++ {
		ai, bi := len(a)-suf+k, len(b)-suf+k
		out = append(out, line("eq", a[ai], ai+1, bi+1))
	}
	return out
}
func myers(a, b []string) ([]edit, bool) {
	n, m := len(a), len(b)
	trace := [][]int{}
	found := -1
	for d := 0; d <= min(n+m, maxDiffEdits); d++ {
		v := make([]int, 2*d+1)
		for k := -d; k <= d; k += 2 {
			x := 0
			if d > 0 {
				prev := trace[d-1]
				at := func(kk int) int { return prev[kk+d-1] }
				if k == -d || (k != d && at(k-1) < at(k+1)) {
					x = at(k + 1)
				} else {
					x = at(k-1) + 1
				}
			}
			y := x - k
			for x < n && y < m && a[x] == b[y] {
				x++
				y++
			}
			v[k+d] = x
			if x >= n && y >= m {
				found = d
			}
		}
		trace = append(trace, v)
		if found >= 0 {
			break
		}
	}
	if found < 0 {
		return nil, false
	}
	ops := []edit{}
	x, y := n, m
	for d := found; d >= 1; d-- {
		prev := trace[d-1]
		at := func(kk int) int { return prev[kk+d-1] }
		k := x - y
		pk := k - 1
		if k == -d || (k != d && at(k-1) < at(k+1)) {
			pk = k + 1
		}
		px := at(pk)
		py := px - pk
		for x > px && y > py {
			x--
			y--
			ops = append(ops, edit{'e', x, y})
		}
		if x == px {
			y--
			ops = append(ops, edit{'a', x, y})
		} else {
			x--
			ops = append(ops, edit{'d', x, y})
		}
	}
	for x > 0 && y > 0 {
		x--
		y--
		ops = append(ops, edit{'e', x, y})
	}
	for i, j := 0, len(ops)-1; i < j; i, j = i+1, j-1 {
		ops[i], ops[j] = ops[j], ops[i]
	}
	return ops, true
}
