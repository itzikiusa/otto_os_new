package apiclient

import (
	"encoding/json"
	"otto/internal/connectionsrepo"
	"strings"
	"testing"
)

func TestSourceAPITunnelConfigPortSemantics(t *testing.T) {
	for _, tc := range []struct {
		port string
		want uint16
		bad  bool
	}{
		{"", 22, false}, {`,"port":null`, 22, false}, {`,"port":""`, 22, false}, {`,"port":22`, 22, false}, {`,"port":"+22"`, 22, false}, {`,"port":0`, 0, false}, {`,"port":65535`, 65535, false},
		{`,"port":22.0`, 0, true}, {`,"port":-1`, 0, true}, {`,"port":65536`, 0, true}, {`,"port":" 22"`, 0, true}, {`,"port":"-0"`, 0, true}, {`,"port":true`, 0, true}, {`,"port":"+"`, 0, true},
	} {
		t.Run(tc.port, func(t *testing.T) {
			c := connectionsrepo.Connection{Name: "Bastion", Params: json.RawMessage(`{"host":"host.invalid","user":"fixture","identity_file":" /owned/key "` + tc.port + `}`)}
			got, err := sshConfigFromConnection(c)
			if tc.bad {
				if err == nil || err.Error() != "SSH connection 'Bastion' has an invalid port" {
					t.Fatal(got, err)
				}
				return
			}
			if err != nil || got.Host != "host.invalid" || got.User != "fixture" || got.Port != tc.want || got.IdentityFile == nil || *got.IdentityFile != " /owned/key " {
				t.Fatal(got, err)
			}
		})
	}
}
func TestSourceAPITunnelConfigRequiredFieldsAndOptionalIdentity(t *testing.T) {
	for _, tc := range []struct{ raw, want string }{
		{`{}`, "has no host"}, {`{"host":3}`, "has no host"}, {`{"host":""}`, "has no host"},
		{`{"host":"h"}`, "has no user — required to use it as an API tunnel"},
		{`{"host":"h","user":false}`, "has no user — required to use it as an API tunnel"},
	} {
		_, err := sshConfigFromConnection(connectionsrepo.Connection{Name: "Named", Params: json.RawMessage(tc.raw)})
		if err == nil || !strings.HasSuffix(err.Error(), tc.want) {
			t.Fatal(tc, err)
		}
	}
	for _, identity := range []string{`null`, `3`, `""`} {
		got, err := sshConfigFromConnection(connectionsrepo.Connection{Params: json.RawMessage(`{"host":"h","user":"u","identity_file":` + identity + `}`)})
		if err != nil || got.IdentityFile != nil {
			t.Fatal(got, err)
		}
	}
}
