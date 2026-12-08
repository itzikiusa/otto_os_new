//go:build otto_desktop_telemetry_probe

package telemetrycollector

import (
	"context"
	"errors"
	"otto/internal/processidentity"
	usageSampler "otto/internal/usage/sampler"
	"path/filepath"
	"sort"
	"strings"
)

// These readonly diagnostics exist only in the explicit native acceptance binary.
// No PID-selected capture, issuer or process-selection override is exposed.
type NativeCohortProcess struct {
	Label     string
	Identity  processidentity.Basic
	Coalition uint64
	Snapshot  usageSampler.ProcessResourceSnapshot
	Present   bool
}
type NativeCohortCandidate struct {
	Identity         processidentity.Basic
	SourceLabel      string
	SourceExecutable string
	SameUID          bool
	SourcePathPrefix bool
	PathCanonical    bool
	Coalition        uint64
	CoalitionPresent bool
	Reason           string
	Error            string `json:",omitempty"`
}
type NativeCohortObservation struct {
	Inspector           *processidentity.Inspector `json:"-"`
	Host                usageSampler.ProcessResourceSnapshot
	Coalition           uint64
	Children            []NativeCohortProcess
	Candidates          []NativeCohortCandidate
	CandidatesTruncated bool
}

func (r *DesktopRegistration) ObserveNativeCohort(ctx context.Context) (NativeCohortObservation, error) {
	empty := NativeCohortObservation{}
	if err := ctx.Err(); err != nil {
		return empty, err
	}
	ownedContext, release, admissionErr := r.beginSample(ctx)
	if admissionErr != nil {
		return empty, errors.New("native registration is revoked")
	}
	defer release()
	ctx = ownedContext
	targets, err := r.discover(ctx)
	if err != nil {
		return empty, err
	}
	host, err := r.owner.Identity(ctx, r.inspector)
	if err != nil {
		return empty, err
	}
	if !sameDesktopIdentity(host, r.identity) {
		return empty, processidentity.ErrChanged
	}
	coalition, present, err := r.raw.ResourceCoalition(ctx, host)
	if err != nil {
		return empty, err
	}
	if !present || coalition == 0 {
		return empty, errors.New("native host coalition unavailable")
	}
	snapshot, present, err := r.raw.Snapshot(ctx, host)
	if err != nil {
		return empty, err
	}
	if !present || !sameDesktopIdentity(snapshot.Identity, host) {
		return empty, errors.New("native host resource snapshot unavailable")
	}
	out := NativeCohortObservation{Inspector: r.inspector, Host: snapshot, Coalition: coalition}
	for _, target := range targets {
		if err = ctx.Err(); err != nil {
			return empty, err
		}
		childCoalition, ok, e := r.raw.ResourceCoalition(ctx, target.identity)
		if e != nil {
			return empty, e
		}
		if !ok || childCoalition != coalition {
			return empty, processidentity.ErrChanged
		}
		raw, ok, e := r.raw.Snapshot(ctx, target.identity)
		if e != nil {
			return empty, e
		}
		if ok && !sameDesktopIdentity(raw.Identity, target.identity) {
			return empty, processidentity.ErrChanged
		}
		// Preserve an unavailable raw sample explicitly instead of inventing zero
		// resource measurements or silently erasing a selected source identity.
		out.Children = append(out.Children, NativeCohortProcess{Label: target.label, Identity: cloneDesktopIdentity(target.identity), Coalition: childCoalition, Snapshot: raw, Present: ok})
	}

	// This extra metadata enumeration is diagnostic-only. It never contributes a
	// target to discover(), changes the production cache or reads argv/env/content.
	all, e := r.reader.ListBasic(ctx)
	if e != nil {
		return empty, e
	}
	sort.Slice(all, func(i, j int) bool { return all[i].PID < all[j].PID })
	for _, candidate := range all {
		if candidate.Executable == nil {
			continue
		}
		path := *candidate.Executable
		if !strings.HasPrefix(filepath.Base(path), "com.apple.WebKit.") && !strings.Contains(path, "/WebKit.framework/") {
			continue
		}
		if len(out.Candidates) >= 32 {
			out.CandidatesTruncated = true
			break
		}
		c := NativeCohortCandidate{Identity: cloneDesktopIdentity(candidate), SourceLabel: desktopLabel(candidate, host), SourceExecutable: desktopSourceExecutable(path, desktopWebKitRoot), SameUID: candidate.RealUID != nil && host.RealUID != nil && *candidate.RealUID == *host.RealUID, SourcePathPrefix: strings.HasPrefix(path, "/System/Library/Frameworks/WebKit.framework/"), PathCanonical: filepath.Clean(path) == path, Reason: "source-classifier-rejected"}
		// Only own-UID WK candidates get raw coalition reads; rejected metadata is
		// evidence only, never permission to sample a different user's process.
		if c.SameUID {
			c.Coalition, c.CoalitionPresent, e = r.raw.ResourceCoalition(ctx, candidate)
			if e != nil {
				c.Error = e.Error()
			}
		}
		if c.SourceLabel != "" {
			switch {
			case e != nil:
				c.Reason = "resource-coalition-read-error"
			case !c.CoalitionPresent:
				c.Reason = "resource-coalition-unavailable"
			case c.Coalition != coalition:
				c.Reason = "resource-coalition-mismatch"
			default:
				c.Reason = "source-eligible-not-in-current-discovery"
				for _, target := range targets {
					if sameDesktopIdentity(target.identity, candidate) {
						c.Reason = "selected"
						break
					}
				}
			}
		}
		out.Candidates = append(out.Candidates, c)
	}
	after, err := r.owner.Identity(ctx, r.inspector)
	if err != nil {
		return empty, err
	}
	if !sameDesktopIdentity(after, host) || !r.valid() {
		return empty, processidentity.ErrChanged
	}
	if err = ctx.Err(); err != nil {
		return empty, err
	}
	return out, nil
}
