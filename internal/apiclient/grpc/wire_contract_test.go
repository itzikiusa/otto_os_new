package grpcclient

import (
	"bytes"
	"context"
	"encoding/binary"
	"golang.org/x/net/http2"
	"google.golang.org/grpc/metadata"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/reflect/protoreflect"
	"google.golang.org/protobuf/types/dynamicpb"
	"io"
	"net"
	"net/http"
	"otto/internal/dbdrivers/testwire"
	"testing"
	"time"
)

func sourceWirePeer(t *testing.T) (string, <-chan http.Header) {
	t.Helper()
	e, _ := New(Options{})
	defer e.Close()
	pool, err := e.compile(context.Background(), sampleProto)
	if err != nil {
		t.Fatal(err)
	}
	method := findMethod(pool, "/demo.Greeter/SayHello")
	seen := make(chan http.Header, 1)
	handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var prefix [5]byte
		if _, err := io.ReadFull(r.Body, prefix[:]); err != nil {
			t.Error(err)
			return
		}
		n := binary.BigEndian.Uint32(prefix[1:])
		if prefix[0] != 0 || n > 4096 {
			t.Error("bad request frame", prefix)
			return
		}
		p := make([]byte, n)
		if _, err := io.ReadFull(r.Body, p); err != nil {
			t.Error(err)
			return
		}
		in := dynamicpb.NewMessage(method.Input())
		if err := proto.Unmarshal(p, in); err != nil {
			t.Error(err)
			return
		}
		if in.Get(method.Input().Fields().ByName("name")).String() != "otto" {
			t.Error("request protobuf lost")
			return
		}
		seen <- r.Header.Clone()
		out := dynamicpb.NewMessage(method.Output())
		out.Set(method.Output().Fields().ByName("message"), protoreflect.ValueOfString("hello otto"))
		p, _ = proto.Marshal(out)
		binary.BigEndian.PutUint32(prefix[1:], uint32(len(p)))
		w.Header().Set("Content-Type", "application/grpc")
		w.Header().Set("Trailer", "grpc-status")
		w.WriteHeader(200)
		w.Write(prefix[:])
		w.Write(p)
		w.Header().Set("grpc-status", "0")
	})
	srv := testwire.Listen(t, func(c net.Conn) { (&http2.Server{}).ServeConn(c, &http2.ServeConnOpts{Handler: handler}) })
	return "http://" + srv.Address(), seen
}
func TestSourceWireSourceMetadataAndTimeout(t *testing.T) {
	for _, tc := range []struct {
		name    string
		headers []KV
		want    http.Header
	}{
		{"no_advertised_deadline", nil, http.Header{}},
		{"caller_timeout", []KV{{Key: "grpc-timeout", Value: "5S"}}, http.Header{"Grpc-Timeout": []string{"5S"}}},
		{"token_punctuation", []KV{{Key: "x!tag", Value: "yes"}}, http.Header{"X!tag": []string{"yes"}}},
		{"horizontal_tab", []KV{{Key: "x-tab", Value: "a\tb"}}, http.Header{"X-Tab": []string{"a\tb"}}},
		{"obs_text", []KV{{Key: "x-obs", Value: "é"}}, http.Header{"X-Obs": []string{"é"}}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			url, seen := sourceWirePeer(t)
			e, _ := New(Options{})
			defer e.Close()
			ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
			defer cancel()
			out, err := e.Invoke(ctx, InvokeRequest{URL: url, Proto: sampleProto, Method: "/demo.Greeter/SayHello", Body: `{"name":"otto"}`, Headers: tc.headers}, Policy{AllowLocal: true})
			if err != nil || out.Status != 200 {
				t.Fatal("fixture RPC failed", out, err)
			}
			h := <-seen
			if tc.name == "no_advertised_deadline" {
				if v := h.Get("grpc-timeout"); v != "" {
					t.Errorf("source local timeout must not become advertised metadata: %q", v)
				}
			}
			for k, v := range tc.want {
				if got := h.Get(k); got != v[0] {
					t.Errorf("source metadata %s lost: got %q want %q", k, got, v[0])
				}
			}
		})
	}
}
func TestSourcePublicHTTP2ClientConnPriorKnowledgeBytes(t *testing.T) {
	url, seen := sourceWirePeer(t)
	c, err := net.Dial("tcp", url[len("http://"):])
	if err != nil {
		t.Fatal(err)
	}
	cc, err := (&http2.Transport{AllowHTTP: true, DisableCompression: true}).NewClientConn(c)
	if err != nil {
		c.Close()
		t.Fatal(err)
	}
	defer cc.Close()
	e, _ := New(Options{})
	defer e.Close()
	pool, err := e.compile(context.Background(), sampleProto)
	if err != nil {
		t.Fatal(err)
	}
	method := findMethod(pool, "/demo.Greeter/SayHello")
	m := dynamicpb.NewMessage(method.Input())
	m.Set(method.Input().Fields().ByName("name"), protoreflect.ValueOfString("otto"))
	payload, _ := proto.Marshal(m)
	body := make([]byte, 5+len(payload))
	binary.BigEndian.PutUint32(body[1:], uint32(len(payload)))
	copy(body[5:], payload)
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	req, _ := http.NewRequestWithContext(ctx, "POST", url+"/demo.Greeter/SayHello", bytes.NewReader(body))
	req.Header.Set("Content-Type", "application/grpc")
	req.Header.Set("TE", "trailers")
	for k, v := range map[string]string{"x!tag": "yes", "x-tab": "a\tb", "x-obs": "é", "grpc-timeout": "5S"} {
		req.Header.Set(k, v)
	}
	resp, err := cc.RoundTrip(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	got, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) < 5 || resp.Trailer.Get("grpc-status") != "0" {
		t.Fatal("response frame/trailer", got, resp.Trailer)
	}
	reply := dynamicpb.NewMessage(method.Output())
	if err := proto.Unmarshal(got[5:], reply); err != nil || reply.Get(method.Output().Fields().ByName("message")).String() != "hello otto" {
		t.Fatal("response protobuf", reply, err)
	}
	h := <-seen
	for k, v := range map[string]string{"x!tag": "yes", "x-tab": "a\tb", "x-obs": "é", "grpc-timeout": "5S"} {
		if h.Get(k) != v {
			t.Errorf("public h2 changed %s: %q", k, h.Get(k))
		}
	}
}

