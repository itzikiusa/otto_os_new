package httphead

import "strings"

const maxPostBody = 128 * 1024

// The approved caller provides already rendered raw or form bytes. The
// worker neither loads an upload nor evaluates templates or credentials.
func validatePostBody(input request) *fault {
	if input.BodyMode != "raw" && input.BodyMode != "form" {
		return &fault{Code: "invalid", Detail: "unsupported POST body mode"}
	}
	if len(input.Body) > maxPostBody || input.RedirectHint {
		return &fault{Code: "invalid", Detail: "unsupported POST size or redirect mode"}
	}
	encodingHeaders := 0
	for _, line := range input.Headers {
		switch strings.ToLower(line.Key) {
		case "content-type":
			if strings.HasPrefix(strings.ToLower(strings.TrimSpace(line.Value)), "multipart/") {
				return &fault{Code: "invalid", Detail: "multipart upload is outside the POST lane"}
			}
		case "accept-encoding":
			if !strings.EqualFold(strings.TrimSpace(line.Value), "identity") {
				return &fault{Code: "invalid", Detail: "unsupported POST response encoding"}
			}
			encodingHeaders++
		}
	}
	if encodingHeaders != 1 {
		return &fault{Code: "invalid", Detail: "POST lane requires explicit identity encoding"}
	}
	return nil
}
