package dbviewer

import (
	"encoding/json"
	"otto/internal/connectionsrepo"
	"testing"
)

func TestCredentialProfilesStripOnlyTopLevelCredentialsAndCompareJSONExactly(t *testing.T) {
	base := connectionsrepo.Connection{Kind: connectionsrepo.Postgres, Params: json.RawMessage(`{"host":"fixture.invalid","port":5432,"database":"app","user":"owner","password":"fixture-one","ssh":{"username":"bastion","host":"jump.invalid"},"tls":{"verify":true},"large":9007199254740993}`)}
	compatible := base
	compatible.Params = json.RawMessage(`{"large":9007199254740993,"tls":{"verify":true},"ssh":{"host":"jump.invalid","username":"bastion"},"password":"fixture-two","username":"reader","database":"app","port":5432,"host":"fixture.invalid"}`)
	mustOK(t, requireCompatibleCredential(base, compatible))
	for name, params := range map[string]string{
		"host":              `{"host":"elsewhere.invalid"}`,
		"nested-credential": `{"host":"fixture.invalid","port":5432,"database":"app","ssh":{"username":"other","host":"jump.invalid"},"tls":{"verify":true},"large":9007199254740993}`,
		"large-number":      `{"host":"fixture.invalid","port":5432,"database":"app","ssh":{"username":"bastion","host":"jump.invalid"},"tls":{"verify":true},"large":9007199254740992}`,
		"tls":               `{"host":"fixture.invalid","port":5432,"database":"app","ssh":{"username":"bastion","host":"jump.invalid"},"tls":{"verify":false},"large":9007199254740993}`,
	} {
		t.Run(name, func(t *testing.T) {
			candidate := compatible
			candidate.Params = json.RawMessage(params)
			if e := requireCompatibleCredential(base, candidate); e == nil {
				t.Fatal("endpoint/configuration mismatch accepted")
			}
		})
	}
	wrongKind := compatible
	wrongKind.Kind = connectionsrepo.Mysql
	if e := requireCompatibleCredential(base, wrongKind); e == nil {
		t.Fatal("engine mismatch accepted")
	}
}
