package sourcehttp

import (
	"bytes"
	"crypto/tls"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"golang.org/x/net/http2"
	"golang.org/x/net/http2/hpack"
)

// A real TLS/ALPN+HTTP2 frame peer can emit a safe protocol NACK rather than
// a handler error/status that says nothing about the transport retry decision.
func h2PolicyPeer(t *testing.T, mode string, release ...<-chan struct{}) (string, *atomic.Int32, *atomic.Int32, <-chan struct{}) {
	t.Helper()
	seed := httptest.NewUnstartedServer(nil)
	seed.EnableHTTP2 = true
	seed.StartTLS()
	config := seed.TLS.Clone()
	seed.Close()
	config.NextProtos = []string{"h2"}
	listener, err := tls.Listen("tcp", "127.0.0.1:0", config)
	if err != nil {
		t.Fatal(err)
	}
	var connections, requests atomic.Int32
	var mu sync.Mutex
	var peers []net.Conn
	held := make(chan struct{})
	var heldOnce sync.Once
	go func() {
		for {
			connection, err := listener.Accept()
			if err != nil {
				return
			}
			connections.Add(1)
			mu.Lock()
			peers = append(peers, connection)
			mu.Unlock()
			go func() {
				defer connection.Close()
				_ = connection.SetDeadline(time.Now().Add(5 * time.Second))
				preface := make([]byte, len(http2.ClientPreface))
				if _, err := io.ReadFull(connection, preface); err != nil {
					return
				}
				if string(preface) != http2.ClientPreface {
					t.Error("missing actual H2 preface")
					return
				}
				frame := http2.NewFramer(connection, connection)
				frame.ReadMetaHeaders = hpack.NewDecoder(4096, nil)
				if err := frame.WriteSettings(http2.Setting{ID: http2.SettingMaxConcurrentStreams, Val: 100}); err != nil {
					return
				}
				var heldStream uint32
				respond := func(stream uint32) error {
					var block bytes.Buffer
					encoder := hpack.NewEncoder(&block)
					_ = encoder.WriteField(hpack.HeaderField{Name: ":status", Value: "200"})
					return frame.WriteHeaders(http2.HeadersFrameParam{StreamID: stream, BlockFragment: block.Bytes(), EndHeaders: true, EndStream: true})
				}
				for {
					next, err := frame.ReadFrame()
					if err != nil {
						return
					}
					switch f := next.(type) {
					case *http2.SettingsFrame:
						if !f.IsAck() {
							if frame.WriteSettingsAck() != nil {
								return
							}
						}
					case *http2.MetaHeadersFrame:
						path := f.PseudoValue("path")
						if path == "/held" {
							heldStream = f.StreamID
							heldOnce.Do(func() { close(held) })
							continue
						}
						if path == "/prime" {
							if respond(f.StreamID) != nil {
								return
							}
							continue
						}
						attempt := requests.Add(1)
						if (mode == "refused" && attempt == 1) || mode == "refused-always" {
							if frame.WriteRSTStream(f.StreamID, http2.ErrCodeRefusedStream) != nil {
								return
							}
							continue
						}
						if attempt == 1 || mode == "goaway-always" {
							last := uint32(0)
							if f.StreamID > 1 {
								last = f.StreamID - 2
							}
							code := http2.ErrCodeNo
							coded := strings.HasPrefix(mode, "goaway-code-")
							if coded {
								n, err := strconv.Atoi(strings.TrimPrefix(mode, "goaway-code-"))
								if err != nil {
									t.Error(err)
									return
								}
								code = http2.ErrCode(n)
							}
							if mode == "goaway-held" {
								if heldStream == 0 || len(release) != 1 {
									t.Error("missing actual included stream/release control")
									return
								}
								if frame.WriteGoAway(last, code, nil) != nil {
									return
								}
								select {
								case <-release[0]:
								case <-time.After(3 * time.Second):
									return
								}
								_ = respond(heldStream)
								return
							}
							switch mode {
							case "goaway-internal", "goaway-first-internal":
								code = http2.ErrCodeInternal
							case "goaway-included":
								last = f.StreamID
							case "goaway-repeated", "goaway-repeated-error":
								if mode == "goaway-repeated-error" {
									code = http2.ErrCodeInternal
								}
								if frame.WriteGoAway(f.StreamID, code, []byte("first")) != nil {
									return
								}
								code = http2.ErrCodeNo // previous nonzero code must survive merging
							case "delivered-eof":
								return
							}
							if coded {
								_ = frame.WriteGoAway(last, code, nil)
								return
							}
							switch mode {
							case "goaway", "goaway-always", "goaway-first", "goaway-internal", "goaway-first-internal", "goaway-included", "goaway-repeated", "goaway-repeated-error":
								_ = frame.WriteGoAway(last, code, nil)
								return
							}
						}
						if mode == "cancel" {
							_ = frame.WriteRSTStream(f.StreamID, http2.ErrCodeCancel)
							continue
						}
						if respond(f.StreamID) != nil {
							return
						}
						if heldStream != 0 {
							if respond(heldStream) != nil {
								return
							}
							heldStream = 0
						}
					}
				}
			}()
		}
	}()
	t.Cleanup(func() {
		_ = listener.Close()
		mu.Lock()
		defer mu.Unlock()
		for _, peer := range peers {
			_ = peer.Close()
		}
	})
	return "https://" + listener.Addr().String(), &connections, &requests, held
}

