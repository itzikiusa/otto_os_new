package brand

import (
	"otto/internal/designhall"
	"sort"
	"strings"
)

const MaxRefsPerDocument = 2000

type TokenChange struct {
	Token  string  `json:"token"`
	Change string  `json:"change"`
	Before *string `json:"before"`
	After  *string `json:"after"`
}
type StudioCount struct {
	Studio string `json:"studio"`
	Count  int64  `json:"count"`
}
type BrandConsumer struct {
	Artifact        designhall.DesignArtifact `json:"artifact"`
	Policy          string                    `json:"policy"`
	PinnedVersionID *string                   `json:"pinned_version_id"`
	Tokens          []string                  `json:"tokens"`
	WholeKit        bool                      `json:"whole_kit"`
	Affected        []string                  `json:"affected"`
	Scanned         bool                      `json:"scanned"`
}
type BrandImpactResponse struct {
	KitID               string          `json:"kit_id"`
	Base                string          `json:"base"`
	BaseVersionID       *string         `json:"base_version_id"`
	BaseSeq             *int64          `json:"base_seq"`
	Changes             []TokenChange   `json:"changes"`
	ArtifactCount       int64           `json:"artifact_count"`
	StudioCount         int64           `json:"studio_count"`
	ByStudio            []StudioCount   `json:"by_studio"`
	AffectedCount       int64           `json:"affected_count"`
	AffectedStudioCount int64           `json:"affected_studio_count"`
	AffectedByStudio    []StudioCount   `json:"affected_by_studio"`
	Consumers           []BrandConsumer `json:"consumers"`
	HiddenCount         int64           `json:"hidden_count"`
	Contrast            ContrastReport  `json:"contrast"`
	Warnings            []string        `json:"warnings"`
}

func Diff(old, next BrandModel) []TokenChange {
	a, b := old.Flat(), next.Flat()
	keys := map[string]bool{}
	for k := range a {
		keys[k] = true
	}
	for k := range b {
		keys[k] = true
	}
	ordered := sortedKeys(keys)
	out := []TokenChange{}
	for _, k := range ordered {
		before, beforeOK := a[k]
		after, afterOK := b[k]
		if beforeOK && afterOK && before == after {
			continue
		}
		c := TokenChange{Token: k}
		if beforeOK {
			c.Before = &before
		}
		if afterOK {
			c.After = &after
		}
		switch {
		case beforeOK && afterOK:
			c.Change = "changed"
		case afterOK:
			c.Change = "added"
		default:
			c.Change = "removed"
		}
		out = append(out, c)
	}
	return out
}
func sortedKeys(set map[string]bool) []string {
	out := make([]string, 0, len(set))
	for k := range set {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}
func CSSIndex(models ...BrandModel) map[string]string {
	out := map[string]string{}
	for _, m := range models {
		for _, c := range m.Colors {
			out[CSSVar("color", c.Name)] = "color." + c.Name
		}
		for _, f := range m.Fonts {
			out[CSSVar("font", f.Name)] = "font." + f.Name
		}
		for _, t := range m.Types {
			for _, suffix := range []string{"size", "line", "weight"} {
				out[CSSVar("type", t.Name)+"-"+suffix] = "type." + t.Name
			}
		}
		for _, r := range m.Radius {
			out[CSSVar("radius", r.Name)] = "radius." + r.Name
		}
		for _, s := range m.Space {
			out[CSSVar("space", s.Name)] = "space." + s.Name
		}
	}
	return out
}
func referenceIdent(c byte) bool {
	return c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || c == '_' || c == '-'
}
func TokenRefs(text string, css map[string]string) []string {
	out := map[string]bool{}
	hits := 0
	from := 0
	for {
		i := strings.Index(text[from:], "token:")
		if i < 0 {
			break
		}
		at := from + i
		from = at + len("token:")
		if at > 0 && referenceIdent(text[at-1]) {
			continue
		}
		end := from
		for end < len(text) && (referenceIdent(text[end]) || text[end] == '.') {
			end++
		}
		parts := strings.FieldsFunc(text[from:end], func(r rune) bool { return r == '.' })
		if len(parts) >= 2 {
			switch parts[0] {
			case "color", "font", "type", "radius", "space":
				out[parts[0]+"."+parts[1]] = true
			}
		}
		hits++
		if hits >= MaxRefsPerDocument {
			return sortedKeys(out)
		}
	}
	from = 0
	for {
		i := strings.Index(text[from:], "--brand-")
		if i < 0 {
			break
		}
		at := from + i
		from = at + len("--brand-")
		if at > 0 && referenceIdent(text[at-1]) {
			continue
		}
		end := at
		for end < len(text) && referenceIdent(text[end]) {
			end++
		}
		if token, ok := css[text[at:end]]; ok {
			out[token] = true
		}
		hits++
		if hits >= MaxRefsPerDocument {
			break
		}
	}
	return sortedKeys(out)
}
func Consumer(a designhall.DesignArtifact, policy string, pinned *string, text *string, css map[string]string, changed map[string]bool) BrandConsumer {
	refs := []string{}
	if text != nil {
		refs = TokenRefs(*text, css)
	}
	whole := len(refs) == 0
	affected := []string{}
	if whole {
		affected = sortedKeys(changed)
	} else {
		for _, key := range refs {
			if changed[key] {
				affected = append(affected, key)
			}
		}
	}
	if pinned != nil {
		copy := *pinned
		pinned = &copy
	}
	return BrandConsumer{Artifact: a, Policy: policy, PinnedVersionID: pinned, Tokens: refs, WholeKit: whole, Affected: affected, Scanned: text != nil}
}
func StudioCounts(studios []string) []StudioCount {
	counts := map[string]int64{}
	for _, studio := range studios {
		counts[studio]++
	}
	out := make([]StudioCount, 0, len(counts))
	for studio, count := range counts {
		out = append(out, StudioCount{studio, count})
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Count != out[j].Count {
			return out[i].Count > out[j].Count
		}
		return out[i].Studio < out[j].Studio
	})
	return out
}
func Summarize(kitID, base string, version *designhall.DesignVersion, changes []TokenChange, consumers []BrandConsumer, hidden int64, contrast ContrastReport, warnings []string) BrandImpactResponse {
	// Keep stable input order for equal timestamps, matching Rust slice sort_by.
	consumers = append([]BrandConsumer{}, consumers...)
	sort.SliceStable(consumers, func(i, j int) bool {
		ia, ja := len(consumers[i].Affected) > 0, len(consumers[j].Affected) > 0
		if ia != ja {
			return ia
		}
		return consumers[i].Artifact.UpdatedAt.After(consumers[j].Artifact.UpdatedAt)
	})
	studios := make([]string, 0, len(consumers))
	affectedStudios := []string{}
	for _, c := range consumers {
		studios = append(studios, c.Artifact.Studio)
		if len(c.Affected) > 0 {
			affectedStudios = append(affectedStudios, c.Artifact.Studio)
		}
	}
	by, affectedBy := StudioCounts(studios), StudioCounts(affectedStudios)
	out := BrandImpactResponse{KitID: kitID, Base: base, Changes: changes, ArtifactCount: int64(len(consumers)), StudioCount: int64(len(by)), ByStudio: by, AffectedCount: int64(len(affectedStudios)), AffectedStudioCount: int64(len(affectedBy)), AffectedByStudio: affectedBy, Consumers: consumers, HiddenCount: hidden, Contrast: contrast, Warnings: warnings}
	if version != nil {
		id, seq := version.ID, version.Seq
		out.BaseVersionID = &id
		out.BaseSeq = &seq
	}
	return out
}
