package secrets

import (
	"runtime"
	"testing"
)

func TestCapturedOptionsRetainSourcePlaintextProductionGuard(t *testing.T) {
	values := map[string]string{"OTTO_SECRETS": "file", "OTTO_SECRETS_ALLOW_PLAINTEXT": "1"}
	o := OptionsFromLookup(func(k string) (string, bool) { v, ok := values[k]; return v, ok })
	if o.Mode != "file" || !o.AllowPlaintext || o.Strict != (releaseBuild && runtime.GOOS == "darwin") {
		t.Fatal(o)
	}
	values["OTTO_SECRETS_ALLOW_PLAINTEXT"] = "true"
	if OptionsFromLookup(func(k string) (string, bool) { v, ok := values[k]; return v, ok }).AllowPlaintext {
		t.Fatal("non-source opt-in accepted")
	}
}