func TestSourceReservedMetadataAndUserAgent(t *testing.T) {
	for _, custom := range []string{"", "private-client"} {
		t.Run(custom, func(t *testing.T) {
			endpoint, seen := sourceWirePeer(t)
			e, _ := New(Options{})
			defer e.Close()
			headers := []KV{{Key: "content-type", Value: "text/plain"}, {Key: "te", Value: "wrong"}, {Key: "grpc-message", Value: "not sent"}, {Key: "grpc-status", Value: "7"}, {Key: "grpc-message-type", Value: "not sent"}, {Key: "grpc-encoding", Value: "identity"}}
			if custom != "" {
				headers = append(headers, KV{Key: "user-agent", Value: custom})
			}
			out, err := e.Invoke(context.Background(), InvokeRequest{URL: endpoint, Proto: sampleProto, Method: "/demo.Greeter/SayHello", Body: `{"name":"otto"}`, Headers: headers}, Policy{AllowLocal: true})
			if err != nil || out.Status != 200 {
				t.Fatal(out, err)
			}
			h := <-seen
			for k, want := range map[string]string{"content-type": "application/grpc", "te": "trailers", "grpc-message": "", "grpc-status": "", "grpc-message-type": "", "grpc-encoding": "identity"} {
				if h.Get(k) != want {
					t.Errorf("tonic reserved %s got %q want %q", k, h.Get(k), want)
				}
			}
			want := "tonic/0.14.6"
			if custom != "" {
				want = custom + " " + want
			}
			if h.Get("user-agent") != want {
				t.Errorf("source pinned user-agent got %q want %q", h.Get("user-agent"), want)
			}
		})
	}
}
func TestSourceResponseHeaderASCIIProjection(t *testing.T) {
	out := metadataJSON(metadata.MD{"x-tab": []string{"a\tb"}, "x-obs": []string{"é"}, "x-bin": []string{"AQID"}})
	seen := map[string]string{}
	for _, v := range out {
		seen[v["key"]] = v["value"]
	}
	if seen["x-tab"] != "a\tb" || seen["x-bin"] != "AQID" {
		t.Fatal("source to_str projection changed ASCII metadata", seen)
	}
	if _, ok := seen["x-obs"]; ok {
		t.Fatal("source HeaderValue.to_str rejects obs-text responses", seen)
	}
}

func TestSourceMetadataLowercasesASCIIOnly(t *testing.T) {
	endpoint, seen := sourceWirePeer(t)
	e, _ := New(Options{})
	defer e.Close()
	out, err := e.Invoke(context.Background(), InvokeRequest{URL: endpoint, Proto: sampleProto, Method: "/demo.Greeter/SayHello", Body: `{"name":"otto"}`, Headers: []KV{{Key: "K", Value: "must-not-become-k"}}}, Policy{AllowLocal: true})
	if err != nil || out.Status != 200 {
		t.Fatal(out, err)
	}
	if h := <-seen; h.Get("k") != "" {
		t.Fatal("source to_ascii_lowercase does not convert Unicode Kelvin sign into valid ASCII header", h)
	}
}

func TestSourceHyperStripsConnectionSpecificMetadata(t *testing.T) {
	endpoint, seen := sourceWirePeer(t)
	e, _ := New(Options{})
	defer e.Close()
	out, err := e.Invoke(context.Background(), InvokeRequest{URL: endpoint, Proto: sampleProto, Method: "/demo.Greeter/SayHello", Body: `{"name":"otto"}`, Headers: []KV{{Key: "connection", Value: "x-remove"}, {Key: "x-remove", Value: "connection-only"}, {Key: "x-keep", Value: "yes"}, {Key: "upgrade", Value: "h2c"}, {Key: "keep-alive", Value: "5"}, {Key: "proxy-connection", Value: "keep-alive"}, {Key: "transfer-encoding", Value: "chunked"}}}, Policy{AllowLocal: true})
	if err != nil || out.Status != 200 {
		t.Fatal("source strips connection metadata before actual RPC", out, err)
	}
	h := <-seen
	for _, key := range []string{"connection", "x-remove", "upgrade", "keep-alive", "proxy-connection", "transfer-encoding"} {
		if h.Get(key) != "" {
			t.Errorf("source hyper header %s was not removed", key)
		}
	}
	if h.Get("x-keep") != "yes" {
		t.Fatal("unrelated caller metadata was lost", h)
	}
}
