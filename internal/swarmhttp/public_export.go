package swarmhttp

// IsPublicHTTP classifies only the source ingest/webhook templates. Hosts use
// this same table to keep those routes outside bearer/scratch middleware.
func IsPublicHTTP(path string) bool { return publicMatch(path) }
