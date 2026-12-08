package memory

import "math"

type MemoryPatch struct {
	Title      *string   `json:"title"`
	Body       *string   `json:"body"`
	Tags       *[]string `json:"tags"`
	Entities   *[]string `json:"entities"`
	Confidence *float32  `json:"confidence"`
	Salience   *float32  `json:"salience"`
	Active     *bool     `json:"active"`
}
type MemoryLink struct {
	SrcID     string  `json:"src_id"`
	DstID     string  `json:"dst_id"`
	Rel       string  `json:"rel"`
	Weight    float32 `json:"weight"`
	Certainty *string `json:"certainty"`
}

func finitePointer(v *float32) *float32 {
	if v != nil && (math.IsInf(float64(*v), 0) || math.IsNaN(float64(*v))) {
		return nil
	}
	return v
}
func normalizeRemoteNew(n *NewMemory) {
	if n.Scope == "" {
		n.Scope = Workspace
	}
	if n.Entities == nil {
		n.Entities = []string{}
	}
	if n.Tags == nil {
		n.Tags = []string{}
	}
	if n.Refs == nil {
		n.Refs = []MemoryRef{}
	}
	n.Confidence = finitePointer(n.Confidence)
	n.Salience = finitePointer(n.Salience)
}
