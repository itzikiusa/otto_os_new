package activityhttp

import "otto/internal/activityruntime"

const trailDetailCap = activityruntime.TrailDetailCap

func capTrailDetail(v any) any { return activityruntime.CapTrailDetail(v) }
