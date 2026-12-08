package grpcclient

import (
	"context"
	"encoding/json"
	g "google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/reflect/protoreflect"
	"google.golang.org/protobuf/types/dynamicpb"
	"net"
	"strings"
	"testing"
	"time"
)

func TestRealServerStreamCapsTimeoutAndLateStatus(t *testing.T) {
	source := sampleProto + `service Watcher{rpc Watch(HelloRequest)returns(stream HelloReply);}`
	e, _ := New(Options{})
	defer e.Close()
	pool, err := e.compile(context.Background(), source)
	if err != nil {
		t.Fatal(err)
	}
	method := findMethod(pool, "/demo.Watcher/Watch")
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	server := g.NewServer()
	server.RegisterService(&g.ServiceDesc{ServiceName: "demo.Watcher", HandlerType: (*interface{})(nil), Streams: []g.StreamDesc{{StreamName: "Watch", ServerStreams: true, Handler: func(_ any, s g.ServerStream) error {
		req := dynamicpb.NewMessage(method.Input())
		if e := s.RecvMsg(req); e != nil {
			return e
		}
		mode := req.Get(method.Input().Fields().ByName("name")).String()
		count := 1
		if mode == "empty-wait" {
			count = 0
			if err := s.SendHeader(metadata.Pairs("x-initial", "empty")); err != nil {
				return err
			}
		}
		message := "hello"
		switch mode {
		case "messages":
			count = 1001
		case "exact":
			count = 1000
		case "bytes":
			count = 2
			message = strings.Repeat("x", 5*1024*1024/2)
		case "html":
			count = 2
			message = strings.Repeat("<", 1024*1024)
		}
		for i := 0; i < count; i++ {
			reply := dynamicpb.NewMessage(method.Output())
			reply.Set(method.Output().Fields().ByName("message"), protoreflect.ValueOfString(message))
			if e := s.SendMsg(reply); e != nil {
				return e
			}
		}
		if mode == "late-error" {
			return status.Error(codes.DataLoss, "late data loss")
		}
		if mode == "wait" || mode == "empty-wait" {
			<-s.Context().Done()
			return s.Context().Err()
		}
		return nil
	}}}}, nil)
	go server.Serve(listener)
	defer server.Stop()
	for _, tc := range []struct {
		mode      string
		count     int
		truncated bool
		status    uint16
	}{{"messages", 1000, true, 200}, {"exact", 1000, false, 200}, {"bytes", 1, true, 200}, {"html", 2, false, 200}, {"wait", 1, true, 200}, {"empty-wait", 0, true, 200}, {"late-error", 0, false, 500}} {
		t.Run(tc.mode, func(t *testing.T) {
			e.callTimeout = 60 * time.Second
			if tc.mode == "wait" || tc.mode == "empty-wait" {
				e.callTimeout = 60 * time.Millisecond
			}
			body, _ := json.Marshal(map[string]string{"name": tc.mode})
			out, err := e.Invoke(context.Background(), InvokeRequest{URL: "http://" + listener.Addr().String(), Proto: source, Method: "/demo.Watcher/Watch", Body: string(body)}, Policy{AllowLocal: true})
			if err != nil || out.Status != tc.status || out.Truncated != tc.truncated {
				t.Fatal(out.Status, out.Truncated, err)
			}
			if tc.status == 200 {
				var v []any
				if err = json.Unmarshal([]byte(out.Body), &v); err != nil || len(v) != tc.count {
					t.Fatal(len(v), err)
				}
			} else if !strings.Contains(out.Body, "late data loss") {
				t.Fatal(out.Body)
			}
		})
	}
}
