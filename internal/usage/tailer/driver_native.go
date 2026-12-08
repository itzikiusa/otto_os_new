package tailer

import (
	"context"
	"os"
	"otto/internal/transcript"
	"otto/internal/usage/pricing"
	"path/filepath"
	"reflect"
	"unicode/utf8"
)

func (t *UsageTailer) agyRoots() []string {
	out := []string{}
	if t.agyExtra != nil {
		out = append(out, *t.agyExtra)
	}
	return append(out, transcript.DefaultAgyConversationDirs(t.opts.Home)...)
}
func (t *UsageTailer) scanNative(ctx context.Context, grok, agy bool) error {
	if grok {
		if err := t.scanGrok(ctx); err != nil {
			return err
		}
	}
	if agy {
		t.scanAGY(ctx)
	}
	return ctx.Err()
}
func (t *UsageTailer) scanGrok(ctx context.Context) error {
	paths, _ := transcript.DiscoverGrokUpdateFiles(t.grokRoot)
	for _, path := range paths {
		if err := ctx.Err(); err != nil {
			return err
		}
		md, err := os.Stat(path)
		if err != nil {
			continue
		}
		size := uint64(md.Size())
		if c := t.cursors.Get(path); c != nil && *c == size {
			continue
		}
		var summary *string
		if b, err := os.ReadFile(filepath.Join(filepath.Dir(path), "summary.json")); err == nil && utf8.Valid(b) {
			s := string(b)
			summary = &s
		}
		fallback := transcript.GrokFallbackForUpdates(path, summary)
		for {
			window, err := readNew(t, File{path, size}, func(line string) *[]transcript.GrokDelta {
				rows := transcript.ParseGrokTurnCompletedLine(line, fallback)
				return &rows
			})
			if err != nil || window == nil {
				break
			}
			for _, line := range window.Lines {
				for _, row := range line.Value {
					ts := row.TimestampRFC3339()
					if ts == nil {
						continue
					}
					u := row.ParsedUsage()
					cost := row.CostUSD()
					if cost == nil {
						c := pricing.EstimateCost(u.Model, u.Input, u.Output, u.CacheRead, u.CacheWrite)
						cost = &c
					}
					delta := t.native.delta("grok:"+path+":"+row.DedupeKey, u, cost)
					if delta == nil {
						continue
					}
					ids := [2]string{"external", row.SessionID}
					if ref := t.lookup(ctx, "grok", row.SessionID); ref != nil {
						ids = [2]string{ref.workspace, ref.session}
					}
					zero := float64(0)
					c := delta.cost
					if c == nil {
						c = &zero
					}
					t.record(delta.usage, ts, ids, "grok", c)
				}
			}
			t.cursors.SetIfChanged(path, window.Consumed)
			if !window.More {
				break
			}
			if err = t.persist(ctx); err != nil {
				return err
			}
		}
	}
	return nil
}
func (t *UsageTailer) scanAGY(ctx context.Context) {
	files := discoverAGY(t.opts.Home, t.agyExtra)
	t.forgetVanishedAGY(files)
	for _, file := range files {
		if ctx.Err() != nil {
			return
		}
		mark := agyMark{}
		if seen, ok := t.native.agyFiles[file.Path]; ok {
			if seen.FP == file.Fingerprint {
				continue
			}
			mark = seen.Mark
		}
		snapshot, err := readAGY(ctx, file.Path, mark)
		if err != nil {
			continue
		}
		ref := t.lookup(ctx, "agy", snapshot.Conversation)
		for _, ancestor := range []*string{snapshot.Parent, snapshot.Root} {
			if ref == nil && ancestor != nil {
				ref = t.lookup(ctx, "agy", *ancestor)
			}
		}
		for _, row := range snapshot.Rows {
			u := row.Usage
			cost := pricing.EstimateCost(u.Model, u.Input, u.Output, u.CacheRead, u.CacheWrite)
			delta := t.native.deltaAliased(row.DedupKey, row.Aliases, u, &cost)
			if delta == nil {
				continue
			}
			ids := [2]string{"external", snapshot.Conversation}
			if ref != nil {
				ids = [2]string{ref.workspace, ref.session}
			}
			ts := row.Timestamp
			zero := float64(0)
			c := delta.cost
			if c == nil {
				c = &zero
			}
			t.record(delta.usage, &ts, ids, "agy", c)
		}
		if !reflect.DeepEqual(mark, snapshot.Mark) {
			t.native.dirty = true
		}
		t.native.agyFiles[file.Path] = agyFileState{file.Fingerprint, snapshot.Mark}
	}
	t.native.enforceCapAt(nativeTotalsCap)
}
func (t *UsageTailer) forgetVanishedAGY(files []agyFile) {
	listed, liveStems := map[string]bool{}, map[string]bool{}
	for _, f := range files {
		listed[f.Path] = true
		liveStems[fileStem(f.Path)] = true
	}
	prefixes := []string{}
	for path := range t.native.agyFiles {
		if listed[path] {
			continue
		}
		if _, err := os.Stat(path); err != nil {
			delete(t.native.agyFiles, path)
			t.native.dirty = true
			if stem := fileStem(path); stem != "" && !liveStems[stem] {
				prefixes = append(prefixes, "agy:"+stem+":")
			}
		}
	}
	t.native.forgetPrefixes(prefixes)
}
