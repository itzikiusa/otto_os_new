package apiclient

import (
	"encoding/base64"
	"encoding/json"
	"reflect"
	"strings"
	"testing"
	"unicode/utf8"
)

// Source engine/tests.rs::shape_agent_caps_body_and_drops_base64, all four
// assertions retained; ad-hoc live replies deliberately keep their source cap.
func TestSavedSourceShapeAgentCapsBodyAndDropsBase64(t *testing.T) {
	response := Response{Body: strings.Repeat("é", 64*1024), BodyBase64: "binary"}
	shapeSavedAgent(&response)
	if len(response.Body) > 64*1024 {
		t.Fatal(len(response.Body))
	}
	if !response.Truncated {
		t.Fatal("not marked truncated")
	}
	if response.BodyBase64 != "" {
		t.Fatal(response.BodyBase64)
	}
	if !utf8.ValidString(response.Body) {
		t.Fatal("split UTF8")
	}
}

func savedTestJWT(value any) string {
	return base64.RawURLEncoding.EncodeToString([]byte(`{"alg":"none","typ":"JWT"}`)) + "." + base64.RawURLEncoding.EncodeToString([]byte(jsonText(value))) + ".signature"
}

// Source secrets/tests.rs three original JWT cases and their full predicates.
func TestSavedSourceJWTClaimsNeverReturnsToken(t *testing.T) {
	token := savedTestJWT(map[string]any{"exp": 1893456000, "iat": 1893452400, "iss": "issuer", "sub": "private-subject", "email": "private@example.test"})
	claims := jwtClaims(jsonText(map[string]any{"access_token": token}))
	access := claims["/access_token"].(map[string]any)
	if access["exp"] != json.Number("1893456000") {
		t.Fatal(access)
	}
	if access["exp_iso"] != "2030-01-01T00:00:00+00:00" {
		t.Fatal(access)
	}
	serialized := jsonText(claims)
	if strings.Contains(serialized, "eyJ") {
		t.Fatal(serialized)
	}
	if strings.Contains(serialized, "private-subject") {
		t.Fatal(serialized)
	}
	if strings.Contains(serialized, "private@example.test") {
		t.Fatal(serialized)
	}
}
func TestSavedSourceJWTPlainText(t *testing.T) {
	first := savedTestJWT(map[string]any{"scope": "read"})
	second := savedTestJWT(map[string]any{"aud": []any{"otto"}})
	claims := jwtClaims("first=" + first + "; second: " + second)
	if claims["text#1"].(map[string]any)["scope"] != "read" {
		t.Fatal(claims)
	}
	if !reflect.DeepEqual(claims["text#2"].(map[string]any)["aud"], []any{"otto"}) {
		t.Fatal(claims)
	}
}
func TestSavedSourceJWTMaskTokensKeepsText(t *testing.T) {
	token := savedTestJWT(map[string]any{"exp": 1893456000})
	if got := maskJWTs("a=" + token + "; b=eyJnot-a-jwt"); got != "a=***; b=eyJnot-a-jwt" {
		t.Fatal(got)
	}
}

func TestSavedSourceJWTBoundPathsAndNoEmbeddedJSONTokenScan(t *testing.T) {
	token := savedTestJWT(map[string]any{"scope": "read"})
	values := map[string]any{"a~/": []any{token}}
	claims := jwtClaims(jsonText(values))
	if claims["/a~0~1/0"] == nil {
		t.Fatal(claims)
	}
	if got := jwtClaims(jsonText("prefix " + token)); len(got) != 0 {
		t.Fatal("JSON strings are tested whole", got)
	}
	items := make([]any, 12)
	for i := range items {
		items[i] = token
	}
	if got := jwtClaims(jsonText(items)); len(got) != 8 {
		t.Fatal(got)
	}
	if got := jwtClaims("eyJ.invalid.signature"); len(got) != 0 {
		t.Fatal(got)
	}
}

func TestSavedSourceJWTUsesAppPreserveOrderFeatureForEightClaimBound(t *testing.T) {
	token := savedTestJWT(map[string]any{"scope": "read"})
	// otto-design enables serde_json/preserve_order for the source app. The first
	// eight discovered fields are insertion ordered, including duplicate keys.
	body := `{"z":` + jsonText(token) + `,"y":` + jsonText(token) + `,"x":` + jsonText(token) + `,"w":` + jsonText(token) + `,"v":` + jsonText(token) + `,"u":` + jsonText(token) + `,"t":` + jsonText(token) + `,"s":` + jsonText(token) + `,"a":` + jsonText(token) + `}`
	got := jwtClaims(body)
	if len(got) != 8 || got["/z"] == nil || got["/a"] != nil {
		t.Fatal(got)
	}
}
