package app

import "path/filepath"

// dirs::home_dir uses HOME when present and the account home when unavailable.
// Keep selection pure so tests never consult or write a real user's profile.
func desktopCrashLogPath(home string, homeErr error, accountHome func() (string, error)) string {
	if homeErr != nil || home == "" {
		var err error
		home, err = accountHome()
		if err != nil || home == "" {
			return ""
		}
	}
	return filepath.Join(home, "Library", "Logs", "Otto", "desktop-panic.log")
}
