// Package sessionnested recognizes source-supported descendant agent processes.
// Runtime snapshots are observational only; no process is signalled or adopted.
package sessionnested

import (
	"context"
	"math"
	"os/exec"
	"strconv"
	"strings"
	"time"
)

type ProcInfo struct {
	PID, PPID uint32
	Started   time.Time
	Args      string
}

func ProcessTable(ctx context.Context) []ProcInfo {
	out, e := exec.CommandContext(ctx, "ps", "-axo", "pid=,ppid=,etime=,args=").Output()
	if e != nil {
		return []ProcInfo{}
	}
	return ParseProcessTable(lossyUTF8(out), time.Now())
}
func ParseProcessTable(out string, now time.Time) []ProcInfo {
	rows := []ProcInfo{}
	for _, line := range strings.Split(out, "\n") {
		f := strings.Fields(line)
		if len(f) < 3 {
			continue
		}
		pid, e := parseUnsigned(f[0], 32)
		if e != nil {
			continue
		}
		ppid, e := parseUnsigned(f[1], 32)
		if e != nil {
			continue
		}
		age, ok := ParsePSEtime(f[2])
		if !ok {
			continue
		}
		rows = append(rows, ProcInfo{uint32(pid), uint32(ppid), subtractElapsed(now, age), strings.Join(f[3:], " ")})
	}
	return rows
}

// PSElapsed retains Rust Duration's unsigned seconds domain. Go's nanosecond
// time.Duration would incorrectly reject a syntactically valid wide ps value.
type PSElapsed struct{ seconds uint64 }

func (d PSElapsed) Seconds() uint64 { return d.seconds }
func parseUnsigned(s string, bits int) (uint64, error) {
	if strings.HasPrefix(s, "+") {
		s = s[1:]
	}
	return strconv.ParseUint(s, 10, bits)
}
func ParsePSEtime(s string) (PSElapsed, bool) {
	days := uint64(0)
	rest := s
	if d, r, ok := strings.Cut(s, "-"); ok {
		v, e := parseUnsigned(d, 64)
		if e != nil {
			return PSElapsed{}, false
		}
		days = v
		rest = r
	}
	p := strings.Split(rest, ":")
	if len(p) != 2 && len(p) != 3 {
		return PSElapsed{}, false
	}
	v := []uint64{0, 0, 0}
	offset := 3 - len(p)
	for i, s := range p {
		n, e := parseUnsigned(s, 64)
		if e != nil {
			return PSElapsed{}, false
		}
		v[offset+i] = n
	}
	return PSElapsed{days*86400 + v[0]*3600 + v[1]*60 + v[2]}, true
}
func subtractElapsed(now time.Time, age PSElapsed) time.Time {
	// SystemTime::checked_sub falls back to UNIX_EPOCH if the platform's signed
	// seconds representation underflows. Integer seconds avoid nanosecond limits.
	secs := now.Unix()
	if secs >= 0 {
		if age.seconds > uint64(secs)+uint64(math.MaxInt64)+1 {
			return time.Unix(0, 0)
		}
	} else if age.seconds > uint64(secs-math.MinInt64) {
		return time.Unix(0, 0)
	}
	return time.Unix(secs-int64(age.seconds), int64(now.Nanosecond()))
}
func fileName(s string) string {
	p := strings.LastIndexByte(s, '/')
	s = s[p+1:]
	for _, suffix := range []string{".js", ".mjs", ".cjs"} {
		if strings.HasSuffix(s, suffix) {
			return strings.TrimSuffix(s, suffix)
		}
	}
	return s
}
func AgentFromArgs(args string) string {
	tokens := strings.Fields(args)
	if len(tokens) == 0 {
		return ""
	}
	head := fileName(tokens[0])
	for _, p := range []string{"claude", "codex", "agy"} {
		if head == p {
			return p
		}
	}
	switch head {
	case "node", "bun", "deno", "npx":
	default:
		return ""
	}
	for _, tok := range tokens[1:] {
		if strings.HasPrefix(tok, "-") {
			continue
		}
		name := fileName(tok)
		for _, p := range []string{"claude", "codex", "agy"} {
			if name == p {
				return p
			}
		}
		if strings.Contains(tok, "claude-code") {
			return "claude"
		}
		if strings.Contains(tok, "codex") {
			return "codex"
		}
		if strings.Contains(tok, "antigravity") {
			return "agy"
		}
	}
	return ""
}
func FindNestedAgent(root uint32, table []ProcInfo) (ProcInfo, string, bool) {
	children := map[uint32][]int{}
	for i, p := range table {
		children[p.PPID] = append(children[p.PPID], i)
	}
	stack := append([]int(nil), children[root]...)
	seen := map[uint32]bool{}
	var best ProcInfo
	provider := ""
	for len(stack) > 0 {
		i := stack[len(stack)-1]
		stack = stack[:len(stack)-1]
		p := table[i]
		if seen[p.PID] {
			continue
		}
		seen[p.PID] = true
		if found := AgentFromArgs(p.Args); found != "" && (provider == "" || p.Started.Before(best.Started)) {
			best = p
			provider = found
		}
		stack = append(stack, children[p.PID]...)
	}
	return best, provider, provider != ""
}
