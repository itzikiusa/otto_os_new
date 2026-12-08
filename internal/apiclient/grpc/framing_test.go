package grpcclient

import (
	"bytes"
	"context"
	"encoding/binary"
	"encoding/json"
	"golang.org/x/net/http2"
	"golang.org/x/net/http2/hpack"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/reflect/protoreflect"
	"google.golang.org/protobuf/types/dynamicpb"
	"io"
	"net"
	"net/http"
	"otto/internal/dbdrivers/testwire"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func rawRPCPeer(t *testing.T, handler http.HandlerFunc) string {
	t.Helper()
	srv := testwire.Listen(t, func(c net.Conn) { (&http2.Server{}).ServeConn(c, &http2.ServeConnOpts{Handler: handler}) })
	return "http://" + srv.Address()
}
func wireFrame(b []byte) []byte {
	out := make([]byte, 5+len(b))
	binary.BigEndian.PutUint32(out[1:], uint32(len(b)))
	copy(out[5:], b)
	return out
}
func TestSourceRawFrameAndStatusMatrix(t *testing.T) {
	e, _ := New(Options{})
	defer e.Close()
	pool, err := e.compile(context.Background(), sampleProto)
	if err != nil {
		t.Fatal(err)
	}
	method := findMethod(pool, "/demo.Greeter/SayHello")
	m := dynamicpb.NewMessage(method.Output())
	m.Set(method.Output().Fields().ByName("message"), protoreflect.ValueOfString("first"))
	b, _ := proto.Marshal(m)
	frame := wireFrame(b)
	oversized := []byte{0, 0, 64, 0, 1}
	maxAnnounced := []byte{0, 255, 255, 255, 255}
	invalidFlag := append([]byte(nil), frame...)
	invalidFlag[0] = 2
	compressedFlag := append([]byte(nil), frame...)
	compressedFlag[0] = 1
	for _, tc := range []struct {
		name     string
		http     int
		headers  http.Header
		body     []byte
		trailers http.Header
		code     int
		message  string
		accept   bool
	}{
		{name: "wrong_content_type", headers: http.Header{"Content-Type": []string{"text/plain"}}, body: frame, trailers: http.Header{"Grpc-Status": []string{"0"}}, accept: true},
		{name: "no_content_type", body: frame, trailers: http.Header{"Grpc-Status": []string{"0"}}, accept: true},
		{name: "non200_status_zero", http: 404, body: frame, trailers: http.Header{"Grpc-Status": []string{"0"}}, accept: true},
		{name: "second_message_drained", body: append(append([]byte(nil), frame...), frame...), trailers: http.Header{"Grpc-Status": []string{"0"}}, accept: true},
		{name: "malformed_details_controlled", body: frame, trailers: http.Header{"Grpc-Status": []string{"7"}, "Grpc-Status-Details-Bin": []string{"!!!"}}, code: 13, message: "invalid grpc-status-details-bin: expected base64 encoded value"},
		{name: "late_status_wins", body: frame, trailers: http.Header{"Grpc-Status": []string{"7"}, "Grpc-Message": []string{"no%20access%2Bplus"}}, code: 7, message: "no access+plus"},
		{name: "initial_status_failure", headers: http.Header{"Grpc-Status": []string{"7"}, "Grpc-Message": []string{"initial"}}, body: frame, code: 7, message: "initial"},
		{name: "initial_status_zero_empty", headers: http.Header{"Grpc-Status": []string{"0"}}, body: frame, code: 13, message: "Missing response message."},
		{name: "empty_unary", trailers: http.Header{"Grpc-Status": []string{"0"}}, code: 13, message: "Missing response message."},
		{name: "oversized_4MiB_plus1", body: oversized, code: 11, message: "Error, decoded message length too large: found 4194305 bytes, the limit is: 4194304 bytes"},
		{name: "malicious_u32_length", body: maxAnnounced, code: 11, message: "Error, decoded message length too large: found 4294967295 bytes, the limit is: 4194304 bytes"},
		{name: "partial_prefix", body: []byte{0, 0}, code: 13, message: "Unexpected EOF decoding stream."},
		{name: "partial_payload", body: frame[:len(frame)-1], code: 13, message: "Unexpected EOF decoding stream."},
		{name: "invalid_compression_flag", body: invalidFlag, code: 13, message: "protocol error: received message with invalid compression flag: 2 (valid flags are 0 and 1) while receiving response with status: 200 OK"},
		{name: "compression_flag_no_encoding", body: compressedFlag, code: 13, message: "protocol error: received message with compressed-flag but no grpc-encoding was specified"},
		{name: "gzip_not_enabled", headers: http.Header{"Grpc-Encoding": []string{"gzip"}}, body: frame, code: 12, message: "Content is compressed with `gzip` which isn't supported"},
		{name: "identity_enabled", headers: http.Header{"Grpc-Encoding": []string{"identity"}}, body: frame, trailers: http.Header{"Grpc-Status": []string{"0"}}, accept: true},
		{name: "missing_status_200", body: frame, code: 2, message: "protocol error: missing grpc-status trailer, stream was terminated without a final status (possible truncation by a proxy or load balancer)"},
		{name: "missing_status_404", http: 404, body: frame, code: 12, message: "grpc-status header missing, mapped from HTTP status code 404"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			endpoint := rawRPCPeer(t, func(w http.ResponseWriter, r *http.Request) {
				io.Copy(io.Discard, r.Body)
				for k, vs := range tc.headers {
					w.Header()[k] = vs
				}
				for k := range tc.trailers {
					w.Header().Add("Trailer", k)
				}
				status := tc.http
				if status == 0 {
					status = 200
				}
				w.WriteHeader(status)
				// Exercise fragmented prefixes and payload across actual HTTP/2 DATA frames.
				for _, v := range tc.body {
					w.Write([]byte{v})
					if f, ok := w.(http.Flusher); ok {
						f.Flush()
					}
				}
				for k, vs := range tc.trailers {
					w.Header()[k] = vs
				}
			})
			out, err := e.Invoke(context.Background(), InvokeRequest{URL: endpoint, Proto: sampleProto, Method: "/demo.Greeter/SayHello"}, Policy{AllowLocal: true})
			if err != nil {
				t.Fatal(err)
			}
			if tc.accept {
				if out.Status != 200 || !strings.Contains(out.Body, `"first"`) {
					t.Fatalf("source-success %#v", out)
				}
				return
			}
			var v struct {
				Code    int    `json:"grpc_status"`
				Message string `json:"message"`
			}
			if err := json.Unmarshal([]byte(out.Body), &v); err != nil {
				t.Fatal(err)
			}
			if out.Status != 500 || v.Code != tc.code || v.Message != tc.message {
				t.Errorf("source error differs: status %d code %d message %q; want %d %q", out.Status, v.Code, v.Message, tc.code, tc.message)
			}
		})
	}
}
func TestSourceCallerTimeoutOnlyUntilHeaders(t *testing.T) {
	for _, initial := range []bool{false, true} {
		t.Run(map[bool]string{false: "before_headers", true: "after_headers"}[initial], func(t *testing.T) {
			endpoint := rawRPCPeer(t, func(w http.ResponseWriter, r *http.Request) {
				io.Copy(io.Discard, r.Body)
				if initial {
					w.Header().Set("Content-Type", "application/grpc")
					w.WriteHeader(200)
					w.(http.Flusher).Flush()
				}
				<-r.Context().Done()
			})
			e, _ := New(Options{})
			defer e.Close()
			e.callTimeout = 80 * time.Millisecond
			out, err := e.Invoke(context.Background(), InvokeRequest{URL: endpoint, Proto: sampleProto + `service Watcher{rpc Watch(HelloRequest)returns(stream HelloReply);}`, Method: "/demo.Watcher/Watch", Headers: []KV{{Key: "grpc-timeout", Value: "10m"}}}, Policy{AllowLocal: true})
			if err != nil {
				t.Fatal(err)
			}
			if initial {
				if out.Status != 200 || out.Body != "[]" || !out.Truncated {
					t.Fatal("caller timeout incorrectly survived initial headers", out)
				}
			} else {
				if out.Status != 500 || out.StatusText != "gRPC Cancelled" || !strings.Contains(out.Body, "Timeout expired") {
					t.Fatal("caller timeout initial response contract", out)
				}
			}
		})
	}
}

