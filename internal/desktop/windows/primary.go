package windows

// PrimaryLabel mirrors source windows::primary_window: main, then a focused
// app window, then any registry host, then any app window. Panels, invitations,
// hosted rooms and native browser/pane auxiliaries never become fallback hosts.
func PrimaryLabel(live []Window) string {
	for _, view := range live {
		if view.Label == "main" {
			return view.Label
		}
	}
	for _, view := range live {
		if IsApp(view.Label) && view.Focused {
			return view.Label
		}
	}
	for _, view := range live {
		if IsRegistry(view.Label) {
			return view.Label
		}
	}
	for _, view := range live {
		if IsApp(view.Label) {
			return view.Label
		}
	}
	return ""
}
