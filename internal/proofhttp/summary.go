package proofhttp

import (
	"encoding/json"
	"fmt"
	"net/http"
	"otto/internal/auth"
	"otto/internal/chronotime"
	"otto/internal/core"
	"otto/internal/httpjson"
	"otto/internal/proof"
	"otto/internal/serdejson"
)

type SummaryRow struct {
	WorkItemKind string        `json:"work_item_kind"`
	WorkItemID   string        `json:"work_item_id"`
	ProofPackID  string        `json:"proof_pack_id"`
	Status       string        `json:"status"`
	RiskScore    uint8         `json:"risk_score"`
	DoneScore    uint8         `json:"done_score"`
	Badges       []proof.Badge `json:"badges"`
}

func (h *Handler) summary(w http.ResponseWriter, r *http.Request, a auth.Context, params map[string]string) {
	values, ok := sourceQuery(w, r, map[string]queryKind{"work_items": queryString})
	if !ok {
		return
	}
	workspace := params["id"]
	if err := h.check(r.Context(), a, workspace, auth.Viewer); err != nil {
		problem(w, r, err)
		return
	}
	var packs []proof.Pack
	var artifacts map[string][]proof.Artifact
	var err error
	if values.Has("work_items") {
		items, parseErr := parseWorkItems(values.Get("work_items"))
		if parseErr != nil {
			problem(w, r, parseErr)
			return
		}
		packs, err = h.repo.ListPacksForWorkItems(r.Context(), workspace, items)
		if err != nil {
			problem(w, r, err)
			return
		}
		ids := []string{}
		for _, p := range packs {
			ids = append(ids, p.ID)
		}
		artifacts, err = h.repo.ArtifactsMetaForPacks(r.Context(), ids)
	} else {
		packs, err = h.repo.ListPacks(r.Context(), workspace, nil, nil, nil)
		if err != nil {
			problem(w, r, err)
			return
		}
		artifacts, err = h.repo.BadgeArtifacts(r.Context(), workspace)
	}
	if err != nil {
		problem(w, r, err)
		return
	}
	rows := make([]SummaryRow, 0, len(packs))
	for _, p := range packs {
		rows = append(rows, SummaryRow{string(p.WorkItemKind), p.WorkItemID, p.ID, string(p.Status), p.RiskScore, p.DoneScore, proof.ComputeBadges(p, artifacts[p.ID])})
	}
	writeJSON(w, r, 200, struct {
		Rows []SummaryRow `json:"rows"`
	}{rows})
}
func (h *Handler) archive(w http.ResponseWriter, r *http.Request, a auth.Context, params map[string]string) {
	fields, ok := httpjson.OptionalDecode(w, r, httpjson.Schema{Name: "ArchiveSessionsReq", Fields: []httpjson.Field{{Name: "older_than_days", Kind: serdejson.Uint32, Nullable: true, Default: true}, {Name: "apply", Kind: httpjson.Bool, Default: true}}})
	if !ok {
		return
	}
	if err := h.check(r.Context(), a, params["id"], auth.Admin); err != nil {
		problem(w, r, err)
		return
	}
	days := uint32(30)
	if raw, ok := fields["older_than_days"]; ok && string(raw) != "null" {
		_ = json.Unmarshal(raw, &days)
	}
	if days < 7 {
		problem(w, r, core.Error{Kind: core.Invalid, Detail: "older_than_days must be at least 7"})
		return
	}
	delta, err := chronotime.DeltaDays(-int64(days))
	if err != nil {
		problem(w, r, err)
		return
	}
	cutoffTime, err := chronotime.Now().CheckedAdd(delta)
	if err != nil {
		problem(w, r, core.Error{Kind: core.Internal, Detail: fmt.Sprint(err)})
		return
	}
	cutoff := cutoffTime.RFC3339()
	matched, err := h.repo.ArchiveStaleSessionPacks(r.Context(), params["id"], cutoff, false)
	if err != nil {
		problem(w, r, err)
		return
	}
	apply := false
	if flag := httpjson.BoolField(fields, "apply"); flag != nil {
		apply = *flag
	}
	var archived uint64
	if apply && matched > 0 {
		archived, err = h.repo.ArchiveStaleSessionPacks(r.Context(), params["id"], cutoff, true)
		if err != nil {
			problem(w, r, err)
			return
		}
	}
	writeJSON(w, r, 200, map[string]any{"applied": apply, "older_than_days": days, "cutoff": cutoff, "matched": matched, "archived": archived})
}
