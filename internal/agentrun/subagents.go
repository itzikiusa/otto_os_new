package agentrun

import (
	"bytes"
	"encoding/json"
	"os"
	"otto/internal/serdejson"
	"otto/internal/transcript"
	"path/filepath"
	"sort"
	"strings"
	"time"
)

type SubagentStatus string

const (
	SubagentRunning SubagentStatus = "running"
	SubagentDone    SubagentStatus = "done"
	SubagentFailed  SubagentStatus = "failed"
)

type SubagentInfo struct {
	ID, Description       string
	Status                SubagentStatus
	StartedAt, FinishedAt *time.Time
}
type sidecarMemo struct {
	length      int64
	modified    time.Time
	description *string
}
type SubagentMetaCache struct{ files map[string]sidecarMemo }

func (c *SubagentMetaCache) read(dir string) map[string]sidecarMemo {
	seen := map[string]sidecarMemo{}
	f, e := os.Open(dir)
	if e != nil {
		c.files = seen
		return seen
	}
	defer f.Close()
	entries, _ := f.ReadDir(-1)
	for _, entry := range entries {
		name := entry.Name()
		if !strings.HasSuffix(name, ".meta.json") {
			continue
		}
		stem := strings.TrimSuffix(name, ".meta.json")
		if !strings.HasPrefix(stem, "agent-") {
			continue
		}
		id := strings.TrimPrefix(stem, "agent-")
		if !transcript.ValidID(id) {
			continue
		}
		memo := sidecarMemo{length: -1}
		if info, e := entry.Info(); e == nil {
			memo.length = info.Size()
			memo.modified = info.ModTime()
		}
		if old, ok := c.files[id]; ok && old.length == memo.length && old.modified.Equal(memo.modified) && !memo.modified.IsZero() {
			memo.description = old.description
		} else {
			if data, e := os.ReadFile(filepath.Join(dir, name)); e == nil && validUTF8(data) {
				if raw, e := serdejson.ParseValue(data); e == nil {
					var value map[string]json.RawMessage
					if json.Unmarshal(raw, &value) == nil {
						var description string
						if encoded, exists := value["description"]; exists && !bytes.Equal(encoded, []byte("null")) && json.Unmarshal(encoded, &description) == nil {
							v := transcript.TruncateChars(description, 80)
							memo.description = &v
						}
					}
				}
			}
		}
		seen[id] = memo
	}
	c.files = seen
	return seen
}
func Subagents(projectDir, psid string, scan *transcript.ClaudeScan) []SubagentInfo {
	return SubagentsCached(projectDir, psid, scan, &SubagentMetaCache{})
}
func SubagentsCached(projectDir, psid string, scan *transcript.ClaudeScan, cache *SubagentMetaCache) []SubagentInfo {
	meta := cache.read(filepath.Join(projectDir, psid, "subagents"))
	out := []SubagentInfo{}
	if scan == nil {
		return out
	}
	pending := map[string]transcript.PendingTask{}
	ids := map[string]bool{}
	for _, p := range scan.Pending {
		pending[p.ID] = p
		ids[p.ID] = true
	}
	for id := range scan.Notified {
		ids[id] = true
	}
	for id := range ids {
		m, hasMeta := meta[id]
		p, launched := pending[id]
		description := "sub-agent"
		if m.description != nil {
			description = *m.description
		} else if launched {
			description = p.Description
		}
		status := SubagentFailed
		if launched {
			status = SubagentRunning
		} else if scan.Notified[id] == "completed" {
			status = SubagentDone
		}
		info := SubagentInfo{ID: id, Description: description, Status: status}
		if hasMeta && !m.modified.IsZero() {
			v := m.modified
			info.StartedAt = &v
		}
		if stamp, ok := scan.NotifiedAt[id]; ok {
			v := time.Unix(stamp.Unix(), int64(stamp.Nanosecond()))
			info.FinishedAt = &v
		}
		out = append(out, info)
	}
	sort.Slice(out, func(i, j int) bool {
		a, b := out[i], out[j]
		if a.StartedAt != nil && b.StartedAt != nil {
			if !a.StartedAt.Equal(*b.StartedAt) {
				return a.StartedAt.Before(*b.StartedAt)
			}
		} else if a.StartedAt != nil {
			return true
		} else if b.StartedAt != nil {
			return false
		}
		return a.ID < b.ID
	})
	if len(out) > 40 {
		out = out[:40]
	}
	return out
}
