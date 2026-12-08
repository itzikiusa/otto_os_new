package secrets

import (
	"os"
	"runtime"
)

// OptionsFromLookup retains the source environment and macOS release guard.
// A captured host lookup lets composition avoid rereading mutable environment.
func OptionsFromLookup(lookup func(string) (string, bool)) Options {
	if lookup == nil {
		lookup = os.LookupEnv
	}
	mode, _ := lookup("OTTO_SECRETS")
	allow, _ := lookup("OTTO_SECRETS_ALLOW_PLAINTEXT")
	return Options{Mode: mode, AllowPlaintext: allow == "1", Strict: releaseBuild && runtime.GOOS == "darwin"}
}
