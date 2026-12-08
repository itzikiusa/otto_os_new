package channels

import (
	"bytes"
	"context"
	"fmt"
	"net/http"
	"net/url"
	"otto/internal/channelmodel"
	"otto/internal/orderedjson"
	"strconv"
	"strings"
	"sync"
	"time"
)

var outboundHTTP struct {
	once           sync.Once
	normal, upload *http.Client
}

func sharedOutboundClients() (*http.Client, *http.Client) {
	outboundHTTP.once.Do(func() {
		outboundHTTP.normal = buildHTTPClient(30 * time.Second)
		outboundHTTP.upload = buildHTTPClient(120 * time.Second)
	})
	return outboundHTTP.normal, outboundHTTP.upload
}

type SlackAdapter struct {
	token, base  string
	http, upload *http.Client
	threadDir    string
}

func NewSlackAdapter(token string) *SlackAdapter {
	normal, upload := sharedOutboundClients()
	return slackAt(token, "https://slack.com/api", normal, upload)
}
func slackAt(token, base string, normal, upload *http.Client) *SlackAdapter {
	return &SlackAdapter{token: token, base: strings.TrimSuffix(base, "/"), http: normal, upload: upload}
}
func slackRetryAfter(header string) uint64 {
	raw := strings.TrimSpace(header)
	if strings.HasPrefix(raw, "+") {
		raw = raw[1:]
	}
	n, e := strconv.ParseUint(raw, 10, 64)
	if e != nil || n == 0 {
		return 1
	}
	return n
}
func asciiHeader(v string) bool {
	for i := 0; i < len(v); i++ {
		if !(v[i] >= 32 && v[i] < 127 || v[i] == '\t') {
			return false
		}
	}
	return true
}
func slackHeaderRetry(resp *http.Response) uint64 {
	v := resp.Header.Get("Retry-After")
	if !asciiHeader(v) {
		return 1
	}
	return slackRetryAfter(v)
}
func slackAPI(resp *http.Response, method string) (*orderedjson.Object, error) {
	defer resp.Body.Close()
	if resp.StatusCode == 429 {
		return nil, fmt.Errorf("slack %s: ratelimited (retry after %ds)", method, slackHeaderRetry(resp))
	}
	if e := statusError(resp); e != nil {
		return nil, e
	}
	raw, e := responseBytes(resp)
	if e != nil {
		return nil, e
	}
	v, e := orderedjson.Decode(raw)
	if e != nil {
		return nil, e
	}
	obj, ok := v.(*orderedjson.Object)
	if !ok {
		return nil, fmt.Errorf("slack %s: unknown", method)
	}
	success, _ := obj.Get("ok")
	if success != true {
		message := objectString(obj, "error", "unknown")
		return nil, fmt.Errorf("slack %s: %s", method, message)
	}
	return obj, nil
}
func objectString(obj *orderedjson.Object, key, fallback string) string {
	v, ok := obj.Get(key)
	if !ok {
		return fallback
	}
	s, ok := v.(string)
	if !ok {
		return fallback
	}
	return s
}
func (a *SlackAdapter) headers() http.Header {
	return http.Header{"Authorization": []string{"Bearer " + a.token}}
}
func (a *SlackAdapter) send(ctx context.Context, chat string, thread *string, text string, formatted bool) (string, error) {
	body := orderedjson.New()
	body.Set("channel", chat)
	if formatted {
		body.Set("text", ToSlackMrkdwn(text))
		body.Set("mrkdwn", true)
	} else {
		body.Set("text", text)
	}
	if thread != nil {
		body.Set("thread_ts", *thread)
	}
	resp, e := postJSON(ctx, a.http, a.base+"/chat.postMessage", body, a.headers())
	if e != nil {
		return "", e
	}
	method := "chat.postMessage"
	if formatted {
		method += " (formatted)"
	}
	v, e := slackAPI(resp, method)
	if e != nil {
		return "", e
	}
	return objectString(v, "ts", ""), nil
}
func (a *SlackAdapter) Send(ctx context.Context, chat string, thread *string, text string) (string, error) {
	return a.send(ctx, chat, thread, text, false)
}
func (a *SlackAdapter) SendFormatted(ctx context.Context, chat string, thread *string, text string) (string, error) {
	return a.send(ctx, chat, thread, text, true)
}
func (a *SlackAdapter) SendNotice(ctx context.Context, chat string, thread *string, text string) (string, error) {
	return a.Send(ctx, chat, thread, text)
}
func (a *SlackAdapter) Edit(ctx context.Context, chat, id, text string) error {
	resp, e := postJSON(ctx, a.http, a.base+"/chat.update", struct {
		Channel string `json:"channel"`
		TS      string `json:"ts"`
		Text    string `json:"text"`
	}{chat, id, text}, a.headers())
	if e != nil {
		return e
	}
	_, e = slackAPI(resp, "chat.update")
	return e
}
func (a *SlackAdapter) Channel() channelmodel.Channel        { return channelmodel.Slack }
func (a *SlackAdapter) SupportsTyping() bool                 { return false }
func (a *SlackAdapter) Typing(context.Context, string) error { return nil }
func formEncode(s string) string {
	return strings.ReplaceAll(strings.ReplaceAll(url.QueryEscape(s), "~", "%7E"), "%2A", "*")
}
func postForm(ctx context.Context, client *http.Client, target string, pairs [][2]string, headers http.Header) (*http.Response, error) {
	parts := make([]string, len(pairs))
	for i, p := range pairs {
		parts[i] = formEncode(p[0]) + "=" + formEncode(p[1])
	}
	r, e := http.NewRequestWithContext(ctx, "POST", target, strings.NewReader(strings.Join(parts, "&")))
	if e != nil {
		return nil, e
	}
	r.Header = headers.Clone()
	if r.Header == nil {
		r.Header = make(http.Header)
	}
	r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	return client.Do(r)
}
func redactURL(e error, target string) string {
	out := strings.ReplaceAll(e.Error(), target, "<redacted-url>")
	if _, query, ok := strings.Cut(target, "?"); ok && query != "" {
		out = strings.ReplaceAll(out, query, "<redacted>")
	}
	return out
}
func (a *SlackAdapter) Upload(ctx context.Context, chat string, thread *string, filename string, content []byte) error {
	resp, e := postForm(ctx, a.http, a.base+"/files.getUploadURLExternal", [][2]string{{"filename", filename}, {"length", strconv.Itoa(len(content))}}, a.headers())
	if e != nil {
		return e
	}
	v, e := slackAPI(resp, "files.getUploadURLExternal")
	if e != nil {
		return e
	}
	target := objectString(v, "upload_url", "")
	if raw, ok := v.Get("upload_url"); !ok {
		return fmt.Errorf("slack getUploadURLExternal: missing upload_url")
	} else if _, ok := raw.(string); !ok {
		return fmt.Errorf("slack getUploadURLExternal: missing upload_url")
	}
	id := objectString(v, "file_id", "")
	if raw, ok := v.Get("file_id"); !ok {
		return fmt.Errorf("slack getUploadURLExternal: missing file_id")
	} else if _, ok := raw.(string); !ok {
		return fmt.Errorf("slack getUploadURLExternal: missing file_id")
	}
	r, e := http.NewRequestWithContext(ctx, "POST", target, bytes.NewReader(content))
	if e != nil {
		return fmt.Errorf("slack upload PUT: %s", redactURL(e, target))
	}
	resp, e = a.upload.Do(r)
	if e != nil {
		return fmt.Errorf("slack upload PUT: %s", redactURL(e, target))
	}
	if resp.StatusCode == 429 {
		n := slackHeaderRetry(resp)
		resp.Body.Close()
		return fmt.Errorf("slack upload PUT: ratelimited (retry after %ds)", n)
	}
	e = statusError(resp)
	resp.Body.Close()
	if e != nil {
		return fmt.Errorf("slack upload PUT: %s", redactURL(e, target))
	}
	files, e := jsonWire([]any{struct {
		ID    string `json:"id"`
		Title string `json:"title"`
	}{id, filename}})
	if e != nil {
		return e
	}
	pairs := [][2]string{{"files", string(files)}, {"channel_id", chat}}
	if thread != nil {
		pairs = append(pairs, [2]string{"thread_ts", *thread})
	}
	resp, e = postForm(ctx, a.http, a.base+"/files.completeUploadExternal", pairs, a.headers())
	if e != nil {
		return e
	}
	_, e = slackAPI(resp, "files.completeUploadExternal")
	return e
}

var _ Adapter = (*SlackAdapter)(nil)
