package daemon

import (
	"otto/internal/secrets"
	"otto/internal/secretshttp"
)

// Production composition uses the source-selected store only. Migration-copy
// compatibility is explicit; unknown references never cross backend boundaries.
func ownedCredentialBundleFromEnvironment(dir string, environment []string) (secrets.SecretStore, secretshttp.ManagedStore) {
	return ownedCredentialBundleFromEnvironmentWithBackend(dir, environment, secrets.NewNativeBackend())
}
func ownedCredentialBundleFromEnvironmentWithBackend(dir string, environment []string, backend secrets.Backend) (secrets.SecretStore, secretshttp.ManagedStore) {
	// Finish only the source-defined interrupted-wipe residue before mode selection.
	secrets.SweepPlaintextResidue(dir)
	options := secrets.OptionsFromLookup(capturedMCPLookup(environment, ""))
	options.Backend = backend
	inner, control := secrets.Open(dir, options)
	return wrapOwnedCredentialBundle(inner, control, nil)
}
