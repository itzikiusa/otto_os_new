// Package idleprobe is a read-only, explicitly selected installed qualification observer.
// It never reads arguments/environment, spawns, signals, or grants process ownership.
package idleprobe

import (
	"context"
	"errors"
	"otto/internal/processidentity"
	"otto/internal/usage/sampler"
	"sort"
	"time"
)

type Reader interface {
	InspectBasic(context.Context, processidentity.PID) (*processidentity.Basic, error)
	ListBasic(context.Context) ([]processidentity.Basic, error)
}
type Resources interface {
	Snapshot(context.Context, processidentity.Basic) (sampler.ProcessResourceSnapshot, bool, error)
	ResourceCoalition(context.Context, processidentity.Basic) (uint64, bool, error)
}
type Extra struct{ PhysicalFootprint, ReadBytes, WriteBytes uint64 }
type Extras interface {
	Read(context.Context, processidentity.Basic) (Extra, error)
}
type Root struct {
	Label    string
	Identity processidentity.Basic
}
type Member struct {
	Label                                                   string
	Identity                                                processidentity.Basic
	RSSBytes, PhysicalFootprintBytes, ReadBytes, WriteBytes uint64
	CPUSeconds                                              float64
}
type Sample struct {
	At                               time.Time
	Observer                         *sampler.ProcessResourceSnapshot
	Members                          []Member
	RSSBytes, PhysicalFootprintBytes uint64
	CPUPercent                       *float64
	ReadDelta, WriteDelta            uint64
	NewMembers                       int
	Departed                         []processidentity.Basic
}
type Probe struct {
	reader   Reader
	raw      Resources
	extras   Extras
	roots    []Root
	label    func(processidentity.Basic, processidentity.Basic) string
	previous *Sample
}

