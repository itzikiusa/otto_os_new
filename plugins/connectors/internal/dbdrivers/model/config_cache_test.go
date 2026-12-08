package model

import (
	"encoding/json"
	"testing"

	"github.com/itzikiusa/otto-plugin-connectors/internal/dbconfig"
)

func TestCacheKeyUsesPoolOwnerAndIgnoresPerOperationFlags(t *testing.T) {
	cfg := FromConfig(dbconfig.ResolvedConfig{
		Engine: Redis,
		Params: map[string]json.RawMessage{"__pool_owner": json.RawMessage(`"user:profile:1"`)},
	})
	base := cfg.CacheKey()
	for _, key := range []string{"__read_only_execution", "__mysql_local_infile_authorized", "__mongosh_authorized", "__access_scope"} {
		cfg.Params[key] = json.RawMessage(`"per-operation metadata"`)
	}
	if got := cfg.CacheKey(); got != base {
		t.Fatalf("operation flags changed pool cache identity")
	}
	cfg.Params["__pool_owner"] = json.RawMessage(`"user:profile:2"`)
	if got := cfg.CacheKey(); got == base {
		t.Fatalf("different policy owner shared pool cache identity")
	}
}
