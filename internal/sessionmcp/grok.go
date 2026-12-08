package sessionmcp

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"github.com/pelletier/go-toml/v2"
	"github.com/pelletier/go-toml/v2/unstable"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"unicode/utf8"
)

const grokManagedKey = "otto_managed_servers"

type tomlExpr struct {
	start, end int
	path       []string
	table      bool
	inline     bool
}
type grokDocument struct {
	raw  []byte
	doc  map[string]any
	expr []tomlExpr
}

func readGrok(cwd string) (*grokDocument, error) {
	path := filepath.Join(cwd, ".grok", "config.toml")
	b, e := os.ReadFile(path)
	if errors.Is(e, os.ErrNotExist) {
		b = nil
	} else if e != nil {
		return nil, e
	}
	if !utf8.Valid(b) {
		return nil, errors.New("grok launcher is not UTF-8")
	}
	g := &grokDocument{raw: b, doc: map[string]any{}}
	if e = toml.Unmarshal(b, &g.doc); e != nil {
		return nil, e
	}
	var p unstable.Parser
	p.Reset(b)
	var table []string
	for p.NextExpression() {
		n := p.Expression()
		if n.Kind != unstable.Table && n.Kind != unstable.ArrayTable && n.Kind != unstable.KeyValue {
			continue
		}
		keys := []string{}
		it := n.Key()
		first := -1
		for it.Next() {
			k := it.Node()
			if first < 0 {
				first = int(k.Raw.Offset)
			}
			keys = append(keys, string(k.Data))
		}
		ex := tomlExpr{path: keys, table: n.Kind != unstable.KeyValue}
		if ex.table {
			table = keys
			ex.start = first
			for ex.start > 0 && b[ex.start-1] != '\n' {
				ex.start--
			}
			ex.end = first
			for ex.end < len(b) && b[ex.end] != '\n' {
				ex.end++
			}
		} else {
			ex.path = append(append([]string{}, table...), keys...)
			ex.start = int(n.Raw.Offset)
			ex.end = ex.start + int(n.Raw.Length)
			ex.inline = n.Value().Kind == unstable.InlineTable
		}
		if ex.end < len(b) && b[ex.end] == '\n' {
			ex.end++
		}
		g.expr = append(g.expr, ex)
	}
	if e = p.Error(); e != nil {
		return nil, e
	}
	return g, nil
}
func (g *grokDocument) checkServers() error {
	if v, ok := g.doc["mcp_servers"]; ok {
		if _, ok = v.(map[string]any); !ok {
			return errors.New("mcp_servers is not a table")
		}
		for _, e := range g.expr {
			if len(e.path) == 1 && e.path[0] == "mcp_servers" && e.inline {
				return errors.New("mcp_servers is not a table")
			}
		}
	}
	return nil
}
func (g *grokDocument) prior() []string { v, _ := names(g.doc[grokManagedKey]); return v }
func (g *grokDocument) has(name string) bool {
	if g.checkServers() != nil {
		return false
	}
	m, ok := g.doc["mcp_servers"].(map[string]any)
	if !ok {
		return false
	}
	_, exists := m[name]
	return exists
}
func tomlValue(v any) string {
	var encoded bytes.Buffer
	e := toml.NewEncoder(&encoded).SetTablesInline(true).Encode(map[string]any{"value": v})
	b := encoded.Bytes()
	if e != nil {
		panic(e)
	}
	s := string(b)
	_, s, _ = strings.Cut(s, "=")
	return strings.TrimSpace(s)
}

