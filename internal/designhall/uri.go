package designhall

import (
	"strconv"
	"strings"
)

const DesignURIPrefix = "otto://design/"

type VersionSelectorKind uint8

const (
	VersionDefault VersionSelectorKind = iota
	VersionApproved
	VersionLatest
	VersionSeq
)

type VersionSelector struct {
	Kind VersionSelectorKind
	Seq  int64
}
type DesignURI struct {
	ArtifactID string
	Version    VersionSelector
	Node       *string
}
type URIHit struct {
	Offset    int
	URI       *DesignURI
	Malformed string
}

func ParseDesignURI(s string) *DesignURI {
	s = strings.TrimSpace(s)
	if !strings.HasPrefix(s, DesignURIPrefix) {
		return nil
	}
	rest := s[len(DesignURIPrefix):]
	u, used := parseURITail(rest)
	if u == nil || used != len(rest) {
		return nil
	}
	return u
}
func (u DesignURI) String() string {
	s := DesignURIPrefix + u.ArtifactID
	switch u.Version.Kind {
	case VersionApproved:
		s += "@approved"
	case VersionLatest:
		s += "@latest"
	case VersionSeq:
		s += "@v" + strconv.FormatInt(u.Version.Seq, 10)
	}
	if u.Node != nil {
		s += "#" + *u.Node
	}
	return s
}
func DefaultLinkPolicy(rel string) string {
	switch rel {
	case "embeds", "uses_component", "uses_tokens":
		return "follow_approved"
	case "derived_from", "references", "variant_of", "resized_from":
		return "pinned"
	default:
		return "follow_latest"
	}
}
func (u DesignURI) PolicyFor(rel string) string {
	switch u.Version.Kind {
	case VersionApproved:
		return "follow_approved"
	case VersionLatest:
		return "follow_latest"
	case VersionSeq:
		return "pinned"
	default:
		return DefaultLinkPolicy(rel)
	}
}
func uriAlnum(b byte) bool {
	return b >= 'a' && b <= 'z' || b >= 'A' && b <= 'Z' || b >= '0' && b <= '9'
}
func uriIDChar(b byte) bool   { return uriAlnum(b) || b == '_' || b == '-' }
func uriNodeChar(b byte) bool { return uriIDChar(b) || b == ':' || b == '.' }

// For malformed references, the consumed byte count is significant: scanners
// report only that prefix and resume at its end, exactly as source parse_tail.
func parseURITail(rest string) (*DesignURI, int) {
	idLen := 0
	for idLen < len(rest) && uriIDChar(rest[idLen]) {
		idLen++
	}
	if idLen == 0 || idLen > 64 {
		return nil, idLen
	}
	u := &DesignURI{ArtifactID: rest[:idLen]}
	pos := idLen
	if pos < len(rest) && rest[pos] == '@' {
		end := pos + 1
		for end < len(rest) && uriAlnum(rest[end]) {
			end++
		}
		sel := rest[pos+1 : end]
		switch sel {
		case "approved":
			u.Version.Kind = VersionApproved
		case "latest":
			u.Version.Kind = VersionLatest
		default:
			if !strings.HasPrefix(sel, "v") {
				return nil, end
			}
			n, e := strconv.ParseInt(sel[1:], 10, 64)
			if e != nil || n < 1 {
				return nil, end
			}
			u.Version = VersionSelector{Kind: VersionSeq, Seq: n}
		}
		pos = end
	}
	if pos < len(rest) && rest[pos] == '#' {
		end := pos + 1
		for end < len(rest) && uriNodeChar(rest[end]) {
			end++
		}
		node := strings.TrimRight(rest[pos+1:end], ".:")
		if len(node) == 0 || len(node) > 128 {
			return nil, end
		}
		u.Node = &node
		pos += 1 + len(node)
	}
	return u, pos
}
func ScanDesignURIs(text string) []URIHit {
	out := make([]URIHit, 0)
	from := 0
	for len(out) < 2000 {
		at := strings.Index(text[from:], DesignURIPrefix)
		if at < 0 {
			break
		}
		offset := from + at
		tail := offset + len(DesignURIPrefix)
		u, used := parseURITail(text[tail:])
		hit := URIHit{Offset: offset, URI: u}
		from = tail + used
		if u == nil {
			hit.Malformed = text[offset:from]
		}
		out = append(out, hit)
	}
	return out
}
