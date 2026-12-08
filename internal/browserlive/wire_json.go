package browserlive

import "otto/internal/orderedjson"

// Viewport preserves serde's f64 spelling when nested in a state frame.
func (v Viewport) MarshalJSON() ([]byte, error) {
	o := orderedjson.New()
	o.Set("width", v.Width)
	o.Set("height", v.Height)
	o.Set("device_scale_factor", v.DeviceScaleFactor)
	return orderedjson.Marshal(o)
}
func (v LiveSessionInfo) MarshalJSON() ([]byte, error) {
	o := orderedjson.New()
	for _, e := range []struct {
		k string
		v any
	}{
		{"tab_id", v.TabID}, {"workspace_id", v.WorkspaceID}, {"owner_id", v.OwnerID}, {"engine", v.Engine}, {"build", v.Build}, {"version", v.Version}, {"profile", v.Profile}, {"headed", v.Headed}, {"state", v.State}, {"url", v.URL}, {"title", v.Title}, {"loading", v.Loading}, {"can_go_back", v.CanGoBack}, {"can_go_forward", v.CanGoForward}, {"viewport", v.Viewport}, {"controller", v.Controller}, {"controller_user_id", v.ControllerUserID}, {"viewers", v.Viewers}, {"created_at", v.CreatedAt}, {"last_activity_at", v.LastActivityAt},
	} {
		o.Set(e.k, e.v)
	}
	return orderedjson.Marshal(o)
}
