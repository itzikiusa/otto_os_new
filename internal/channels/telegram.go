package channels

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"mime/multipart"
	"net/http"
	"net/textproto"
	"otto/internal/channelmodel"
	"otto/internal/orderedjson"
	"otto/internal/serdejson"
	"strconv"
	"strings"
)

type TelegramAdapter struct {
	token, base  string
	http, upload *http.Client
}

func NewTelegramAdapter(token string) *TelegramAdapter {
	normal, upload := sharedOutboundClients()
	return telegramAt(token, "https://api.telegram.org", normal, upload)
}
func telegramAt(token, base string, normal, upload *http.Client) *TelegramAdapter {
	return &TelegramAdapter{token, strings.TrimSuffix(base, "/"), normal, upload}
}
func (a *TelegramAdapter) apiURL(method string) string {
	return a.base + "/bot" + a.token + "/" + method
}
func scrubToken(s, token string) string {
	if token == "" {
		return s
	}
	return strings.ReplaceAll(s, token, "<redacted>")
}

type telegramResult uint8

const (
	telegramMessageResult telegramResult = iota
	telegramValueResult
	telegramBoolResult
)

type telegramResponse struct {
	OK          bool
	Result      json.RawMessage
	Description string
}

func schemaRef(s serdejson.Schema) *serdejson.Schema { return &s }
func telegramMessageSchema() serdejson.Schema {
	user := serdejson.Schema{Name: "TgUser", Fields: []serdejson.Field{{Name: "id", Kind: serdejson.Int64, Required: true}, {Name: "username", Kind: serdejson.String, Nullable: true, Default: true}, {Name: "first_name", Kind: serdejson.String, Nullable: true, Default: true}}}
	chat := serdejson.Schema{Name: "TgChat", Fields: []serdejson.Field{{Name: "id", Kind: serdejson.Int64, Required: true}}}
	fields := []serdejson.Field{{Name: "message_id", Kind: serdejson.Int64, Required: true}, {Name: "from", Kind: serdejson.Struct, Schema: &user, Nullable: true}, {Name: "chat", Kind: serdejson.Struct, Schema: &chat, Required: true}, {Name: "text", Kind: serdejson.String, Nullable: true}, {Name: "caption", Kind: serdejson.String, Nullable: true, Default: true}, {Name: "message_thread_id", Kind: serdejson.Int64, Nullable: true}}
	for _, s := range []string{"photo", "document", "video", "voice", "audio"} {
		fields = append(fields, serdejson.Field{Name: s, Kind: serdejson.Value, Nullable: true, Default: true})
	}
	return serdejson.Schema{Name: "TgMessage", Fields: fields}
}
func decodeTelegram(raw []byte, status int, token string, kind telegramResult) (telegramResponse, error) {
	result := serdejson.Field{Name: "result", Kind: serdejson.Value, Nullable: true}
	switch kind {
	case telegramMessageResult:
		result.Kind = serdejson.Struct
		result.Schema = schemaRef(telegramMessageSchema())
	case telegramBoolResult:
		result.Kind = serdejson.Bool
	}
	parameters := serdejson.Schema{Name: "TgParameters", Fields: []serdejson.Field{{Name: "retry_after", Kind: serdejson.Uint64, Nullable: true}}}
	schema := serdejson.Schema{Name: "TgResponse", Fields: []serdejson.Field{{Name: "ok", Kind: serdejson.Bool, Required: true}, result, {Name: "description", Kind: serdejson.String, Nullable: true}, {Name: "parameters", Kind: serdejson.Struct, Schema: &parameters, Nullable: true, Default: true}}}
	m, e := serdejson.Parse(raw, schema)
	if e != nil {
		if status >= 200 && status < 300 {
			return telegramResponse{}, fmt.Errorf("%s", scrubToken("unreadable Telegram reply: "+e.Plain(), token))
		}
		text := http.StatusText(status)
		if text == "" {
			text = "<unknown status code>"
		}
		return telegramResponse{}, fmt.Errorf("Telegram API returned HTTP %d %s", status, text)
	}
	var v telegramResponse
	_ = json.Unmarshal(m["ok"], &v.OK)
	v.Result = m["result"]
	_ = json.Unmarshal(m["description"], &v.Description)
	if status < 200 || status >= 300 {
		v.OK = false
	}
	if !v.OK && status == 429 && !strings.Contains(v.Description, "429") && !strings.Contains(v.Description, "Too Many") {
		v.Description = "HTTP 429 Too Many Requests: " + v.Description
	}
	if !v.OK {
		if p := m["parameters"]; len(p) > 0 && string(p) != "null" {
			var fields map[string]json.RawMessage
			_ = json.Unmarshal(p, &fields)
			if n := fields["retry_after"]; len(n) > 0 && string(n) != "null" {
				var seconds uint64
				_ = json.Unmarshal(n, &seconds)
				v.Description = fmt.Sprintf("Too Many Requests: retry after %d; %s", seconds, v.Description)
			}
		}
	}
	return v, nil
}
func (a *TelegramAdapter) post(ctx context.Context, method string, body any, kind telegramResult) (telegramResponse, error) {
	resp, e := postJSON(ctx, a.http, a.apiURL(method), body, nil)
	if e != nil {
		return telegramResponse{}, fmt.Errorf("%s", scrubToken(e.Error(), a.token))
	}
	raw, e := responseBytes(resp)
	if e != nil {
		return telegramResponse{}, fmt.Errorf("%s", scrubToken(e.Error(), a.token))
	}
	return decodeTelegram(raw, resp.StatusCode, a.token, kind)
}
func threadBody(chat, text string, thread *string) *orderedjson.Object {
	body := orderedjson.New()
	body.Set("chat_id", chat)
	body.Set("text", text)
	if thread != nil {
		n, e := strconv.ParseInt(*thread, 10, 64)
		if e != nil {
			n = 0
		}
		body.Set("reply_to_message_id", n)
		body.Set("allow_sending_without_reply", true)
	}
	return body
}
func telegramMessageID(raw json.RawMessage) string {
	if len(raw) == 0 || string(raw) == "null" {
		return ""
	}
	var m map[string]json.RawMessage
	_ = json.Unmarshal(raw, &m)
	var n int64
	_ = json.Unmarshal(m["message_id"], &n)
	return strconv.FormatInt(n, 10)
}
func (a *TelegramAdapter) Send(ctx context.Context, chat string, thread *string, text string) (string, error) {
	v, e := a.post(ctx, "sendMessage", threadBody(chat, text, thread), telegramMessageResult)
	if e != nil {
		return "", e
	}
	if !v.OK {
		return "", fmt.Errorf("Telegram sendMessage failed: %s", v.Description)
	}
	return telegramMessageID(v.Result), nil
}
func (a *TelegramAdapter) SendFormatted(ctx context.Context, chat string, thread *string, text string) (string, error) {
	body := threadBody(chat, ToTelegramHTML(text), thread)
	body.Set("parse_mode", "HTML")
	v, e := a.post(ctx, "sendMessage", body, telegramMessageResult)
	if e != nil {
		return "", e
	}
	if !v.OK {
		if strings.Contains(v.Description, "can't parse") || strings.Contains(v.Description, "parse entities") || strings.Contains(v.Description, "too long") {
			return a.Send(ctx, chat, thread, text)
		}
		return "", fmt.Errorf("Telegram sendMessage (formatted) failed: %s", v.Description)
	}
	return telegramMessageID(v.Result), nil
}
func (a *TelegramAdapter) SendNotice(ctx context.Context, chat string, thread *string, text string) (string, error) {
	return a.Send(ctx, chat, thread, text)
}
func (a *TelegramAdapter) Edit(ctx context.Context, chat, id, text string) error {
	n, e := strconv.ParseInt(id, 10, 64)
	if e != nil {
		n = 0
	}
	v, e := a.post(ctx, "editMessageText", struct {
		Chat string `json:"chat_id"`
		ID   int64  `json:"message_id"`
		Text string `json:"text"`
	}{chat, n, text}, telegramValueResult)
	if e != nil {
		return e
	}
	if !v.OK && !strings.Contains(v.Description, "message is not modified") {
		return fmt.Errorf("Telegram editMessageText failed: %s", v.Description)
	}
	return nil
}
func (a *TelegramAdapter) Typing(ctx context.Context, chat string) error {
	v, e := a.post(ctx, "sendChatAction", struct {
		Chat   string `json:"chat_id"`
		Action string `json:"action"`
	}{chat, "typing"}, telegramBoolResult)
	if e != nil {
		return e
	}
	if !v.OK {
		return fmt.Errorf("Telegram sendChatAction failed: %s", v.Description)
	}
	return nil
}
func (a *TelegramAdapter) SupportsTyping() bool          { return true }
func (a *TelegramAdapter) Channel() channelmodel.Channel { return channelmodel.Telegram }
func (a *TelegramAdapter) Upload(ctx context.Context, chat string, thread *string, filename string, content []byte) error {
	var buf bytes.Buffer
	form := multipart.NewWriter(&buf)
	_ = form.WriteField("chat_id", chat)
	escape := strings.NewReplacer("\\", "\\\\", `"`, `\"`, "\r", "%0D", "\n", "%0A")
	headers := textproto.MIMEHeader{}
	headers.Set("Content-Disposition", `form-data; name="document"; filename="`+escape.Replace(filename)+`"`)
	headers.Set("Content-Type", "application/octet-stream")
	part, e := form.CreatePart(headers)
	if e != nil {
		return e
	}
	if _, e = part.Write(content); e != nil {
		return e
	}
	if thread != nil {
		if n, e := strconv.ParseInt(*thread, 10, 64); e == nil {
			_ = form.WriteField("reply_to_message_id", strconv.FormatInt(n, 10))
			_ = form.WriteField("allow_sending_without_reply", "true")
		}
	}
	if e = form.Close(); e != nil {
		return e
	}
	r, e := http.NewRequestWithContext(ctx, "POST", a.apiURL("sendDocument"), &buf)
	if e != nil {
		return fmt.Errorf("%s", scrubToken(e.Error(), a.token))
	}
	r.Header.Set("Content-Type", form.FormDataContentType())
	resp, e := a.upload.Do(r)
	if e != nil {
		return fmt.Errorf("%s", scrubToken(e.Error(), a.token))
	}
	raw, e := responseBytes(resp)
	if e != nil {
		return fmt.Errorf("%s", scrubToken(e.Error(), a.token))
	}
	v, e := decodeTelegram(raw, resp.StatusCode, a.token, telegramValueResult)
	if e != nil {
		return e
	}
	if !v.OK {
		return fmt.Errorf("Telegram sendDocument failed: %s", v.Description)
	}
	return nil
}

var _ Adapter = (*TelegramAdapter)(nil)
