package workgraph

import (
	"encoding/json"
	"math"
	"otto/internal/orderedjson"
	"strconv"
	"strings"
)

// The daemon unifies serde_json preserve_order. Reuse the shared source Value
// visitor for insertion order, last-wins duplicates and typed numeric identity.
func materializeValue(raw json.RawMessage) (json.RawMessage, error) {
	value, err := orderedjson.Decode(raw)
	if err != nil {
		return nil, err
	}
	out, err := orderedjson.Marshal(value)
	return json.RawMessage(out), err
}

// serde_json serializes nonfinite f64 as null and retains float identity for
// integral values. This matches the shared serde number formatter's thresholds.
type sourceFloat float64

func (v sourceFloat) MarshalJSON() ([]byte, error) {
	f := float64(v)
	if math.IsNaN(f) || math.IsInf(f, 0) {
		return []byte("null"), nil
	}
	scientific := strconv.FormatFloat(f, 'e', -1, 64)
	i := strings.IndexByte(scientific, 'e')
	exponent, _ := strconv.Atoi(scientific[i+1:])
	if exponent >= -5 && exponent <= 15 {
		fixed := strconv.FormatFloat(f, 'f', -1, 64)
		if !strings.ContainsRune(fixed, '.') {
			fixed += ".0"
		}
		return []byte(fixed), nil
	}
	exp := strconv.Itoa(exponent)
	if exponent >= 0 {
		exp = "+" + exp
	}
	return []byte(scientific[:i] + "e" + exp), nil
}

type plainWorkItem WorkItem
type plainGraphNode GraphNode
type plainSummary MissionSummary

func (v WorkItem) MarshalJSON() ([]byte, error) {
	return json.Marshal(struct {
		plainWorkItem
		Cost sourceFloat `json:"cost_so_far"`
	}{plainWorkItem(v), sourceFloat(v.CostSoFar)})
}
func (v GraphNode) MarshalJSON() ([]byte, error) {
	return json.Marshal(struct {
		plainGraphNode
		Cost sourceFloat `json:"cost_so_far"`
	}{plainGraphNode(v), sourceFloat(v.CostSoFar)})
}
func (v MissionSummary) MarshalJSON() ([]byte, error) {
	return json.Marshal(struct {
		plainSummary
		Cost sourceFloat `json:"total_cost"`
	}{plainSummary(v), sourceFloat(v.TotalCost)})
}

// An embedded WorkItem's Marshaler must not swallow the detail's sibling fields.
func (v WorkItemDetail) MarshalJSON() ([]byte, error) {
	return json.Marshal(struct {
		plainWorkItem
		Cost      sourceFloat    `json:"cost_so_far"`
		Edges     []EdgeView     `json:"edges"`
		Events    []WorkEvent    `json:"events"`
		Artifacts []WorkArtifact `json:"artifacts"`
		Approvals []WorkApproval `json:"approvals"`
		Pending   int64          `json:"pending_approvals"`
		Needs     bool           `json:"needs_approval"`
	}{plainWorkItem(v.WorkItem), sourceFloat(v.CostSoFar), v.Edges, v.Events, v.Artifacts, v.Approvals, v.PendingApprovals, v.NeedsApproval})
}
