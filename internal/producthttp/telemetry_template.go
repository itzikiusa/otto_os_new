package producthttp

// selectedTemplate preserves the original1f matched-route telemetry labels for
// these seven bindings. The actual Go matcher, parameter keys and authorization
// still use their original pattern; this function receives an already selected
// binding, never a request URL. Other Product and Memory {ws} labels stay intact.
func selectedTemplate(pattern string) string {
	switch pattern {
	case "/api/v1/workspaces/{ws}/product/lenses":
		return "/api/v1/workspaces/{id}/product/lenses"
	case "/api/v1/workspaces/{ws}/product/stories/{sid}/plan":
		return "/api/v1/workspaces/{id}/product/stories/{sid}/plan"
	case "/api/v1/workspaces/{ws}/product/stories/{sid}/analyze":
		return "/api/v1/workspaces/{id}/product/stories/{sid}/analyze"
	case "/api/v1/workspaces/{ws}/product/stories/{sid}/rewrite":
		return "/api/v1/workspaces/{id}/product/stories/{sid}/rewrite"
	case "/api/v1/workspaces/{ws}/product/stories/{sid}/testcases/generate":
		return "/api/v1/workspaces/{id}/product/stories/{sid}/testcases/generate"
	case "/api/v1/workspaces/{ws}/product/stories/{sid}/plan/generate":
		return "/api/v1/workspaces/{id}/product/stories/{sid}/plan/generate"
	case "/api/v1/workspaces/{ws}/product/stories/{sid}/inject-session":
		return "/api/v1/workspaces/{id}/product/stories/{sid}/inject-session"
	}
	return pattern
}
