//go:build !otto_mcp_provider_disabled

package mcp

import (
	"bufio"
	"strings"
	"testing"
)

func TestStdioProviderRPCErrorOmitsPayload(t *testing.T) {
	const marker = "inert-private-fixture-data"
	rpc := `{"jsonrpc":"2.0","id":1,"error":{"code":-32600,"message":"` + marker + `","data":{"fixture":true}}}`
	_, err := readUntilID(bufio.NewReader(strings.NewReader(rpc)), nil, 1)
	if err == nil || err.Error() != "server returned a JSON-RPC error" {
		t.Fatal("stdio failure did not retain its bounded public classification")
	}

	success := `{"jsonrpc":"2.0","id":1,"result":{"text":"` + marker + `"}}`
	result, err := readUntilID(bufio.NewReader(strings.NewReader(success)), nil, 1)
	if err != nil || clientObject(result)["text"] != marker {
		t.Fatal("a successful stdio result must preserve the ordinary payload")
	}
}
