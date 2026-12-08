package apiclienthttp

// HandlesHTTP claims only this adapter's concrete REST shapes. Other API-client
// protocol/authentication routes remain with their actual service owners.
// Pass URL.EscapedPath so an encoded slash remains part of one route ID.
// MatchedTemplate retains the actual REST routeFor decision for outer admission metadata.
func MatchedTemplate(escapedPath string) string { return routeFor(escapedPath).pattern }
func HandlesHTTP(escapedPath string) bool       { return MatchedTemplate(escapedPath) != "" }
