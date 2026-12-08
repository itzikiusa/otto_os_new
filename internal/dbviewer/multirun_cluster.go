package dbviewer

import (
	"fmt"
	"otto/internal/dbdrivers/sqlutil"
	"strings"
)

// ClickHouse's source multirun DDL recognizer is deliberately narrower than SQL
// authorization. Its byte offsets preserve all script bytes except insertion.
type clusterToken struct {
	kind       byte
	start, end int
}
type clusterCursor struct {
	s string
	t []clusterToken
}

func clusterTokens(s string) []clusterToken {
	out := []clusterToken{}
	n := len(s)
	for i := 0; i < n; {
		c := s[i]
		if c == ' ' || c == '\t' || c == '\n' || c == '\r' || c == '\x0b' || c == '\x0c' {
			i++
			continue
		}
		if c == '#' || c == '-' && i+1 < n && s[i+1] == '-' {
			for i < n && s[i] != '\n' {
				i++
			}
			continue
		}
		if c == '/' && i+1 < n && s[i+1] == '*' {
			i += 2
			for i < n && !(s[i] == '*' && i+1 < n && s[i+1] == '/') {
				i++
			}
			i = min(i+2, n)
			continue
		}
		start := i
		if c == '\'' || c == '"' || c == '`' {
			i++
			for i < n {
				if s[i] == '\\' {
					i += 2
					continue
				}
				if s[i] == c {
					if i+1 < n && s[i+1] == c {
						i += 2
						continue
					}
					i++
					break
				}
				i++
			}
			kind := byte('q')
			if c == '\'' {
				kind = 's'
			}
			i = min(i, n)
			out = append(out, clusterToken{kind, start, i})
			continue
		}
		if multiRunIdent(c) {
			for i < n && (multiRunWord(s[i]) || s[i] == '$') {
				i++
			}
			out = append(out, clusterToken{'w', start, i})
			continue
		}
		if c >= '0' && c <= '9' {
			for i < n && (multiRunWord(s[i]) || s[i] == '.') {
				i++
			}
			out = append(out, clusterToken{'o', start, i})
			continue
		}
		if c < 128 {
			out = append(out, clusterToken{c, i, i + 1})
			i++
		} else {
			for i < n && s[i] >= 128 {
				i++
			}
			out = append(out, clusterToken{'o', start, i})
		}
	}
	return out
}
func (c clusterCursor) word(i int) string {
	if i >= 0 && i < len(c.t) && c.t[i].kind == 'w' {
		return strings.ToUpper(c.s[c.t[i].start:c.t[i].end])
	}
	return ""
}
func (c clusterCursor) is(i int, w string) bool  { return c.word(i) == w }
func (c clusterCursor) punct(i int, p byte) bool { return i < len(c.t) && c.t[i].kind == p }
func (c clusterCursor) name(i int) (next, end int, ok bool) {
	if i >= len(c.t) || (c.t[i].kind != 'w' && c.t[i].kind != 'q') || c.is(i, "ON") {
		return 0, 0, false
	}
	next, end = i+1, c.t[i].end
	if c.punct(next, '.') && next+1 < len(c.t) && (c.t[next+1].kind == 'w' || c.t[next+1].kind == 'q') {
		end = c.t[next+1].end
		next += 2
	}
	return next, end, true
}
func (c clusterCursor) skipIf(i int) int {
	for c.is(i, "IF") {
		if c.is(i+1, "NOT") && c.is(i+2, "EXISTS") {
			i += 3
		} else if c.is(i+1, "EXISTS") || c.is(i+1, "EMPTY") {
			i += 2
		} else {
			break
		}
	}
	return i
}
func (c clusterCursor) text(end int) string {
	start := 0
	if len(c.t) > 0 {
		start = c.t[0].start
	}
	return strings.Join(strings.Fields(c.s[start:end]), " ")
}
func (c clusterCursor) hasCluster() bool {
	for i := range c.t {
		if c.is(i, "ON") && c.is(i+1, "CLUSTER") {
			return true
		}
	}
	return false
}

