//go:build !otto_mcp_provider_disabled

package mcp

import (
	"bufio"
	"bytes"
	"encoding/json"
	"reflect"
	"strings"
	"testing"
	"time"
)

func TestClientSourceBudgetsAndEnvironment(t *testing.T) {
	if GatewayCallTimeout < 3*OperationTimeout+5*time.Second || OperationTimeout != 20*time.Second || MaxBodyBytes != 1024*1024 {
		t.Fatal("source budgets changed")
	}
	for _, key := range []string{"HTTPS_PROXY", "https_proxy", "HTTP_PROXY", "NO_PROXY", "no_proxy", "NODE_EXTRA_CA_CERTS", "SSL_CERT_FILE", "REQUESTS_CA_BUNDLE", "DOCKER_HOST", "XDG_CONFIG_HOME", "XDG_RUNTIME_DIR", "PATH"} {
		if !IsStdioBaseEnv(key) {
			t.Errorf("missingbase%s", key)
		}
	}
	for _, key := range []string{"AWS_SECRET_ACCESS_KEY", "ANTHROPIC_API_KEY", "GITHUB_TOKEN", "OTTO_TOKEN", "CARGO_MANIFEST_DIR", "XDG", "DOCKER_CONFIG"} {
		if IsStdioBaseEnv(key) {
			t.Errorf("secretbase%s", key)
		}
	}
}
func TestStdioSourceResponseBudgetAndRequestReplies(t *testing.T) {
	for _, input := range []string{strings.Repeat("x", MaxBodyBytes+1), strings.Repeat("{\"method\":\"progress\"}\n", MaxBodyBytes/20+1)} {
		_, err := readUntilID(bufio.NewReader(strings.NewReader(input)), nil, 1)
		if err == nil || !strings.Contains(err.Error(), "size cap") {
			t.Fatalf("unbounded stdout: %v", err)
		}
	}
	lines := "noise on stdout\n{\"jsonrpc\":\"2.0\",\"id\":3,\"method\":\"ping\"}\n{\"jsonrpc\":\"2.0\",\"method\":\"notifications/progress\"}\n{\"jsonrpc\":\"2.0\",\"id\":999,\"result\":{}}\n{\"jsonrpc\":\"2.0\",\"id\":3,\"result\":{\"real\":true}}\n"
	var reply bytes.Buffer
	result, err := readUntilID(bufio.NewReader(strings.NewReader(lines)), &reply, 3)
	if err != nil || clientObject(result)["real"] != true {
		t.Fatal(result, err)
	}
	var answer map[string]any
	if json.Unmarshal(reply.Bytes(), &answer) != nil || answer["id"] != float64(3) || !reflect.DeepEqual(answer["result"], map[string]any{}) {
		t.Fatal(reply.String())
	}
	for _, input := range []string{"", "{\"id\":1,\"error\":{\"code\":1}}\n"} {
		if _, err := readUntilID(bufio.NewReader(strings.NewReader(input)), nil, 1); err == nil {
			t.Fatal("source failure accepted")
		}
	}
	// EOF may terminate the final JSON line without a newline.
	if _, err := readUntilID(bufio.NewReader(strings.NewReader(`{"id":1,"result":{}}`)), nil, 1); err != nil {
		t.Fatal(err)
	}
}
func TestSSESourceResponseSelectionAndUTF8Fragments(t *testing.T) {
	body := "event: message\r\ndata: {\"jsonrpc\":\"2.0\",\"method\":\"notifications/progress\"}\r\n\r\ndata: {\"jsonrpc\":\"2.0\",\"id\":7,\"method\":\"ping\"}\n\n: keep-alive\n\nevent: message\ndata: {\"jsonrpc\":\"2.0\",\ndata: \"id\":7,\"result\":{\"ok\":true,\"unicode\":\"🦀\"}}\n\n"
	msg, err := pickSSEResponse(body, 7)
	if err != nil || clientObject(msg["result"])["ok"] != true {
		t.Fatal(msg, err)
	}
	parser := sseParser{}
	all := []any{}
	for _, b := range []byte(body) {
		all = append(all, parser.feed([]byte{b})...)
	}
	all = append(all, parser.finish()...)
	selected := pickResponse(all, 7)
	if clientObject(selected["result"])["unicode"] != "🦀" {
		t.Fatal(selected)
	}
	if _, err := pickSSEResponse("data: {\"method\":\"notifications/message\"}\n\n", 7); err == nil {
		t.Fatal("notification became response")
	}
	if _, err := pickSSEResponse("event: x\n\n", 7); err == nil || !strings.Contains(err.Error(), "empty") {
		t.Fatal(err)
	}
	// Source falls back to first response when no numeric ID matches in HTTP/SSE.
	msgs := []any{map[string]any{"id": json.Number("1"), "result": map[string]any{"n": 1}}, map[string]any{"id": json.Number("2"), "error": map[string]any{"code": 1}}}
	if pickResponse(msgs, 2)["error"] == nil || pickResponse(msgs, 9)["result"] == nil {
		t.Fatal("source HTTP ID fallback changed")
	}
}
func TestInitializeSourceValidation(t *testing.T) {
	valid := func(version string) map[string]any {
		return map[string]any{"protocolVersion": version, "capabilities": map[string]any{}, "serverInfo": map[string]any{"name": "fixture", "version": "1"}}
	}
	for _, version := range []string{"2024-11-05", "2025-03-26", "2025-06-18"} {
		if got, err := validateInitializeResult(valid(version)); err != nil || got != version {
			t.Fatal(got, err)
		}
	}
	for _, value := range []any{nil, map[string]any{}, valid("2099-01-01"), map[string]any{"protocolVersion": "2024-11-05", "capabilities": []any{}, "serverInfo": map[string]any{"name": "x", "version": "1"}}} {
		if _, err := validateInitializeResult(value); err == nil {
			t.Fatal("invalid handshake accepted")
		}
	}
}

