package improve

import (
	"context"
	"encoding/json"
	"os"
	"otto/internal/chronotime"
	"otto/internal/orderedjson"
	"otto/internal/serdejson"
	"otto/internal/sessionmanager"
	"otto/internal/sessionmodel"
	"otto/internal/transcript"
	"strings"
)

type evidenceBatch struct {
	Digest     *SessionDigest
	Checkpoint json.RawMessage
}

func decodeEvidenceCheckpoint(raw json.RawMessage) evidenceCheckpoint {
	fallback := evidenceCheckpoint{Skills: []string{}}
	// Source receives an already materialized Value: repeated keys have already
	// collapsed, and then any typed checkpoint failure resets the whole cursor.
	value, err := orderedjson.Decode(raw)
	if err != nil {
		return fallback
	}
	canonical, err := orderedjson.Marshal(value)
	if err != nil {
		return fallback
	}
	fields, parseErr := serdejson.Parse(canonical, serdejson.Schema{Name: "Checkpoint", Fields: []serdejson.Field{
		{Name: "path", Kind: serdejson.String, Default: true}, {Name: "identity", Kind: serdejson.String, Default: true}, {Name: "modified", Kind: serdejson.String, Default: true},
		{Name: "file_len", Kind: serdejson.Uint64, Default: true}, {Name: "offset", Kind: serdejson.Uint64, Default: true}, {Name: "anchor", Kind: serdejson.String, Default: true},
		{Name: "trail_id", Kind: serdejson.String, Default: true, Nullable: true}, {Name: "skills", Kind: serdejson.Array, Default: true, Element: &serdejson.Field{Kind: serdejson.String}},
	}})
	if parseErr != nil {
		return fallback
	}
	encoded, err := json.Marshal(fields)
	if err != nil {
		return fallback
	}
	c := fallback
	if err = json.Unmarshal(encoded, &c); err != nil {
		return fallback
	}
	return c
}
func evidenceMeta(row sessionmodel.Session) map[string]json.RawMessage {
	var m map[string]json.RawMessage
	_ = json.Unmarshal(row.Meta, &m)
	return m
}
func evidenceString(m map[string]json.RawMessage, key, fallback string) string {
	var s string
	if err := json.Unmarshal(m[key], &s); err == nil && string(m[key]) != "null" {
		return s
	}
	return fallback
}
func (e *Engine) resolveEvidencePath(row sessionmodel.Session, persisted *string, dataDir string) *string {
	if persisted != nil {
		if info, err := os.Stat(*persisted); err == nil && info.Mode().IsRegular() {
			s := *persisted
			return &s
		}
	}
	meta := evidenceMeta(row)
	provider := evidenceString(meta, "nested_provider", row.Provider)
	cwd := evidenceString(meta, "nested_cwd", row.CWD)
	var value any
	_ = json.Unmarshal(row.Meta, &value)
	accounts := transcript.JoinPath(dataDir, "provider-accounts")
	roots := e.roots.ForSession(value, e.o.Home, &accounts, &dataDir)
	path, why := sessionmanager.TranscriptPathIn(roots, provider, cwd, row.ProviderSessionID)
	if why != nil {
		return nil
	}
	return &path
}
func (e *Engine) collectEvidence(ctx context.Context, row sessionmodel.Session, previous json.RawMessage, lookbackHours uint32) (evidenceBatch, error) {
	checkpoint := decodeEvidenceCheckpoint(previous)
	meta := evidenceMeta(row)
	providerName := evidenceString(meta, "nested_provider", row.Provider)
	d := SessionDigest{SessionID: row.ID, Title: row.Title + " [" + providerName + "]", SkillsUsed: []string{}}
	if provider := transcript.ParseProvider(providerName); provider != nil && *provider != transcript.ProviderAgy {
		persisted, err := e.sessions.TranscriptPath(ctx, row.ID)
		if err != nil {
			return evidenceBatch{}, err
		}
		dataDir := "."
		if parent := transcript.ParentPath(e.o.LibraryRoot); parent != nil {
			dataDir = *parent
		}
		if path := e.resolveEvidencePath(row, persisted, dataDir); path != nil {
			// Source intentionally treats locator/read failures as absent transcript
			// evidence; actual repository failures still propagate.
			if body, next, err := readEvidenceDelta(*path, checkpoint); err == nil {
				checkpoint = next
				d = DigestForProvider(row.ID, d.Title, *provider, body)
			}
		}
	}
	if lookbackHours < 1 {
		lookbackHours = 1
	}
	delta, err := chronotime.DeltaSeconds(-int64(lookbackHours) * 3600)
	if err != nil {
		return evidenceBatch{}, err
	}
	since, err := chronotime.Now().CheckedAdd(delta)
	if err != nil {
		return evidenceBatch{}, err
	}
	trail, err := e.repo.learningTrail(ctx, row.ID, checkpoint.TrailID, since.RFC3339())
	if err != nil {
		return evidenceBatch{}, err
	}
	for _, entry := range trail {
		id := entry.ID
		checkpoint.TrailID = &id
		if entry.Kind == "skill" {
			addSkill(&d.SkillsUsed, entry.Summary)
		} else if !strings.Contains(d.Text, entry.Summary) {
			CollectSkillMentions(entry.Summary, &d.SkillsUsed)
			appendRecent(&d.Text, "\nUSER "+entry.Kind+": "+entry.Summary)
			d.Turns++
		}
	}
	for _, skill := range checkpoint.Skills {
		addSkill(&d.SkillsUsed, skill)
	}
	safe := []string{}
	for _, name := range d.SkillsUsed {
		if safeEvidenceSkill(name) {
			safe = append(safe, name)
		}
	}
	if len(safe) > 64 {
		safe = safe[:64]
	}
	d.SkillsUsed = safe
	checkpoint.Skills = append([]string{}, safe...)
	raw, err := json.Marshal(checkpoint)
	if err != nil {
		return evidenceBatch{}, err
	}
	batch := evidenceBatch{Checkpoint: raw}
	if strings.TrimSpace(d.Text) != "" || d.ToolErrors > 0 {
		batch.Digest = &d
	}
	return batch, nil
}
func safeEvidenceSkill(name string) bool {
	if len(name) == 0 || len(name) > 200 {
		return false
	}
	for _, c := range []byte(name) {
		if !(c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || c == '-' || c == '_') {
			return false
		}
	}
	return true
}
