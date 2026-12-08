package proofhttp

import (
	"encoding/json"
	"net/http"
	"otto/internal/auth"
	"otto/internal/httpjson"
	"otto/internal/orderedjson"
	"otto/internal/proof"
	"otto/internal/serdejson"
)

func evidenceFields(w http.ResponseWriter, r *http.Request, kind string) (map[string]json.RawMessage, bool) {
	fields := []httpjson.Field{{Name: "title", Kind: httpjson.String, Required: true}}
	optional := func(name string, kind serdejson.Kind) httpjson.Field {
		return httpjson.Field{Name: name, Kind: kind, Nullable: true, Default: true}
	}
	switch kind {
	case "api":
		fields = append(fields, httpjson.Field{Name: "method", Kind: httpjson.String, Required: true}, httpjson.Field{Name: "url", Kind: httpjson.String, Required: true}, httpjson.Field{Name: "status", Kind: serdejson.Uint16, Required: true}, optional("duration_ms", serdejson.Uint64), optional("request", httpjson.String), optional("response", httpjson.String))
	case "db":
		columns := optional("columns", httpjson.Array)
		columns.Element = &httpjson.Field{Kind: httpjson.String}
		fields = append(fields, optional("engine", httpjson.String), optional("query", httpjson.String), columns, optional("row_count", serdejson.Uint64), optional("sample", httpjson.String), optional("error", httpjson.String))
	case "kafka":
		fields = append(fields, httpjson.Field{Name: "topic", Kind: httpjson.String, Required: true}, optional("message_count", serdejson.Uint64), optional("sample", httpjson.String), optional("truncated", httpjson.Bool), optional("error", httpjson.String))
	}
	fields = append(fields, optional("metadata", httpjson.Value))
	return httpjson.Decode(w, r, httpjson.Schema{Name: kind + "EvidenceReq", Fields: fields})
}
func (h *Handler) evidence(w http.ResponseWriter, r *http.Request, a auth.Context, params map[string]string) {
	kind := params["evidence_kind"]
	fields, ok := evidenceFields(w, r, kind)
	if !ok {
		return
	}
	pack, err := h.packFor(r.Context(), a, params["id"], auth.Editor)
	if err != nil {
		problem(w, r, err)
		return
	}
	var metadata any
	if raw := fields["metadata"]; len(raw) > 0 && string(raw) != "null" {
		metadata, err = orderedjson.Decode(raw)
		if err != nil {
			problem(w, r, err)
			return
		}
	}
	// Decode typed fields after the source schema has rejected duplicate/null/
	// range/Unicode errors. Metadata keeps integer and ordered-Value semantics.
	raw, err := json.Marshal(fields)
	if err != nil {
		problem(w, r, err)
		return
	}
	switch kind {
	case "api":
		var input proof.APIEvidenceRequest
		err = json.Unmarshal(raw, &input)
		if err == nil {
			input.Metadata = metadata
			_, err = h.o.Service.AttachAPIEvidence(r.Context(), pack, input, a.EffectiveUser.ID)
		}
	case "db":
		var input proof.DBEvidenceRequest
		err = json.Unmarshal(raw, &input)
		if err == nil {
			input.Metadata = metadata
			_, err = h.o.Service.AttachDBEvidence(r.Context(), pack, input, a.EffectiveUser.ID)
		}
	case "kafka":
		var input proof.KafkaEvidenceRequest
		err = json.Unmarshal(raw, &input)
		if err == nil {
			input.Metadata = metadata
			_, err = h.o.Service.AttachKafkaEvidence(r.Context(), pack, input, a.EffectiveUser.ID)
		}
	}
	if err != nil {
		problem(w, r, err)
		return
	}
	pack, err = h.repo.GetPack(r.Context(), pack.ID)
	if err != nil {
		problem(w, r, err)
		return
	}
	h.respondPack(w, r, pack)
}
func (h *Handler) evidenceHandler(kind string) func(http.ResponseWriter, *http.Request, auth.Context, map[string]string) {
	return func(w http.ResponseWriter, r *http.Request, a auth.Context, p map[string]string) {
		p["evidence_kind"] = kind
		h.evidence(w, r, a, p)
	}
}
