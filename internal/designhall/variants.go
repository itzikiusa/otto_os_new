package designhall

import (
	"context"
	"encoding/json"
	"fmt"
	"otto/internal/core"
	"otto/internal/orderedjson"
	"otto/internal/rustdebug"
	"sort"
	"strconv"
	"strings"
)

const VariantPrefix = "variant/"
const MaxVariants = 4

func VariantBranchName(run string, k uint64) string {
	return fmt.Sprintf("%s%s/%d", VariantPrefix, run, k)
}
func VariantRunPrefix(run string) string { return VariantPrefix + run + "/" }
func ParseVariantBranch(branch string) (string, uint64, bool) {
	rest, ok := strings.CutPrefix(branch, VariantPrefix)
	if !ok {
		return "", 0, false
	}
	i := strings.LastIndexByte(rest, '/')
	if i <= 0 || strings.Contains(rest[:i], "/") {
		return "", 0, false
	}
	// Rust's usize parser accepts a single leading plus, but no whitespace.
	n, e := strconv.ParseUint(strings.TrimPrefix(rest[i+1:], "+"), 10, 64)
	if e != nil || n == 0 {
		return "", 0, false
	}
	return rest[:i], n, true
}
func VariantDirection(v DesignVersion) *string {
	p, e := orderedjson.Decode(v.Provenance)
	if e != nil {
		return nil
	}
	d, ok := get(get(p, "assist"), "direction").(string)
	if !ok {
		return nil
	}
	return &d
}

type AcceptOutcome struct {
	Saved    SaveResult      `json:"saved"`
	RunID    string          `json:"run_id"`
	Accepted DesignVersion   `json:"accepted"`
	Rejected []DesignVersion `json:"rejected"`
}