func TestSourceMaximumDecodedMessageLimit(t *testing.T) {
	e, _ := New(Options{})
	defer e.Close()
	p, err := e.compile(context.Background(), sampleProto)
	if err != nil {
		t.Fatal(err)
	}
	method := findMethod(p, "/demo.Greeter/SayHello")
	m := dynamicpb.NewMessage(method.Output())
	m.Set(method.Output().Fields().ByName("message"), protoreflect.ValueOfString(strings.Repeat("x", 4194304-5)))
	payload, _ := proto.Marshal(m)
	if len(payload) != 4194304 {
		t.Fatal("fixture payload bound", len(payload))
	}
	endpoint := rawRPCPeer(t, func(w http.ResponseWriter, r *http.Request) {
		io.Copy(io.Discard, r.Body)
		w.Header().Set("Content-Type", "application/grpc")
		w.Header().Set("Trailer", "grpc-status")
		w.Write(wireFrame(payload))
		w.Header().Set("grpc-status", "0")
	})
	out, err := e.Invoke(context.Background(), InvokeRequest{URL: endpoint, Proto: sampleProto, Method: "/demo.Greeter/SayHello"}, Policy{AllowLocal: true})
	if err != nil || out.Status != 200 || out.Truncated || out.SizeBytes < 4194304 {
		t.Fatal("source exactly4MiB reply must succeed without stream cap", out.Status, out.SizeBytes, err)
	}
}
func TestSourceH2ResetCodeAndNoReplay(t *testing.T) {
	for _, tc := range []struct {
		wire http2.ErrCode
		code int
	}{{http2.ErrCodeRefusedStream, 14}, {http2.ErrCodeCancel, 1}, {http2.ErrCodeEnhanceYourCalm, 8}} {
		t.Run(tc.wire.String(), func(t *testing.T) {
			var requests atomic.Int32
			srv := testwire.Listen(t, func(c net.Conn) {
				preface := make([]byte, len(http2.ClientPreface))
				if _, err := io.ReadFull(c, preface); err != nil {
					return
				}
				if string(preface) != http2.ClientPreface {
					t.Error("missing h2 preface")
					return
				}
				framer := http2.NewFramer(c, c)
				if err := framer.WriteSettings(); err != nil {
					return
				}
				for {
					frame, err := framer.ReadFrame()
					if err != nil {
						return
					}
					switch f := frame.(type) {
					case *http2.SettingsFrame:
						if !f.IsAck() {
							framer.WriteSettingsAck()
						}
					case *http2.HeadersFrame:
						requests.Add(1)
						framer.WriteRSTStream(f.StreamID, tc.wire)
					}
				}
			})
			e, _ := New(Options{})
			defer e.Close()
			ctx, cancel := context.WithTimeout(context.Background(), time.Second)
			defer cancel()
			out, err := e.Invoke(ctx, InvokeRequest{URL: "http://" + srv.Address(), Proto: sampleProto, Method: "/demo.Greeter/SayHello"}, Policy{AllowLocal: true})
			var body struct {
				Code int `json:"grpc_status"`
			}
			json.Unmarshal([]byte(out.Body), &body)
			if err != nil || out.Status != 500 || body.Code != tc.code || requests.Load() != 1 {
				t.Errorf("source reset mapping/no replay: status%d code%d requests%d err%v body%s", out.Status, body.Code, requests.Load(), err, out.Body)
			}
		})
	}
}

