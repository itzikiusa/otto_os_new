package sshplan

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestTunnelConfigProxyJumpRoundTripAndValidation(t *testing.T) {
	raw := json.RawMessage(`{"host":"bastion.internal","port":2222,"user":"ops","proxy_jump":"edge@outer.example:2200,inner"}`)
	cfg, err := ParseTunnelConfig(raw)
	if err != nil {
		t.Fatalf("parse tunnel config: %v", err)
	}
	if cfg.ProxyJump == nil || *cfg.ProxyJump != "edge@outer.example:2200,inner" {
		t.Fatalf("expected proxy_jump preserved, got %+v", cfg)
	}
	args, err := LocalForwardArgs(cfg, 15432, "db.internal", 5432)
	if err != nil {
		t.Fatalf("LocalForwardArgs: %v", err)
	}
	joined := strings.Join(args, " ")
	if !strings.Contains(joined, "-J edge@outer.example:2200,inner") {
		t.Fatalf("expected -J proxy_jump in args, got %v", args)
	}

	for _, bad := range []string{"-oProxyCommand=id", "hop1,-oBad=1", "hop1 hop2", "hop1,"} {
		b := bad
		badCfg := TunnelConfig{Host: "bastion.internal", Port: 22, User: "ops", ProxyJump: &b}
		if _, err := LocalForwardArgs(badCfg, 15432, "db.internal", 5432); err == nil {
			t.Fatalf("expected option-smuggling proxy_jump %q rejected", bad)
		}
	}
}
