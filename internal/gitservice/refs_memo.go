package gitservice

import (
	"context"
	"crypto/sha256"
	"strings"
	"sync"
)

type mergedSlot struct {
	state [32]byte
	refs  map[string]bool
	used  uint64
	size  int
}

var mergedMemo = struct {
	sync.Mutex
	slots map[string]mergedSlot
	tick  uint64
	size  int
}{slots: map[string]mergedSlot{}}

func (g *LocalGit) mergedRefs(ctx context.Context, base, local, remote, oid string) map[string]bool {
	if oid == "" {
		resolved, err := g.ResolveCommit(ctx, base)
		if err != nil {
			return map[string]bool{}
		}
		oid = resolved
	}
	state := sha256.Sum256([]byte(base + "\x00" + oid + "\x00" + local + "\x00" + remote))
	key := g.path + "\x00" + g.options.GitBinary + "\x00" + base
	mergedMemo.Lock()
	if slot, ok := mergedMemo.slots[key]; ok && slot.state == state {
		mergedMemo.tick++
		slot.used = mergedMemo.tick
		mergedMemo.slots[key] = slot
		mergedMemo.Unlock()
		return slot.refs
	}
	mergedMemo.Unlock()
	text, err := g.RunRead(ctx, []string{"for-each-ref", "--merged=" + base, "--format=%(refname)", "refs/heads", "refs/remotes"})
	refs := map[string]bool{}
	if err != nil {
		return refs
	}
	size := len(key) + 64
	for _, line := range strings.Split(text, "\n") {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		refs[line] = true
		size += len(line) + 32
	}
	if size > 1<<20 {
		return refs
	}
	mergedMemo.Lock()
	defer mergedMemo.Unlock()
	if old, ok := mergedMemo.slots[key]; ok {
		mergedMemo.size -= old.size
		delete(mergedMemo.slots, key)
	}
	for len(mergedMemo.slots) > 0 && (len(mergedMemo.slots) >= 256 || mergedMemo.size+size > 16<<20) {
		oldest := ""
		tick := ^uint64(0)
		for k, v := range mergedMemo.slots {
			if v.used < tick {
				oldest = k
				tick = v.used
			}
		}
		mergedMemo.size -= mergedMemo.slots[oldest].size
		delete(mergedMemo.slots, oldest)
	}
	mergedMemo.tick++
	mergedMemo.slots[key] = mergedSlot{state, refs, mergedMemo.tick, size}
	mergedMemo.size += size
	return refs
}
