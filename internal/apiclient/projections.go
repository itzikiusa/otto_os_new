package apiclient

// ShapeRequestAgent retains the source's bounded, credential-masked read view.
func ShapeRequestAgent(q Request) Request {
	q.Auth = RedactAuth(q.Auth)
	q.Headers = maskRows(q.Headers)
	q.Query = maskRows(q.Query)
	if body, cut := truncateUTF8(q.Body, 64*1024); cut {
		q.Body = body + "\n…[truncated]"
	}
	return q
}
func MaskVariables(v any) any {
	m, ok := v.(map[string]any)
	if !ok {
		return v
	}
	out := cloneObject(m)
	for k := range out {
		if secretShaped(k) {
			out[k] = SecretMask
		}
	}
	return out
}