func TestSourceH2AdvertisedResourceLimits(t *testing.T) {
	observed := make(chan map[http2.SettingID]uint32, 1)
	srv := testwire.Listen(t, func(c net.Conn) {
		prefix := make([]byte, len(http2.ClientPreface))
		if _, err := io.ReadFull(c, prefix); err != nil {
			return
		}
		f := http2.NewFramer(c, c)
		f.WriteSettings()
		for {
			frame, err := f.ReadFrame()
			if err != nil {
				return
			}
			if settings, ok := frame.(*http2.SettingsFrame); ok && !settings.IsAck() {
				out := map[http2.SettingID]uint32{}
				settings.ForeachSetting(func(s http2.Setting) error { out[s.ID] = s.Val; return nil })
				observed <- out
				return
			}
		}
	})
	e, _ := New(Options{})
	defer e.Close()
	_, release, err := e.channel(context.Background(), "http://"+srv.Address(), true)
	if err != nil {
		t.Fatal(err)
	}
	defer release()
	select {
	case settings := <-observed:
		if settings[http2.SettingMaxHeaderListSize] != 16384 || settings[http2.SettingInitialWindowSize] != 2*1024*1024 || settings[http2.SettingMaxFrameSize] != 16384 {
			t.Errorf("source bounded header/stream settings differ: %v", settings)
		}
	case <-time.After(time.Second):
		t.Fatal("missing peer settings")
	}
}

