package secrets

import (
	"encoding/hex"
	"testing"
)

// Independent Node/OpenSSL AES-256-GCM fixture: key00..1f, nonce00..0b,
// AAD OTTOSEC1. This confirms framing/AAD/tag compatibility beyond self-roundtrip.
func TestIndependentAESGCMFixture(t *testing.T) {
	b, e := hex.DecodeString("4f54544f53454331000102030405060708090a0b3c20b574ab8bef7aaf7bb5fbd09a0b1aeca4e316dc593a1148139ca7274b22cf0e6a3cc8b9de165061626d954da513c7")
	if e != nil {
		t.Fatal(e)
	}
	var k MasterKey
	for i := range k {
		k[i] = byte(i)
	}
	m, e := Unseal(k, b)
	if e != nil || m["conn-a"] != "password" || m["empty"] != "" || len(m) != 2 {
		t.Fatal("fixture incompatible", e)
	}
}
