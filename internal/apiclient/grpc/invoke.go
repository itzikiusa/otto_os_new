package grpcclient

import (
	"context"
	"encoding/json"
	"fmt"
	"golang.org/x/net/http/httpguts"
	g "google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/types/dynamicpb"
	"io"
	"otto/internal/apiclient/grpc/jsoncodec"
	"sort"
	"strings"
	"time"
)

func outgoing(headers []KV) metadata.MD {
	md := metadata.MD{}
	for _, h := range headers {
		keyBytes := []byte(h.Key)
		for i, b := range keyBytes {
			if b >= 'A' && b <= 'Z' {
				keyBytes[i] = b + ('a' - 'A')
			}
		}
		key := string(keyBytes)
		if strings.TrimSpace(key) == "" || strings.HasSuffix(key, "-bin") {
			continue
		}
		ok := httpguts.ValidHeaderFieldName(key) && httpguts.ValidHeaderFieldValue(h.Value)

		if ok {
			md.Set(key, h.Value)
		}
	}
	return md
}
func metadataJSON(md metadata.MD) []map[string]string {
	out := []map[string]string{}
	keys := []string{}
	for k := range md {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		for _, v := range md[k] {
			visible := true
			for _, b := range []byte(v) {
				if b != 9 && (b < 32 || b > 126) {
					visible = false
					break
				}
			}
			if !visible {
				continue
			}
			out = append(out, map[string]string{"key": k, "value": v})
		}
	}
	return out
}

const (
	sourceDeadlineDisplay = `code: 'Deadline expired before operation could complete', message: "no response within 60s"`
	maxGRPCCallTimeoutMS  = uint64(300_000)
)

func effectiveGRPCTimeout(defaultTimeout time.Duration, timeoutMS *uint64) (time.Duration, string, string) {
	if timeoutMS == nil || *timeoutMS == 0 {
		return defaultTimeout, "no response within 60s", sourceDeadlineDisplay
	}
	// Clamp in uint64 BEFORE converting to time.Duration so huge values (e.g. MaxUint64)
	// can never overflow int64 nanoseconds into a negative immediate deadline.
	ms := *timeoutMS
	if ms > maxGRPCCallTimeoutMS {
		ms = maxGRPCCallTimeoutMS
	}
	d := time.Duration(ms) * time.Millisecond
	var label string
	switch {
	case ms < 1000:
		label = fmt.Sprintf("%dms", ms)
	case ms%1000 == 0:
		label = fmt.Sprintf("%ds", ms/1000)
	default:
		label = fmt.Sprintf("%.1fs", d.Seconds())
	}
	msg := "no response within " + label
	display := fmt.Sprintf("code: 'Deadline expired before operation could complete', message: %q", msg)
	return d, msg, display
}