// kind is inject/already/unsupported/empty; object doubles as the skip reason.
type clusterRewrite struct {
	kind   string
	at     int
	object string
}

func analyzeMultiRunDDL(s string) clusterRewrite {
	c := clusterCursor{s, clusterTokens(s)}
	first := c.word(0)
	i := 1
	kind := ""
	unsupported := func(what string) clusterRewrite {
		return clusterRewrite{kind: "unsupported", object: what + " is not rewritten"}
	}
	temporary := func() clusterRewrite {
		return clusterRewrite{kind: "unsupported", object: "a TEMPORARY table is session-local — not rewritten"}
	}
	allowed := func(v string, words ...string) bool {
		for _, w := range words {
			if v == w {
				return true
			}
		}
		return false
	}
	switch first {
	case "CREATE":
		if c.is(i, "OR") && c.is(i+1, "REPLACE") {
			i += 2
		}
		if c.is(i, "TEMPORARY") {
			return temporary()
		}
		w := c.word(i)
		if allowed(w, "TABLE", "DATABASE", "DICTIONARY", "VIEW", "FUNCTION") {
			kind = w
			i++
		} else if allowed(w, "MATERIALIZED", "LIVE", "WINDOW") && c.is(i+1, "VIEW") {
			kind = w + " VIEW"
			i += 2
		} else {
			return unsupported("CREATE " + w)
		}
	case "ALTER":
		w := c.word(i)
		if allowed(w, "TABLE", "DATABASE") {
			kind = w
			i++
		} else if w == "TEMPORARY" {
			return temporary()
		} else {
			return unsupported("ALTER " + w)
		}
	case "DROP", "DETACH", "ATTACH":
		if c.is(i, "TEMPORARY") {
			return temporary()
		}
		w := c.word(i)
		if allowed(w, "TABLE", "DATABASE", "DICTIONARY", "VIEW", "FUNCTION") {
			kind = w
			i++
		} else if w == "MATERIALIZED" && c.is(i+1, "VIEW") {
			kind = "MATERIALIZED VIEW"
			i += 2
		} else {
			return unsupported(first + " " + w)
		}
	case "TRUNCATE":
		if c.is(i, "TEMPORARY") {
			return temporary()
		}
		if c.is(i, "ALL") {
			return unsupported("TRUNCATE ALL TABLES")
		}
		kind = "TABLE"
		if c.is(i, "DATABASE") {
			kind = "DATABASE"
			i++
		} else if c.is(i, "TABLE") {
			i++
		}
	case "RENAME", "EXCHANGE":
		w := c.word(i)
		if !allowed(w, "TABLE", "TABLES", "DATABASE", "DICTIONARY", "DICTIONARIES") {
			return unsupported(first + " " + w)
		}
		kind = w
		object := c.text(c.t[len(c.t)-1].end)
		if c.hasCluster() {
			return clusterRewrite{kind: "already", object: object}
		}
		if len(c.t) < 3 {
			return unsupported(first + " " + kind + " without a name")
		}
		return clusterRewrite{"inject", c.t[len(c.t)-1].end, multiRunClip(object, 120)}
	case "OPTIMIZE":
		if !c.is(i, "TABLE") {
			return unsupported("OPTIMIZE without TABLE")
		}
		kind = "TABLE"
		i++
	default:
		return clusterRewrite{}
	}
	i = c.skipIf(i)
	next, at, ok := c.name(i)
	if !ok {
		return unsupported(first + " " + kind + " without a recognisable name")
	}
	if first == "DROP" {
		for c.punct(next, ',') {
			n, end, ok := c.name(next + 1)
			if !ok {
				break
			}
			next, at = n, end
		}
	}
	if first == "CREATE" && kind == "TABLE" && c.is(next, "UUID") && next+1 < len(c.t) && c.t[next+1].kind == 's' {
		at = c.t[next+1].end
	}
	object := multiRunClip(c.text(at), 120)
	if c.hasCluster() {
		return clusterRewrite{kind: "already", object: object}
	}
	return clusterRewrite{"inject", at, object}
}
func multiRunClusterLiteral(name string) string {
	if validMultiRunName(name) {
		return name
	}
	return "'" + strings.ReplaceAll(strings.ReplaceAll(name, `\`, `\\`), `'`, `\'`) + "'"
}
func validMultiRunClusterName(name string) bool {
	if len(name) == 0 || len(name) > 128 {
		return false
	}
	for i := range len(name) {
		c := name[i]
		if !multiRunWord(c) && c != '-' && c != '.' && c != '{' && c != '}' {
			return false
		}
	}
	return true
}

type MultiRunClusterRewrite struct {
	Statement         string
	Injected, Skipped []string
}

func RewriteMultiRunCluster(script, cluster string) MultiRunClusterRewrite {
	out := MultiRunClusterRewrite{Statement: script, Injected: []string{}, Skipped: []string{}}
	inserts := []int{}
	for _, span := range sqlutil.SplitStatements(script, sqlutil.Clickhouse) {
		r := analyzeMultiRunDDL(span.Text)
		switch r.kind {
		case "inject":
			inserts = append(inserts, span.Start+r.at)
			out.Injected = append(out.Injected, r.object)
		case "already":
			out.Skipped = append(out.Skipped, r.object+": already ON CLUSTER")
		case "unsupported":
			out.Skipped = append(out.Skipped, r.object)
		}
	}
	lit := " ON CLUSTER " + multiRunClusterLiteral(cluster)
	for i := len(inserts) - 1; i >= 0; i-- {
		at := inserts[i]
		out.Statement = out.Statement[:at] + lit + out.Statement[at:]
	}
	return out
}
func HasMultiRunClusterDDL(script string) bool {
	for _, span := range sqlutil.SplitStatements(script, sqlutil.Clickhouse) {
		if analyzeMultiRunDDL(span.Text).kind == "inject" {
			return true
		}
	}
	return false
}

type ClusterRow struct {
	Name                           string
	Hosts, LocalHosts, RemoteHosts uint64
}
type ClusterDetection struct {
	Cluster    *string
	Source     string
	Candidates []string
	Note       *string
}

func DecideMultiRunCluster(macro string, rows []ClusterRow, databaseEngine string) ClusterDetection {
	pointer := func(s string) *string { return &s }
	out := ClusterDetection{Candidates: []string{}}
	if strings.HasPrefix(databaseEngine, "Replicated") || strings.HasPrefix(databaseEngine, "Shared") {
		out.Source = "replicated_database"
		out.Note = pointer(fmt.Sprintf("database engine %s replicates DDL itself — ON CLUSTER is not used (ClickHouse rejects it there)", databaseEngine))
		return out
	}
	real := []ClusterRow{}
	for _, r := range rows {
		if r.Hosts > 1 && r.RemoteHosts > 0 {
			real = append(real, r)
		}
	}
	macro = strings.TrimSpace(macro)
	if macro != "" {
		for _, r := range rows {
			if r.Name == macro {
				out.Cluster = pointer(macro)
				out.Source = "macro"
				for _, r := range real {
					out.Candidates = append(out.Candidates, r.Name)
				}
				return out
			}
		}
		out.Note = pointer(fmt.Sprintf("the {cluster} macro is `%s` but system.clusters does not list it", macro))
	}
	local := []ClusterRow{}
	for _, r := range real {
		if r.LocalHosts > 0 {
			local = append(local, r)
		}
	}
	pool := real
	if len(local) > 0 {
		pool = local
	}
	for _, r := range pool {
		out.Candidates = append(out.Candidates, r.Name)
	}
	switch len(pool) {
	case 0:
		out.Source = "not_cluster"
		if out.Note == nil {
			out.Note = pointer("single-node server — no multi-host cluster")
		}
	case 1:
		out.Source = "system_clusters"
		out.Cluster = pointer(pool[0].Name)
	default:
		out.Source = "ambiguous"
		out.Note = pointer(fmt.Sprintf("%d clusters found (%s) — choose one", len(pool), strings.Join(out.Candidates, ", ")))
	}
	return out
}
