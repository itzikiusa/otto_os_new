package browserlive

import "testing"

func TestPipeSendOptionalEmptySession(t *testing.T) {
	c, _, peer := pipeConn(t)
	empty := ""
	c.SendOptional("Fetch.continueRequest", map[string]string{"requestId": "R"}, &empty)
	cmd := readCommand(t, peer)
	if sid, exists := cmd["sessionId"]; !exists || sid != "" {
		t.Fatal(cmd)
	}
}