func Same(a, b processidentity.Basic) bool {
	return a.PID != 0 && a.PID == b.PID && a.Birth == b.Birth && !a.Zombie && !b.Zombie && a.RealUID != nil && b.RealUID != nil && *a.RealUID == *b.RealUID && a.Executable != nil && b.Executable != nil && *a.Executable == *b.Executable
}
func New(r Reader, s Resources, e Extras, roots []Root, label func(processidentity.Basic, processidentity.Basic) string) (*Probe, error) {
	if r == nil || s == nil || e == nil || label == nil || len(roots) != 2 || roots[0].Label != "desktop" || roots[1].Label != "daemon" || roots[0].Identity.PID == roots[1].Identity.PID {
		return nil, errors.New("two distinct selected desktop/daemon roots required")
	}
	for _, v := range roots {
		if !Same(v.Identity, v.Identity) {
			return nil, errors.New("complete live root identity required")
		}
	}
	return &Probe{reader: r, raw: s, extras: e, roots: roots, label: label}, nil
}
func (p *Probe) check(ctx context.Context, want processidentity.Basic) error {
	if e := ctx.Err(); e != nil {
		return e
	}
	b, e := p.reader.InspectBasic(ctx, want.PID)
	if e != nil {
		return e
	}
	if b == nil || !Same(*b, want) {
		return processidentity.ErrChanged
	}
	return nil
}
func (p *Probe) Sample(ctx context.Context, at time.Time) (Sample, error) {
	out := Sample{At: at}
	for _, r := range p.roots {
		if e := p.check(ctx, r.Identity); e != nil {
			return out, e
		}
	}
	host := p.roots[0].Identity
	coal, ok, e := p.raw.ResourceCoalition(ctx, host)
	if e != nil {
		return out, e
	}
	if !ok || coal == 0 {
		return out, errors.New("actual desktop coalition missing")
	}
	all, e := p.reader.ListBasic(ctx)
	if e != nil {
		return out, e
	}
	selected := map[processidentity.PID]Root{}
	for _, r := range p.roots {
		selected[r.Identity.PID] = r
	}
	// Admit only an actual current parent chain rooted in either selected incarnation.
	for changed := true; changed; {
		changed = false
		for _, b := range all {
			if _, ok := selected[b.PID]; ok {
				continue
			}
			parent, ok := selected[b.PPID]
			if !ok || b.Zombie || b.RealUID == nil || *b.RealUID != *host.RealUID || b.Executable == nil {
				continue
			}
			if e := p.check(ctx, parent.Identity); e != nil {
				return out, e
			}
			if e := p.check(ctx, b); e != nil {
				continue
			}
			selected[b.PID] = Root{"descendant", b}
			changed = true
		}
	}
	webkit := 0
	for _, b := range all {
		if b.PID == p.roots[0].Identity.PID || b.PID == p.roots[1].Identity.PID {
			continue
		}
		label := p.label(b, host)
		if label == "" {
			continue
		}
		c, ok, e := p.raw.ResourceCoalition(ctx, b)
		if e != nil || !ok || c != coal {
			continue
		}
		webkit++
		if webkit > 15 {
			return out, errors.New("source WebKit cohort exceeds source15child cap; incomplete measurement")
		}
		selected[b.PID] = Root{label, b}
	}
	ids := make([]int, 0, len(selected))
	for id := range selected {
		ids = append(ids, int(id))
	}
	sort.Ints(ids)
	for _, id := range ids {
		r := selected[processidentity.PID(id)]
		if e := p.check(ctx, r.Identity); e != nil {
			return out, e
		}
		s, ok, e := p.raw.Snapshot(ctx, r.Identity)
		if e != nil {
			return out, e
		}
		if !ok || !Same(s.Identity, r.Identity) || !s.Process.Present || !s.ClockValid || s.Clock.TimebaseDenom == 0 {
			return out, errors.New("selected member resource read unavailable")
		}
		extra, e := p.extras.Read(ctx, r.Identity)
		if e != nil {
			return out, e
		}
		if e = p.check(ctx, r.Identity); e != nil {
			return out, e
		}
		m := Member{Label: r.Label, Identity: r.Identity, RSSBytes: s.Process.ResidentBytes, PhysicalFootprintBytes: extra.PhysicalFootprint, ReadBytes: extra.ReadBytes, WriteBytes: extra.WriteBytes, CPUSeconds: (float64(s.Process.TotalUser) + float64(s.Process.TotalSystem)) * float64(s.Clock.TimebaseNumer) / float64(s.Clock.TimebaseDenom) / 1e9}
		out.Members = append(out.Members, m)
		out.RSSBytes += m.RSSBytes
		out.PhysicalFootprintBytes += m.PhysicalFootprintBytes
	}
	for _, r := range p.roots {
		if e := p.check(ctx, r.Identity); e != nil {
			return out, e
		}
	}
	if p.previous != nil {
		elapsed := at.Sub(p.previous.At).Seconds()
		if elapsed <= 0 {
			return out, errors.New("nonpositive sample interval")
		}
		delta := 0.0
		for _, m := range out.Members {
			found := false
			for _, old := range p.previous.Members {
				if Same(m.Identity, old.Identity) {
					found = true
					if m.CPUSeconds < old.CPUSeconds || m.ReadBytes < old.ReadBytes || m.WriteBytes < old.WriteBytes {
						return out, errors.New("native resource counter regressed")
					}
					delta += m.CPUSeconds - old.CPUSeconds
					out.ReadDelta += m.ReadBytes - old.ReadBytes
					out.WriteDelta += m.WriteBytes - old.WriteBytes
					break
				}
			}
			if !found {
				out.NewMembers++
			}
		}
		for _, old := range p.previous.Members {
			found := false
			for _, m := range out.Members {
				if Same(old.Identity, m.Identity) {
					found = true
					break
				}
			}
			if !found {
				out.Departed = append(out.Departed, old.Identity)
			}
		}
		if out.NewMembers == 0 && len(out.Departed) == 0 {
			v := delta / elapsed * 100
			out.CPUPercent = &v
		}
	}
	copy := out
	p.previous = &copy
	return out, nil
}