func TestSourceGoAwayRetiresBeforeLaterCallWithoutReplay(t *testing.T) {
	var accepts, requests atomic.Int32
	srv := testwire.Listen(t, func(c net.Conn) {
		accepts.Add(1)
		prefix := make([]byte, len(http2.ClientPreface))
		if _, err := io.ReadFull(c, prefix); err != nil {
			return
		}
		f := http2.NewFramer(c, c)
		f.WriteSettings()
		for {
			frame, err := f.ReadFrame()
			if err != nil {
				return
			}
			switch v := frame.(type) {
			case *http2.SettingsFrame:
				if !v.IsAck() {
					f.WriteSettingsAck()
				}
			case *http2.HeadersFrame:
				requests.Add(1)
				var header bytes.Buffer
				encoder := hpack.NewEncoder(&header)
				encoder.WriteField(hpack.HeaderField{Name: ":status", Value: "200"})
				encoder.WriteField(hpack.HeaderField{Name: "content-type", Value: "application/grpc"})
				f.WriteHeaders(http2.HeadersFrameParam{StreamID: v.StreamID, BlockFragment: header.Bytes(), EndHeaders: true})
				f.WriteData(v.StreamID, false, wireFrame([]byte{10, 2, 'o', 'k'}))
				header.Reset()
				encoder = hpack.NewEncoder(&header)
				encoder.WriteField(hpack.HeaderField{Name: "grpc-status", Value: "0"})
				f.WriteHeaders(http2.HeadersFrameParam{StreamID: v.StreamID, BlockFragment: header.Bytes(), EndHeaders: true, EndStream: true})
				f.WriteGoAway(v.StreamID, http2.ErrCodeNo, nil)
			}
		}
	})
	e, _ := New(Options{})
	defer e.Close()
	endpoint := "http://" + srv.Address()
	call := func() {
		ctx, cancel := context.WithTimeout(context.Background(), time.Second)
		defer cancel()
		out, err := e.Invoke(ctx, InvokeRequest{URL: endpoint, Proto: sampleProto, Method: "/demo.Greeter/SayHello"}, Policy{AllowLocal: true})
		if err != nil || out.Status != 200 || !strings.Contains(out.Body, `"ok"`) {
			t.Fatalf("later call must reconnect without replay: %#v %v", out, err)
		}
	}
	call()
	deadline := time.Now().Add(time.Second)
	for time.Now().Before(deadline) {
		e.mu.Lock()
		c := e.channels["true\n"+endpoint]
		closing := c != nil && c.conn.cc.State().Closing
		e.mu.Unlock()
		if closing {
			break
		}
		time.Sleep(time.Millisecond)
	}
	call()
	if requests.Load() != 2 || accepts.Load() != 2 {
		t.Fatal("completed invocation replayed or later call did not reconnect", requests.Load(), accepts.Load())
	}
}

func TestH2EngineCloseCancelsAndJoinsConcurrentStreams(t *testing.T) {
	entered := make(chan struct{}, 2)
	ended := make(chan struct{}, 2)
	endpoint := rawRPCPeer(t, func(w http.ResponseWriter, r *http.Request) {
		io.Copy(io.Discard, r.Body)
		w.Header().Set("Content-Type", "application/grpc")
		w.WriteHeader(200)
		w.(http.Flusher).Flush()
		entered <- struct{}{}
		<-r.Context().Done()
		ended <- struct{}{}
	})
	e, _ := New(Options{})
	e.callTimeout = time.Hour
	results := make(chan error, 2)
	for i := 0; i < 2; i++ {
		go func() {
			_, err := e.Invoke(context.Background(), InvokeRequest{URL: endpoint, Proto: sampleProto, Method: "/demo.Greeter/SayHello"}, Policy{AllowLocal: true})
			results <- err
		}()
	}
	for i := 0; i < 2; i++ {
		select {
		case <-entered:
		case <-time.After(time.Second):
			t.Fatal("private RPC did not start")
		}
	}
	closed := make(chan error, 1)
	go func() { closed <- e.Close() }()
	select {
	case err := <-closed:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(time.Second):
		t.Fatal("Close did not join active RPC operations")
	}
	for i := 0; i < 2; i++ {
		select {
		case <-results:
		case <-time.After(time.Second):
			t.Fatal("caller remained blocked after Close")
		}
		select {
		case <-ended:
		case <-time.After(time.Second):
			t.Fatal("peer did not receive stream cancellation")
		}
	}
}
func TestSourceStatusPercentDecodeIsLenient(t *testing.T) {
	err, present := statusHeader(http.Header{"Grpc-Status": []string{"7"}, "Grpc-Message": []string{"a%20b%zz%2B"}})
	if !present || status.Code(err) != codes.PermissionDenied || status.Convert(err).Message() != "a b%zz+" {
		t.Fatal("percent_encoding preserves malformed escapes while decoding valid ones", err)
	}
}