func TestSourceHTTPPoolH2ProtocolNACKAndConcurrentStream(t *testing.T) {
	testHTTPPoolH2ProtocolNACKAndConcurrentStream(t, func(base *http.Transport) *sourceHTTPPool {
		return newSourceHTTPPool(sourceHTTPConnectionFactory(base))
	})
}

func testHTTPPoolH2ProtocolNACKAndConcurrentStream(t *testing.T, makePool func(*http.Transport) *sourceHTTPPool) {
	t.Helper()
	for _, mode := range []string{"refused", "goaway", "cancel"} {
		t.Run(mode, func(t *testing.T) {
			address, connections, requests, held := h2PolicyPeer(t, mode)
			base := http.DefaultTransport.(*http.Transport).Clone()
			base.TLSClientConfig = &tls.Config{InsecureSkipVerify: true}
			pool := makePool(base)
			defer pool.CloseIdleConnections()
			client := &http.Client{Transport: pool, Timeout: 3 * time.Second}
			response, err := client.Get(address + "/prime")
			if err != nil {
				t.Fatal(err)
			}
			if response.ProtoMajor != 2 {
				t.Fatal("peer did not negotiate actual H2", response.Proto)
			}
			_, _ = io.Copy(io.Discard, response.Body)
			_ = response.Body.Close()
			done := make(chan error, 1)
			if mode == "refused" {
				go func() {
					response, err := client.Get(address + "/held")
					if response != nil {
						_, _ = io.Copy(io.Discard, response.Body)
						_ = response.Body.Close()
					}
					done <- err
				}()
				select {
				case <-held:
				case <-time.After(time.Second):
					t.Fatal("concurrent H2 stream did not start")
				}
			}
			response, err = client.Get(address + "/retry")
			if response != nil {
				_, _ = io.Copy(io.Discard, response.Body)
				_ = response.Body.Close()
			}
			if mode == "cancel" {
				if err == nil || requests.Load() != 1 {
					t.Fatal("unsafe H2CANCEL replay", err, requests.Load())
				}
				return
			}
			if err != nil || requests.Load() != 2 {
				t.Errorf("safe H2NACK retry missing: %v requests=%d", err, requests.Load())
			}
			if mode == "refused" {
				if err := <-done; err != nil {
					t.Error("other H2 stream was interrupted", err)
				}
				if connections.Load() != 1 {
					t.Error("REFUSED retry lost shared H2 connection", connections.Load())
				}
			} else if connections.Load() != 2 {
				t.Error("GOAWAY did not move to a new connection", connections.Load())
			}
		})
	}
}