func rpcMessage(err error) string { return status.Convert(err).Message() }
func codeName(c codes.Code) string {
	if c == codes.Canceled {
		return "Cancelled"
	}
	return c.String()
}
func (e *Engine) Invoke(parent context.Context, r InvokeRequest, policy Policy) (Response, error) {
	ctx, done, err := e.operation(parent)
	if err != nil {
		return Response{}, err
	}
	defer done()
	callBudget, deadlineMsg, deadlineDisplay := effectiveGRPCTimeout(e.callTimeout, r.TimeoutMS)
	ctx, cancel := context.WithTimeout(ctx, callBudget)
	defer cancel()
	var p *descriptorPool
	if strings.TrimSpace(r.Proto) == "" {
		p, err = e.reflected(ctx, r.URL, r.Headers, policy.AllowLocal, false)
	} else {
		p, err = e.compile(ctx, r.Proto)
	}
	if err != nil {
		if ctx.Err() == context.DeadlineExceeded {
			return Response{}, upstream(deadlineDisplay)
		}
		return Response{}, err
	}
	method := findMethod(p, r.Method)
	if method == nil {
		return Response{}, invalid("method not found: " + r.Method)
	}
	if method.IsStreamingClient() {
		return Response{}, invalid("client-streaming gRPC methods are not supported")
	}
	body := r.Body
	if strings.TrimSpace(body) == "" {
		body = "{}"
	}
	resolver := dynamicpb.NewTypes(p.files)
	request, decodeErr := jsoncodec.Decode(method.Input(), []byte(body), resolver)
	if decodeErr != nil {
		err = decodeErr
		return Response{}, invalid("request JSON does not match message: " + err.Error())
	}
	started := time.Now()
	trace := []TraceStep{{Label: "Request", Detail: "gRPC " + r.URL + " " + r.Method, Level: "info"}}
	conn, release, err := e.channel(ctx, r.URL, policy.AllowLocal)
	if err != nil {
		if ctx.Err() == context.DeadlineExceeded && parent.Err() == nil {
			return Response{}, upstream(deadlineDisplay)
		}
		return Response{}, err
	}
	defer release()
	elapsed := func() int64 { return time.Since(started).Milliseconds() }
	ms := elapsed()
	trace = append(trace, TraceStep{Label: "Connected", Detail: r.URL, MS: &ms, Level: "timing"})
	if !strings.HasPrefix(r.Method, "/") || strings.ContainsAny(r.Method, " ?#\r\n") {
		return Response{}, invalid("bad method path: invalid path")
	}
	ctx = context.WithValue(ctx, wireResolverKey{}, resolver)
	ctx = metadata.NewOutgoingContext(ctx, outgoing(r.Headers))
	callStart := time.Now()
	var header, trailers metadata.MD
	var responseBody string
	truncated := false
	if method.IsStreamingServer() {
		stream, callErr := conn.NewStream(ctx, &g.StreamDesc{ServerStreams: true}, r.Method)
		if callErr == nil {
			callErr = stream.SendMsg(request)
		}
		if callErr == nil {
			callErr = stream.CloseSend()
		}
		if callErr == nil {
			header, callErr = stream.Header()
		}
		collected := streamCollector{messages: []any{}}
		if callErr == nil {
			for {
				reply := dynamicpb.NewMessage(method.Output())
				readErr := stream.RecvMsg(reply)
				if readErr == io.EOF {
					break
				}
				if readErr != nil {
					if ctx.Err() == context.DeadlineExceeded {
						truncated = true
						break
					}
					callErr = readErr
					break
				}
				b, err := jsoncodec.ValueJSON(reply, resolver)
				var v any = json.RawMessage(b)
				if err != nil {
					v = nil
				}
				if !collected.push(v) {
					break
				}
			}
		}
		if stream != nil {
			trailers = stream.Trailer()
		}
		err = callErr
		truncated = truncated || collected.truncated
		b, _ := sourceJSON(collected.messages, true)
		responseBody = string(b)
	} else {
		reply := dynamicpb.NewMessage(method.Output())
		err = conn.Invoke(ctx, r.Method, request, reply, g.Header(&header), g.Trailer(&trailers))
		if err == nil {
			body, encodeErr := jsoncodec.Pretty(reply, resolver)
			if encodeErr != nil {
				b, _ := sourceJSON(map[string]string{"error": "serialize response: " + encodeErr.Error()}, false)
				body = string(b)
			}
			responseBody = body
		}
	}
	if !method.IsStreamingServer() && err == nil {
		if header == nil {
			header = metadata.MD{}
		}
		for key, values := range trailers {
			header[key] = append([]string(nil), values...)
		}
		// grpc-go consumes this terminal status; tonic exposes it in unary metadata.
		header.Set("grpc-status", "0")
	}
	duration := elapsed()
	contentType := "application/grpc+json"
	out := Response{Headers: metadataJSON(header), Body: responseBody, Status: 200, StatusText: "OK", Truncated: truncated, DurationMS: duration, ContentType: &contentType, Trace: trace}
	callMS := time.Since(callStart).Milliseconds()
	if err == nil {
		detail := "message received"
		if truncated {
			detail = "stream cut at the time / size limit (partial)"
		} else if method.IsStreamingServer() {
			detail = "stream complete"
		}
		out.Trace = append(out.Trace, TraceStep{Label: "Response", Detail: detail, MS: &callMS, Level: "timing"}, TraceStep{Label: "Completed", Detail: "OK (grpc-status 0)", MS: &duration, Level: "success"})
	} else {
		st := status.Convert(err)
		name := codeName(st.Code())
		message := st.Message()
		if ctx.Err() == context.DeadlineExceeded && parent.Err() == nil {
			message = deadlineMsg
		}
		b, _ := sourceJSON(map[string]any{"grpc_status": int(st.Code()), "grpc_status_name": name, "message": message}, false)
		out.Status = 500
		out.StatusText = "gRPC " + name
		out.Headers = []map[string]string{{"key": "grpc-status", "value": fmt.Sprint(int(st.Code()))}}
		out.Body = string(b)
		out.Truncated = false
		out.Trace = append(out.Trace, TraceStep{Label: "Completed", Detail: fmt.Sprintf("grpc-status %d %s", st.Code(), name), MS: &duration, Level: "error"})
	}
	out.SizeBytes = int64(len(out.Body))
	return out, nil
}

type streamCollector struct {
	messages  []any
	bytes     int
	truncated bool
}

func (c *streamCollector) push(value any) bool {
	b, err := sourceJSON(value, false)
	if err != nil {
		b = []byte("null")
		value = nil
	}
	if len(c.messages) >= 1000 || c.bytes+len(b) > 5*1024*1024 {
		c.truncated = true
		return false
	}
	c.bytes += len(b)
	c.messages = append(c.messages, value)
	return true
}
