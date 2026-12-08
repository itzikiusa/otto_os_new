package httpcommon

import (
	"context"
	"errors"
	"net/url"
	"testing"
)

func TestEmptyUserAgentOptInAndHeaderBudget(t *testing.T) {
	u, _ := url.Parse("https://example.test/")
	for _, enabled := range []bool{false, true} {
		p := EncodeHeadersParam{Request: Request{URL: u, Method: "GET", Header: map[string][]string{"User-Agent": {""}}}, PreserveEmptyUserAgent: enabled}
		var present bool
		var size uint64
		_, err := EncodeHeaders(context.Background(), p, func(k, v string) {
			if k == "user-agent" {
				present = true
				if v != "" {
					t.Fatal(v)
				}
			}
			size += uint64(len(k) + len(v) + 32)
		})
		if err != nil || present != enabled {
			t.Fatalf("enabled%v present%v err%v", enabled, present, err)
		}
		p.PeerMaxHeaderListSize = size - 1
		_, err = EncodeHeaders(context.Background(), p, func(string, string) { t.Fatal("headers emitted despite budget") })
		if !errors.Is(err, ErrRequestHeaderListSize) {
			t.Fatal(err)
		}
	}
}
