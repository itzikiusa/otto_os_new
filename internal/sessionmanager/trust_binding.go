package sessionmanager

// UsesHome observes the raw captured home. It does not canonicalize, create,
// validate or refuse user filesystem paths.
func (t *TrustStore) UsesHome(home string) bool { return t != nil && t.home == home }
