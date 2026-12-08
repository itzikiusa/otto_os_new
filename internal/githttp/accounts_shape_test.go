package githttp

import "testing"

func TestAPIBaseShapeMatchesSourceWHATWGHostsBeforeResolution(t *testing.T) {
	for _, raw := range []string{"https://gitlab.corp", "https://10.0.0.10/gitlab", "https://[fd00::1]:8443", "https://example.invalid/a"} {
		if _, err := apiBaseURLShape(raw, false); err != nil {
			t.Errorf("allowed %s: %v", raw, err)
		}
	}
	for _, raw := range []string{"http://gitlab.corp", "https://user:token@example.invalid", "https://example.invalid?", "https://example.invalid#", "https://localhost", "https://127.0.0.1", "https://2130706433", "https://0x7f000001", "https://0177.0.0.1", "https://127.1", "https://[::ffff:127.0.0.1]"} {
		if _, err := apiBaseURLShape(raw, false); err == nil {
			t.Errorf("accepted protected URL %s", raw)
		}
	}
	if _, err := apiBaseURLShape("http://gitlab.corp", true); err != nil {
		t.Fatal(err)
	}
}