func TestClientSourceRustLossyUTF8SequenceGrouping(t *testing.T) {
	raw := append([]byte(`{"id":1,"result":{"text":"`), 0xff, 0xfe, 0xe2, 0x82)
	raw = append(raw, []byte(`"}}`)...)
	result, err := readUntilID(bufio.NewReader(bytes.NewReader(raw)), nil, 1)
	if err != nil || clientObject(result)["text"] != "���" {
		t.Fatalf("source stdio lossy grouping changed: result=%v err=%v", result, err)
	}
	body := append([]byte("data: "), raw...)
	body = append(body, []byte("\n\n")...)
	message, err := pickSSEResponse(string(body), 1)
	if err != nil || clientObject(message["result"])["text"] != "���" {
		t.Fatalf("source SSE lossy grouping changed: message=%v err=%v", message, err)
	}
}

func TestClientSourceValueWireEncodingDoesNotAlterNumbersOrText(t *testing.T) {
	var output bytes.Buffer
	if err := writeLine(&output, map[string]any{"n": 1.0, "text": "<>&\u2028"}); err != nil {
		t.Fatal(err)
	}
	if got, want := output.String(), "{\"n\":1.0,\"text\":\"<>&\u2028\"}\n"; got != want {
		t.Fatalf("source wire encoding=%q want%q", got, want)
	}
}

func TestInitializeProtocolErrorDoesNotDiscloseRejectedPeerVersion(t *testing.T) {
	const private = "synthetic-private-handshake-value"
	makeResult := func(version string) map[string]any {
		return map[string]any{
			"protocolVersion": version,
			"capabilities":    map[string]any{},
			"serverInfo":      map[string]any{"name": "fixture", "version": "1"},
		}
	}
	version, err := validateInitializeResult(makeResult(private))
	if err == nil || version != "" || strings.Contains(err.Error(), private) ||
		!strings.Contains(err.Error(), "unsupported protocolVersion") {
		t.Fatal("initialize leaked rejected peer metadata or lost the protocol error category")
	}
	for _, supported := range []string{"2024-11-05", "2025-03-26", "2025-06-18"} {
		version, err := validateInitializeResult(makeResult(supported))
		if err != nil || version != supported {
			t.Fatal("provider protocol compatibility changed")
		}
	}
}
