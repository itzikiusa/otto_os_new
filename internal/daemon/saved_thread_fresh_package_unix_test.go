//go:build darwin || linux

package daemon

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestFreshCodexStartReplyRequiresExpectedIdleNativeThread(t *testing.T) {
	const fixture = `{"thread":{"id":"native-new","cwd":"/fixture/project","ephemeral":false,"status":{"type":"idle"},"turns":[]},"cwd":"/fixture/project","model":"fixture-model","modelProvider":"fixture-provider","approvalPolicy":"untrusted","approvalsReviewer":"user","sandbox":{"type":"readOnly","networkAccess":false}}`
	for _, test := range []struct {
		name, from, to, model string
		want                  bool
	}{
		{name: "explicit model", model: "fixture-model", want: true},
		{name: "reported default model", want: true},
		{name: "changed model", model: "other-model"},
		{name: "public identity instead of native", from: "native-new", to: "otto-new"},
		{name: "wrong directory", from: "/fixture/project", to: "/fixture/other"},
		{name: "active writer", from: "idle", to: "active"},
		{name: "previous history", from: `"turns":[]`, to: `"turns":[{}]`},
		{name: "ephemeral", from: `"ephemeral":false`, to: `"ephemeral":true`},
		{name: "broader approval", from: "untrusted", to: "never"},
		{name: "other reviewer", from: `"user"`, to: `"agent"`},
		{name: "broader filesystem", from: "readOnly", to: "workspaceWrite"},
		{name: "network enabled", from: `"networkAccess":false`, to: `"networkAccess":true`},
	} {
		t.Run(test.name, func(t *testing.T) {
			wire := fixture
			if test.from != "" {
				wire = strings.Replace(fixture, test.from, test.to, 1)
			}
			var reply freshCodexStartReply
			if err := json.Unmarshal([]byte(wire), &reply); err != nil {
				t.Fatal(err)
			}
			spec := SavedThreadCreateSpec{SavedThreadResume: SavedThreadResume{ID: "otto-new", CWD: "/fixture/project", Model: test.model}}
			if validFreshCodexStartReply(reply, spec) != test.want {
				t.Fatalf("fresh acknowledgement: want accepted=%t", test.want)
			}
		})
	}
}
