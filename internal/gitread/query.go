package gitread

import (
	"fmt"
	"net/http"
	"net/url"
)

func ParseQuery(r *http.Request) (url.Values, error) {
	values, err := url.ParseQuery(r.URL.RawQuery)
	if err != nil {
		return nil, fmt.Errorf("Failed to deserialize query string: %v", err)
	}
	for key, value := range values {
		if len(value) > 1 {
			return nil, fmt.Errorf("Failed to deserialize query string: duplicate field `%s`", key)
		}
	}
	return values, nil
}
func ParseStatusFresh(r *http.Request) (bool, error) {
	query, err := ParseQuery(r)
	if err != nil {
		return false, err
	}
	switch query.Get("fresh") {
	case "1", "true":
		return true, nil
	case "0", "false", "":
		return false, nil
	default:
		return false, fmt.Errorf("Failed to deserialize query string: fresh: provided string was not `true`, `false`, `1`, or `0`")
	}
}
