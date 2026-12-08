package model

import (
	"fmt"
	"strconv"
	"strings"
)

type Segment struct{ Kind, Value string }
type NodePath struct{ Segments []Segment }

func ParseNodePath(raw string) NodePath {
	p := NodePath{Segments: []Segment{}}
	for _, seg := range strings.Split(raw, "/") {
		if seg == "" {
			continue
		}
		k, v, _ := strings.Cut(seg, ":")
		p.Segments = append(p.Segments, Segment{k, v})
	}
	return p
}
func (p NodePath) ID() string {
	out := make([]string, len(p.Segments))
	for i, s := range p.Segments {
		out[i] = s.Kind + ":" + s.Value
	}
	return strings.Join(out, "/")
}
func (p NodePath) Get(kind string) *string {
	for _, s := range p.Segments {
		if s.Kind == kind {
			v := s.Value
			return &v
		}
	}
	return nil
}
func (p NodePath) IsEmpty() bool { return len(p.Segments) == 0 }
func (p NodePath) Child(kind, value string) NodePath {
	s := append([]Segment{}, p.Segments...)
	return NodePath{Segments: append(s, Segment{kind, value})}
}

type ScopeKind uint8

const (
	ScopeDatabase ScopeKind = iota
	ScopeKeyspace
)

type Scope struct {
	Kind  ScopeKind
	Name  string
	Index int64
}

func ParseScope(node *string) *Scope {
	if node == nil {
		return nil
	}
	raw := strings.TrimSpace(*node)
	if raw == "" {
		return nil
	}
	if strings.HasPrefix(raw, "kdb:") {
		v := ParseNodePath(raw).Get("kdb")
		if v == nil || strings.TrimSpace(*v) == "" {
			return nil
		}
		if n, e := strconv.ParseInt(strings.TrimSpace(*v), 10, 64); e == nil {
			return &Scope{Kind: ScopeKeyspace, Index: n}
		}
		return &Scope{Name: raw}
	}
	if strings.HasPrefix(raw, "db:") {
		v := ParseNodePath(raw).Get("db")
		if v == nil || strings.TrimSpace(*v) == "" {
			return nil
		}
		return &Scope{Name: strings.TrimSpace(*v)}
	}
	return &Scope{Name: raw}
}
func (s Scope) Node() string {
	if s.Kind == ScopeKeyspace {
		return "kdb:" + strconv.FormatInt(s.Index, 10)
	}
	if strings.HasPrefix(s.Name, "db:") || strings.HasPrefix(s.Name, "kdb:") {
		return "db:" + s.Name
	}
	return s.Name
}
func (s Scope) Child() string {
	if s.Kind == ScopeKeyspace {
		return strconv.FormatInt(s.Index, 10)
	}
	return s.Name
}
func (s Scope) Database() *string {
	if s.Kind == ScopeKeyspace {
		return nil
	}
	v := s.Name
	return &v
}
func (s Scope) Keyspace() *int64 {
	if s.Kind == ScopeKeyspace {
		n := s.Index
		return &n
	}
	v := strings.TrimSpace(s.Name)
	if strings.HasPrefix(v, "db") && len(v) > 2 {
		rest := v[2:]
		digits := true
		for _, b := range []byte(rest) {
			if b < '0' || b > '9' {
				digits = false
				break
			}
		}
		if digits {
			v = rest
		}
	}
	n, e := strconv.ParseInt(v, 10, 64)
	if e != nil {
		return nil
	}
	return &n
}
func (q QueryRequest) Scope() *Scope { return ParseScope(q.Node) }
func (q QueryRequest) ScopeDatabase() *string {
	s := q.Scope()
	if s == nil {
		return nil
	}
	return s.Database()
}
func equalASCII(a, b string) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range []byte(a) {
		x, y := a[i], b[i]
		if x >= 'A' && x <= 'Z' {
			x += 32
		}
		if y >= 'A' && y <= 'Z' {
			y += 32
		}
		if x != y {
			return false
		}
	}
	return true
}
func (q ObjectSearchReq) AllSchemas() bool { return equalASCII(q.Scope, "all") }
func (q ObjectSearchReq) Capped() uint64 {
	if q.Limit == 0 {
		return 200
	}
	return min(q.Limit, 1000)
}
func (q ObjectSearchReq) Wants(k string) bool {
	if len(q.Kinds) == 0 {
		return true
	}
	for _, v := range q.Kinds {
		if equalASCII(v, k) {
			return true
		}
	}
	return false
}
func CompactCount(n int64) string {
	switch {
	case n < 0:
		return "0"
	case n < 1000:
		return strconv.FormatInt(n, 10)
	case n < 1000000:
		return fmt.Sprintf("%.1fK", float64(n)/1000)
	case n < 1000000000:
		return fmt.Sprintf("%.1fM", float64(n)/1000000)
	default:
		return fmt.Sprintf("%.1fB", float64(n)/1000000000)
	}
}
func (s *SchemaSnapshot) Object(name string) *ObjectSnap {
	if s == nil {
		return nil
	}
	for i := range s.Objects {
		if equalASCII(s.Objects[i].Name, name) {
			return &s.Objects[i]
		}
	}
	return nil
}
