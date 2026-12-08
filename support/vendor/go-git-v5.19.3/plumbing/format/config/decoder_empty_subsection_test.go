package config

import (
	"strings"
	"testing"
)

func TestStrictSubsectionCompatibilityRetainsPriorCallbacksAndNativeError(t *testing.T) {
	cfg := New()
	err := NewDecoder(strings.NewReader("[before]\nkey=prior\n[remote \"\"]\nkey=invalid\n")).Decode(cfg)
	if err == nil || err.Error() != "3:9: empty subsection name" {
		t.Fatal(err)
	}
	if cfg.Section("before").Option("key") != "prior" || cfg.HasSection("remote") {
		t.Fatal("invalid header reached decoder or prior callback changed", cfg)
	}
}
