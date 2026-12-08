package netguard

import (
	"fmt"
	"net/http"
	"unicode/utf8"
)

// DoSourceGET resolves source Location values before net/http can reject their
// accepted percent bytes. The caller owns one deadline for the entire chain,
// including the final body; this function never resets that budget per hop.
func DoSourceGET(transport http.RoundTripper, request *http.Request) (*http.Response, error) {
	if _, e := SourceGETURL(request); e != nil {
		return nil, e
	}
	originalHeaders := request.Header.Clone()
	sensitiveDropped := false
	for attempt := 0; ; attempt++ {
		response, e := transport.RoundTrip(request)
		if e != nil {
			return nil, e
		}
		status := response.StatusCode
		switch status {
		case 301, 302, 303, 307, 308:
		default:
			return response, nil
		}
		locations := response.Header.Values("Location")
		if len(locations) == 0 || !utf8.ValidString(locations[0]) {
			return response, nil
		}
		resolved, e := ResolveSourceGETReference(request, locations[0])
		if e != nil {
			return response, nil
		}
		if attempt+1 >= MaxRedirects {
			response.Body.Close()
			return nil, fmt.Errorf("too many redirects")
		}
		if !CheckSourceURLLiteral(resolved) {
			return response, nil
		}
		next, e := SourceGETRedirect(request, resolved)
		if e != nil {
			response.Body.Close()
			return nil, e
		}
		before, _ := sourceGETRecordFor(request)
		after, _ := sourceGETRecordFor(next)
		sensitiveDropped = sensitiveDropped || before.logical.Scheme != after.logical.Scheme || before.logical.Host != after.logical.Host
		// Tower copies its original header snapshot on each hop. Preserve that
		// Referer behavior while keeping the existing Go guard's sticky stripping:
		// legacy reqwest could otherwise reintroduce original credentials at B2 in
		// an A -> B -> B2 chain after a cross-origin transition.
		generatedReferer := next.Header.Get("Referer")
		next.Header = originalHeaders.Clone()
		if !(before.logical.Scheme == "https" && after.logical.Scheme == "http") {
			next.Header.Set("Referer", generatedReferer)
		}
		if sensitiveDropped {
			for _, name := range []string{"Authorization", "Cookie", "Cookie2", "Proxy-Authorization", "Www-Authenticate"} {
				next.Header.Del(name)
			}
		}
		response.Body.Close()
		request = next
	}
}