func TestSourceStatusMessageUTF8ErrorDetail(t *testing.T) {
	for _, tc := range []struct{ input, want string }{{"%ff", "invalid utf-8 sequence of 1 bytes from index 0"}, {"%e2%82", "incomplete utf-8 byte sequence from index 0"}, {"ok%c3%ff", "invalid utf-8 sequence of 1 bytes from index 2"}, {"%e2%82%ff", "invalid utf-8 sequence of 2 bytes from index 0"}} {
		t.Run(tc.input, func(t *testing.T) {
			err, _ := statusHeader(http.Header{"Grpc-Status": []string{"7"}, "Grpc-Message": []string{tc.input}})
			if status.Code(err) != codes.Unknown || status.Convert(err).Message() != "Error deserializing status message header: "+tc.want {
				t.Fatal("source std Utf8Error display differs", err)
			}
		})
	}
}

func TestSourceValidDetailsPaddingAndProjection(t *testing.T) {
	for _, value := range []string{"", "AA", "AA=", "AA==", "AAA", "AAA=", "AAAA"} {
		err, present := statusHeader(http.Header{"Grpc-Status": []string{"7"}, "Grpc-Status-Details-Bin": []string{value}, "Grpc-Message": []string{"same"}})
		if !present || status.Code(err) != codes.PermissionDenied || status.Convert(err).Message() != "same" {
			t.Fatal("valid source padding-indifferent details changed projected error", value, err)
		}
	}
	for _, value := range []string{"!!!", "AB==", "A", "A===", "AA===", "AA_A"} {
		if validStatusDetails(value) {
			t.Fatal("invalid source details accepted", value)
		}
	}
}

func TestSourceDeadlineBeforeConnectedIsTypedUpstream(t *testing.T) {
	e, _ := New(Options{})
	defer e.Close()
	_, err := e.compile(context.Background(), sampleProto)
	if err != nil {
		t.Fatal(err)
	}
	e.callTimeout = time.Millisecond
	e.dialContext = func(ctx context.Context, network, address string) (net.Conn, error) {
		<-ctx.Done()
		return nil, ctx.Err()
	}
	_, err = e.Invoke(context.Background(), InvokeRequest{URL: "http://127.0.0.1:1", Proto: sampleProto, Method: "/demo.Greeter/SayHello"}, Policy{AllowLocal: true})
	want := `upstream: code: 'Deadline expired before operation could complete', message: "no response within 60s"`
	if err == nil || err.Error() != want {
		t.Errorf("source timeout_at(cached_channel) typed display: got %v want %s", err, want)
	}
}

func TestSourceErrorJSONKeepsLiteralUnicodeAndHTML(t *testing.T) {
	endpoint := rawRPCPeer(t, func(w http.ResponseWriter, r *http.Request) {
		io.Copy(io.Discard, r.Body)
		w.Header().Set("grpc-status", "7")
		w.Header().Set("grpc-message", "<no>&%E2%80%A8%E2%80%A9")
		w.WriteHeader(200)
	})
	e, _ := New(Options{})
	defer e.Close()
	out, err := e.Invoke(context.Background(), InvokeRequest{URL: endpoint, Proto: sampleProto, Method: "/demo.Greeter/SayHello"}, Policy{AllowLocal: true})
	want := "{\"grpc_status\":7,\"grpc_status_name\":\"PermissionDenied\",\"message\":\"<no>&\u2028\u2029\"}"
	if err != nil || out.Status != 500 || out.Body != want || out.SizeBytes != int64(len(want)) {
		t.Errorf("exact source error JSON bytes differ: %v\n got:%s\nwant:%s", err, out.Body, want)
	}
}
func TestSourceNominatedTimeoutStillBoundsInitialResponse(t *testing.T) {
	endpoint := rawRPCPeer(t, func(w http.ResponseWriter, r *http.Request) {
		io.Copy(io.Discard, r.Body)
		if r.Header.Get("grpc-timeout") != "" {
			t.Error("hyper should strip nominated timeout before wire")
		}
		<-r.Context().Done()
	})
	e, _ := New(Options{})
	defer e.Close()
	e.callTimeout = 80 * time.Millisecond
	out, err := e.Invoke(context.Background(), InvokeRequest{URL: endpoint, Proto: sampleProto, Method: "/demo.Greeter/SayHello", Headers: []KV{{Key: "grpc-timeout", Value: "10m"}, {Key: "connection", Value: "grpc-timeout"}}}, Policy{AllowLocal: true})
	if err != nil || out.Status != 500 || out.StatusText != "gRPC Cancelled" || !strings.Contains(out.Body, "Timeout expired") {
		t.Fatal("GrpcTimeout middleware must run before hyper connection stripping", out, err)
	}
}
