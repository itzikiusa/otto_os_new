package channels

import (
	"context"
	"encoding/binary"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/gorilla/websocket"
	"otto/internal/channelmodel"
)

// Raw RFC6455 server frames isolate the source's per-frame bound from its
// larger per-message bound. Gorilla WriteMessage may choose its own framing.
func writeSlackFixtureFrame(w net.Conn, opcode byte, final bool, payload []byte) error {
	flags := opcode
	if final {
		flags |= 0x80
	}
	header := []byte{flags, 127}
	header = binary.BigEndian.AppendUint64(header, uint64(len(payload)))
	buffers := net.Buffers{header, payload}
	_, err := buffers.WriteTo(w)
	return err
}
func TestSlackSourceIndependentFrameAndMessageLimits(t *testing.T) {
	for _, fragmented := range []bool{false, true} {
		t.Run(fmt.Sprint("fragmented-", fragmented), func(t *testing.T) {
			payload := []byte(`{"type":"fixture","envelope_id":"frame-proof","ignored":"` + strings.Repeat("x", 17*1024*1024) + `"}`)
			result := make(chan bool, 1)
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path == "/api/apps.connections.open" {
					fmt.Fprintf(w, `{"ok":true,"url":%q}`, "ws://"+r.Host+"/socket")
					return
				}
				connection, err := (&websocket.Upgrader{}).Upgrade(w, r, nil)
				if err != nil {
					t.Error(err)
					return
				}
				defer connection.Close()
				_ = connection.WriteMessage(websocket.TextMessage, []byte(`{"type":"hello"}`))
				if !fragmented {
					_ = writeSlackFixtureFrame(connection.UnderlyingConn(), 1, true, payload)
				} else {
					for at := 0; at < len(payload); {
						end := min(at+8*1024*1024, len(payload))
						opcode := byte(0)
						if at == 0 {
							opcode = 1
						}
						if writeSlackFixtureFrame(connection.UnderlyingConn(), opcode, end == len(payload), payload[at:end]) != nil {
							break
						}
						at = end
					}
				}
				_, raw, err := connection.ReadMessage()
				result <- err == nil && string(raw) == `{"envelope_id":"frame-proof"}`
			}))
			defer server.Close()
			ctx, cancel := context.WithCancel(context.Background())
			sink := &slackRecordingSink{}
			done := make(chan error, 1)
			go func() {
				done <- RunSlack(ctx, channelmodel.Integration{WorkspaceID: "w", Channel: channelmodel.Slack, OpenToAll: true}, "frame-fixture", "app-frame-fixture", sink, SlackReceiveOptions{APIBase: server.URL + "/api", HTTP: server.Client(), Download: server.Client(), Admission: NewInboundAdmission(), TempDir: t.TempDir(), Seen: newSlackDedupWindow()})
			}()
			select {
			case accepted := <-result:
				if accepted != fragmented {
					t.Errorf("17MiB message accepted=%v fragmented=%v: source must reject a single frame >16MiB while accepting valid fragments up to64MiB total", accepted, fragmented)
				}
			case <-time.After(8 * time.Second):
				t.Error("frame boundary fixture did not settle")
			}
			cancel()
			select {
			case err := <-done:
				if err != nil {
					t.Fatal(err)
				}
			case <-time.After(time.Second):
				t.Fatal("frame fixture shutdown did not join")
			}
			sink.wg.Wait()
		})
	}
}