// CommitVariant holds the actual blob reference fence through side-version SQL
// commit. Side versions deliberately do not update main, work files or links.
func (s *Service) CommitVariant(ctx context.Context, a DesignArtifact, b []byte, run string, k uint64, base *string, author Author, message string, provenance json.RawMessage) (DesignVersion, error) {
	spec := Spec(a.Format)
	if spec == nil {
		return DesignVersion{}, formatError(a.Format)
	}
	if e := ValidateContent(*spec, b); e != nil {
		return DesignVersion{}, e
	}
	if k == 0 || k > MaxVariants {
		return DesignVersion{}, invalidContent(fmt.Sprintf("variant index must be 1..=%d", MaxVariants))
	}
	if !inStrings(author.Kind, authorKinds) {
		return DesignVersion{}, invalidContent("unknown author kind " + rustdebug.Quote(author.Kind))
	}
	p, e := BoundJSON(provenance, MaxProvenanceBytes, "provenance")
	if e != nil {
		return DesignVersion{}, e
	}
	guard, e := s.blobs.ReferenceGuard(ctx)
	if e != nil {
		return DesignVersion{}, e
	}
	defer guard.Release()
	sha, e := s.blobs.Put(ctx, b)
	if e != nil {
		return DesignVersion{}, e
	}
	return s.store.InsertSideVersion(ctx, NewVersion{ArtifactID: a.ID, BlobSHA256: sha, SizeBytes: int64(len(b)), Kind: "agent", Branch: VariantBranchName(run, k), AuthorKind: author.Kind, AuthorID: author.ID, SessionID: author.SessionID, Message: takeChars(strings.TrimSpace(message), 2000), Provenance: p}, base)
}
func (s *Service) VariantVersions(ctx context.Context, artifact, run string) ([]DesignVersion, error) {
	out, e := s.store.VersionsOnBranchPrefix(ctx, artifact, VariantRunPrefix(run))
	if e != nil {
		return nil, e
	}
	sort.SliceStable(out, func(i, j int) bool {
		_, a, ok := ParseVariantBranch(out[i].Branch)
		if !ok {
			a = ^uint64(0)
		}
		_, b, ok := ParseVariantBranch(out[j].Branch)
		if !ok {
			b = ^uint64(0)
		}
		return a < b
	})
	return out, nil
}
func (s *Service) AcceptedRuns(ctx context.Context, artifact string) ([]string, error) {
	kind := "variant_accepted"
	signals, e := s.store.ListSignals(ctx, nil, &artifact, &kind, nil, 1000)
	if e != nil {
		return nil, e
	}
	out := []string{}
	for _, sig := range signals {
		p, e := orderedjson.Decode(sig.Payload)
		if e != nil {
			continue
		}
		if run, ok := get(p, "run_id").(string); ok {
			out = append(out, run)
		}
	}
	return out, nil
}
func (s *Service) AcceptVariant(ctx context.Context, artifact, selector string, actor Author, force bool) (AcceptOutcome, error) {
	a, e := s.store.RequireArtifact(ctx, artifact)
	if e != nil {
		return AcceptOutcome{}, e
	}
	v, e := s.ResolveVersion(ctx, a, selector)
	if e != nil {
		return AcceptOutcome{}, e
	}
	run, k, ok := ParseVariantBranch(v.Branch)
	if !ok {
		return AcceptOutcome{}, invalidContent(fmt.Sprintf("version %s is not a variant (branch %s)", v.ID, v.Branch))
	}
	accepted, e := s.AcceptedRuns(ctx, a.ID)
	if e != nil {
		return AcceptOutcome{}, e
	}
	if inStrings(run, accepted) {
		return AcceptOutcome{}, core.Error{Kind: core.Conflict, Detail: "a variant of run " + run + " was already accepted"}
	}
	head := a.HeadVersionID
	same := head == nil && v.ParentVersionID == nil || head != nil && v.ParentVersionID != nil && *head == *v.ParentVersionID
	if !force && !same {
		return AcceptOutcome{}, core.Error{Kind: core.Conflict, Detail: fmt.Sprintf("main moved since the variants were generated (head %s, variants drawn on %s); re-run the variants or accept with force", variantHead(head), variantHead(v.ParentVersionID))}
	}
	b, e := s.blobs.Get(ctx, v.BlobSHA256)
	if e != nil {
		return AcceptOutcome{}, e
	}
	p, _ := orderedjson.Decode(v.Provenance)
	o := obj(p)
	if o == nil {
		o = orderedjson.New()
	}
	record := orderedjson.New()
	record.Set("version_id", v.ID)
	record.Set("run_id", run)
	record.Set("k", k)
	record.Set("seq", v.Seq)
	record.Set("accepted_by", actor.ID)
	o.Set("accepted_variant", record)
	raw, _ := orderedjson.Marshal(o)
	raw, e = BoundJSON(raw, MaxProvenanceBytes, "provenance")
	if e != nil {
		minimal := orderedjson.New()
		minimal.Set("version_id", v.ID)
		minimal.Set("run_id", run)
		minimal.Set("k", k)
		fallback := orderedjson.New()
		fallback.Set("accepted_variant", minimal)
		raw, _ = orderedjson.Marshal(fallback)
	}
	first := strings.TrimSpace(strings.SplitN(v.Message, "\n", 2)[0])
	msg := fmt.Sprintf("Accepted variant %d", k)
	if first != "" {
		msg += ": " + first
	}
	base := ""
	if head != nil {
		base = *head
	}
	saved, e := s.CommitBytes(ctx, a, b, SaveOptions{Base: &base, Kind: "agent", Author: Author{Kind: "agent", ID: actor.ID, SessionID: v.SessionID}, Message: msg, Provenance: raw, Force: true, Validate: true, Change: "content"})
	if e != nil {
		return AcceptOutcome{}, e
	}
	versions, e := s.VariantVersions(ctx, a.ID, run)
	if e != nil {
		return AcceptOutcome{}, e
	}
	rejected := []DesignVersion{}
	ids := []string{}
	for _, r := range versions {
		if r.ID != v.ID {
			rejected = append(rejected, r)
			ids = append(ids, r.ID)
		}
	}
	acceptedPayload := orderedjson.New()
	acceptedPayload.Set("run_id", run)
	acceptedPayload.Set("k", k)
	acceptedPayload.Set("direction", VariantDirection(v))
	acceptedPayload.Set("format", a.Format)
	acceptedPayload.Set("main_version_id", saved.Version.ID)
	acceptedPayload.Set("rejected_version_ids", ids)
	payload, _ := orderedjson.Marshal(acceptedPayload)
	_, _ = s.recordSignalRow(ctx, NewSignal{WorkspaceID: a.WorkspaceID, ArtifactID: a.ID, VersionID: &v.ID, Kind: "variant_accepted", ActorKind: actor.Kind, ActorID: actor.ID, SessionID: v.SessionID, Payload: payload})
	for _, r := range rejected {
		var index *uint64
		if _, n, ok := ParseVariantBranch(r.Branch); ok {
			index = &n
		}
		rejectedPayload := orderedjson.New()
		rejectedPayload.Set("run_id", run)
		rejectedPayload.Set("k", index)
		rejectedPayload.Set("direction", VariantDirection(r))
		rejectedPayload.Set("format", a.Format)
		rejectedPayload.Set("chosen_version_id", v.ID)
		payload, _ = orderedjson.Marshal(rejectedPayload)
		_, _ = s.recordSignalRow(ctx, NewSignal{WorkspaceID: a.WorkspaceID, ArtifactID: a.ID, VersionID: &r.ID, Kind: "variant_rejected", ActorKind: actor.Kind, ActorID: actor.ID, SessionID: r.SessionID, Payload: payload})
	}
	return AcceptOutcome{Saved: saved, RunID: run, Accepted: v, Rejected: rejected}, nil
}
func variantHead(p *string) string {
	if p == nil {
		return "(none)"
	}
	return *p
}
