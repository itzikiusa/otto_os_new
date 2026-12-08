package aws

import (
	"encoding/json"
	"testing"
)

func TestSourceNativeConstructorHonorsEscapeHatch(t *testing.T) {
	for _, value := range []string{"off", "0", "false", "OFF", "false ", ""} {
		t.Setenv("OTTO_AWS_NATIVE", value)
		want := NativeModeFromEnv(value)
		if got := NewNativeClient(NativeOptions{}); got.mode != want {
			t.Fatal(value, got.mode, want)
		}
		s, _, _, _ := serviceFixture(t)
		if s.native.mode != want {
			t.Fatal("service nil-native default", value, s.native.mode, want)
		}
		if got := NewNativeClient(NativeOptions{Mode: NativeAWS}); got.mode != NativeAWS {
			t.Fatal("explicit mode overridden", value, got.mode)
		}
	}
}
func TestSourceStoredKeySecretSerdeContract(t *testing.T) {
	for _, tc := range []struct {
		raw, secret string
		token       *string
		valid       bool
	}{
		{`{"secret_access_key":"first","secret_access_key":"second"}`, "", nil, false},
		{`{"secret_access_key":"expected","SECRET_ACCESS_KEY":"wrong"}`, "expected", nil, true},
		{`["first"]`, "first", nil, true},
		{`["first",null]`, "first", nil, true},
		{`["first","token"]`, "first", ptr("token"), true},
		{`["first","token",0]`, "", nil, false},
		{`[]`, "", nil, false},
		{`{"SECRET_ACCESS_KEY":"wrong"}`, "", nil, false},
		{`{"secret_access_key":null}`, "", nil, false},
		{`{"secret_access_key":"first","session_token":null,"session_token":"later"}`, "", nil, false},
		{`{"secret_access_key":"first","session_token":1}`, "", nil, false},
	} {
		var value keySecret
		err := json.Unmarshal([]byte(tc.raw), &value)
		if (err == nil) != tc.valid {
			t.Fatal(tc.raw, err)
		}
		if tc.valid && (value.SecretAccessKey != tc.secret || (value.SessionToken == nil) != (tc.token == nil) || tc.token != nil && *value.SessionToken != *tc.token) {
			t.Fatal(tc.raw, value)
		}
	}
}