// edit only replaces expressions owned by Otto. Untouched bytes (including
// comments, quote choices and TOML 1.1 inline-table layout) are copied verbatim.
func (g *grokDocument) edit(remove map[string]bool, entries []ServerSpec, marker *[]any) ([]byte, error) {
	type span struct{ a, b int }
	var spans []span
	for _, e := range g.expr {
		drop := len(e.path) >= 2 && e.path[0] == "mcp_servers" && remove[e.path[1]]
		if marker != nil && len(e.path) >= 1 && e.path[0] == grokManagedKey {
			drop = true
		}
		if drop {
			spans = append(spans, span{e.start, e.end})
		}
	}
	sort.Slice(spans, func(i, j int) bool { return spans[i].a < spans[j].a })
	var out bytes.Buffer
	pos := 0
	for _, s := range spans {
		if s.a < pos {
			if s.b > pos {
				pos = s.b
			}
			continue
		}
		out.Write(g.raw[pos:s.a])
		pos = s.b
	}
	out.Write(g.raw[pos:])
	raw := out.Bytes()
	if marker != nil && len(*marker) > 0 {
		line := []byte(grokManagedKey + " = " + tomlValue(*marker) + "\n")
		raw = append(line, raw...)
	}
	if len(entries) > 0 {
		if len(raw) > 0 && raw[len(raw)-1] != '\n' {
			raw = append(raw, '\n')
		}
		for _, s := range entries {
			raw = append(raw, []byte("\n[mcp_servers."+tomlValue(s.Name)+"]\ncommand = "+tomlValue(s.Command)+"\nargs = "+tomlValue(nonNilArgs(s.Args))+"\nenabled = true\n")...)
		}
	}
	var verify map[string]any
	if e := toml.Unmarshal(raw, &verify); e != nil {
		return nil, e
	}
	return raw, nil
}
func nonNilArgs(a []string) []string {
	if a == nil {
		return []string{}
	}
	return a
}
func (l *Launchers) EnableOttoToolsGrok(ctx context.Context, cwd string, s ToolsServer) error {
	lease, e := lockCWD(ctx, cwd)
	if e != nil {
		return e
	}
	defer lease.Release()
	g, e := readGrok(cwd)
	if e != nil {
		return e
	}
	if e = g.checkServers(); e != nil {
		return e
	}
	b, e := g.edit(map[string]bool{OttoServer: true}, []ServerSpec{{Name: OttoServer, Command: s.Command, Args: s.Args}}, nil)
	if e != nil {
		return e
	}
	return writeAtomic(filepath.Join(cwd, ".grok", "config.toml"), b)
}
func (l *Launchers) ReconcileUserServersGrok(ctx context.Context, cwd string, users []ServerSpec) error {
	lease, e := lockCWD(ctx, cwd)
	if e != nil {
		return e
	}
	defer lease.Release()
	g, e := readGrok(cwd)
	if e != nil {
		return e
	}
	desired := []string{}
	for _, s := range users {
		if !reserved(s.Name) {
			desired = append(desired, s.Name)
		}
	}
	path := filepath.Join(cwd, ".grok", "config.toml")
	if len(desired) == 0 {
		if _, e = os.Stat(path); errors.Is(e, os.ErrNotExist) {
			return nil
		}
	}
	if e = g.checkServers(); e != nil {
		return e
	}
	remove := map[string]bool{}
	for _, n := range g.prior() {
		if n != OttoServer && !contains(desired, n) {
			remove[n] = true
			_ = removeFile(l.launcherEnvPath(cwd, n))
		}
	}
	entries := []ServerSpec{}
	for _, s := range users {
		if reserved(s.Name) {
			continue
		}
		remove[s.Name] = true
		if p, a, ok := l.viaEnv(cwd, s); ok {
			entries = append(entries, ServerSpec{Name: s.Name, Command: p, Args: a})
		}
	}
	marker := stringValues(desired)
	b, e := g.edit(remove, entries, &marker)
	if e != nil {
		return e
	}
	if e = writeAtomic(path, b); e != nil {
		return e
	}
	excludeLauncherArtifacts(cwd)
	return nil
}

// RetireUserServer validates ownership in every launcher before any write.
// The caller holds the activation writer across this operation and policy commit.
func (l *Launchers) RetireUserServer(ctx context.Context, cwd, name string, apply bool) error {
	lease, e := lockCWD(ctx, cwd)
	if e != nil {
		return e
	}
	defer lease.Release()
	type pendingJSON struct {
		path string
		doc  map[string]any
	}
	docs := []pendingJSON{}
	untracked := func(path string) error {
		return fmt.Errorf("remove the untracked direct MCP entry '%s' from %s before enforcement", name, path)
	}
	for _, path := range []string{filepath.Join(cwd, ".mcp.json"), filepath.Join(cwd, ".agents", "mcp_config.json")} {
		if _, e = os.Stat(path); errors.Is(e, os.ErrNotExist) {
			continue
		}
		d, e := readDoc(path)
		if e != nil {
			return e
		}
		if m, ok := d["mcpServers"].(map[string]any); ok {
			if _, ok = m[name]; ok {
				tracked, _ := names(d[managedKey])
				if !contains(tracked, name) {
					return untracked(path)
				}
				docs = append(docs, pendingJSON{path, d})
			}
		}
	}
	g, e := readGrok(cwd)
	if e != nil {
		return e
	}
	gpath := filepath.Join(cwd, ".grok", "config.toml")
	has := g.has(name)
	if has && !contains(g.prior(), name) {
		return untracked(gpath)
	}
	if !apply {
		return nil
	}
	for _, pending := range docs {
		path, d := pending.path, pending.doc
		delete(d["mcpServers"].(map[string]any), name)
		if a, ok := d[managedKey].([]any); ok {
			keep := []any{}
			for _, v := range a {
				if v != name {
					keep = append(keep, v)
				}
			}
			d[managedKey] = keep
		}
		if e = writeDoc(path, d); e != nil {
			return e
		}
	}
	if has {
		prior, _ := g.doc[grokManagedKey].([]any)
		keep := []any{}
		for _, n := range prior {
			if n != name {
				keep = append(keep, n)
			}
		}
		b, e := g.edit(map[string]bool{name: true}, nil, &keep)
		if e != nil {
			return e
		}
		if len(keep) == 0 {
			b = append([]byte(grokManagedKey+" = []\n"), b...)
		}
		return writeAtomic(gpath, b)
	}
	return nil
}
func (l *Launchers) SweepLauncherEnvFiles(ctx context.Context, name string) int {
	entries, e := os.ReadDir(filepath.Join(l.temp, "otto-mcp"))
	if e != nil {
		return 0
	}
	suffix := "." + launcherSuffix(name)
	count := 0
	for _, f := range entries {
		if ctx.Err() != nil {
			break
		}
		if strings.HasPrefix(f.Name(), "launch-") && strings.HasSuffix(f.Name(), suffix) {
			if removeFile(filepath.Join(l.temp, "otto-mcp", f.Name())) == nil {
				count++
			}
		}
	}
	return count
}

func stringValues(v []string) []any {
	out := make([]any, len(v))
	for i, s := range v {
		out[i] = s
	}
	return out
}
