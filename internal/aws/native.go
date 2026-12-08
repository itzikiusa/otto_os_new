package aws

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"sort"
	"strings"
	"sync"
	"time"

	"otto/internal/core"
)

const NativeTimeout = 20 * time.Second
const NativeTokenPrefix = "n1:"
const nativeTransport = "native transport: "

type NativeMode string

const (
	NativeAWS NativeMode = "aws"
	NativeOff NativeMode = "off"
)

func NativeModeFromEnv(value string) NativeMode {
	switch value {
	case "off", "0", "false":
		return NativeOff
	}
	return NativeAWS
}

type NativeTarget struct {
	AccessKeyID, SecretAccessKey string
	SessionToken                 *string
	Region, Endpoint             string
}

func (t NativeTarget) String() string {
	return fmt.Sprintf("NativeTarget{Region:%q Endpoint:%q}", t.Region, t.Endpoint)
}
func NativeTargetFromEnv(mode NativeMode, endpoint string, env [][2]string) *NativeTarget {
	if mode == NativeOff {
		return nil
	}
	get := func(k string) string {
		for i := len(env) - 1; i >= 0; i-- {
			if env[i][0] == k {
				return env[i][1]
			}
		}
		return ""
	}
	if get("AWS_ENDPOINT_URL") != "" || get("AWS_CA_BUNDLE") != "" {
		return nil
	}
	region := get("AWS_REGION")
	if region == "" || len(region) > 32 || strings.HasPrefix(region, "us-iso") || strings.HasPrefix(region, "eu-isoe") {
		return nil
	}
	for _, c := range region {
		if !(c >= 'a' && c <= 'z' || c >= '0' && c <= '9' || c == '-') {
			return nil
		}
	}
	ak, sk := get("AWS_ACCESS_KEY_ID"), get("AWS_SECRET_ACCESS_KEY")
	if ak == "" || sk == "" {
		return nil
	}
	var token *string
	if v := get("AWS_SESSION_TOKEN"); v != "" {
		token = &v
	}
	return &NativeTarget{ak, sk, token, region, strings.TrimRight(endpoint, "/")}
}
func HostFor(service, region string) string {
	suffix := "amazonaws.com"
	if strings.HasPrefix(region, "cn-") {
		suffix += ".cn"
	}
	return service + "." + region + "." + suffix
}
func shaHex(b []byte) string { h := sha256.Sum256(b); return hex.EncodeToString(h[:]) }
func signHMAC(key []byte, msg string) []byte {
	h := hmac.New(sha256.New, key)
	h.Write([]byte(msg))
	return h.Sum(nil)
}
func Authorization(method, path string, headers [][2]string, body []byte, accessKey, secretKey, region, service string, now time.Time) string {
	amzDate := now.UTC().Format("20060102T150405Z")
	date := amzDate[:8]
	hs := make([][2]string, len(headers))
	for i, h := range headers {
		hs[i] = [2]string{strings.ToLower(h[0]), strings.TrimSpace(h[1])}
	}
	sort.Slice(hs, func(i, j int) bool {
		if hs[i][0] == hs[j][0] {
			return hs[i][1] < hs[j][1]
		}
		return hs[i][0] < hs[j][0]
	})
	var canonical strings.Builder
	names := make([]string, len(hs))
	for i, h := range hs {
		canonical.WriteString(h[0] + ":" + h[1] + "\n")
		names[i] = h[0]
	}
	signed := strings.Join(names, ";")
	request := method + "\n" + path + "\n\n" + canonical.String() + "\n" + signed + "\n" + shaHex(body)
	scope := date + "/" + region + "/" + service + "/aws4_request"
	toSign := "AWS4-HMAC-SHA256\n" + amzDate + "\n" + scope + "\n" + shaHex([]byte(request))
	key := signHMAC([]byte("AWS4"+secretKey), date)
	key = signHMAC(key, region)
	key = signHMAC(key, service)
	key = signHMAC(key, "aws4_request")
	return "AWS4-HMAC-SHA256 Credential=" + accessKey + "/" + scope + ", SignedHeaders=" + signed + ", Signature=" + hex.EncodeToString(signHMAC(key, toSign))
}

type NativeOptions struct {
	Mode     NativeMode
	Endpoint string
	Client   *http.Client
	Now      func() time.Time
}
type NativeClient struct {
	mode     NativeMode
	endpoint string
	client   *http.Client
	now      func() time.Time
	mu       sync.Mutex
	failed   map[string]time.Time
}

func NewNativeClient(o NativeOptions) *NativeClient {
	if o.Client == nil {
		transport := http.DefaultTransport.(*http.Transport).Clone()
		transport.IdleConnTimeout = 90 * time.Second
		o.Client = &http.Client{Transport: transport, Timeout: NativeTimeout}
	}
	if o.Now == nil {
		o.Now = time.Now
	}
	if o.Mode == "" {
		o.Mode = NativeModeFromEnv(os.Getenv("OTTO_AWS_NATIVE"))
	}
	return &NativeClient{mode: o.Mode, endpoint: o.Endpoint, client: o.Client, now: o.Now, failed: map[string]time.Time{}}
}
func (c *NativeClient) transportError(url, message string) error {
	c.mu.Lock()
	c.failed[url] = time.Now()
	c.mu.Unlock()
	return core.Error{Kind: core.Upstream, Detail: nativeTransport + message}
}
func NativeFallback(e error) bool {
	var typed core.Error
	return errors.As(e, &typed) && typed.Kind == core.Upstream && strings.HasPrefix(typed.Detail, nativeTransport)
}
func NativeAPIError(status int, code, message, operation string) error {
	if n := strings.LastIndexByte(code, '#'); n >= 0 {
		code = code[n+1:]
	}
	if code == "" {
		code = fmt.Sprintf("HTTP %d", status)
	}
	return ErrorFor(CLIOutput{Status: 254, Stderr: fmt.Sprintf("An error occurred (%s) when calling the %s operation: %s", code, operation, message)})
}
func (c *NativeClient) post(ctx context.Context, t NativeTarget, service, contentType string, target *string, body []byte) (int, string, string, error) {
	host := HostFor(service, t.Region)
	url := "https://" + host + "/"
	if t.Endpoint != "" {
		url = strings.TrimRight(t.Endpoint, "/") + "/"
	}
	c.mu.Lock()
	at, failed := c.failed[url]
	c.mu.Unlock()
	if failed && time.Since(at) < 300*time.Second {
		return 0, "", url, core.Error{Kind: core.Upstream, Detail: nativeTransport + service + ": recent failure"}
	}
	now := c.now()
	headers := [][2]string{{"host", host}, {"content-type", contentType}, {"x-amz-date", now.UTC().Format("20060102T150405Z")}}
	if t.SessionToken != nil {
		headers = append(headers, [2]string{"x-amz-security-token", *t.SessionToken})
	}
	if target != nil {
		headers = append(headers, [2]string{"x-amz-target", *target})
	}
	requestCtx, cancel := context.WithTimeout(ctx, NativeTimeout)
	defer cancel()
	req, e := http.NewRequestWithContext(requestCtx, "POST", url, bytes.NewReader(body))
	if e != nil {
		return 0, "", url, c.transportError(url, service+": invalid endpoint")
	}
	req.Host = host
	for _, h := range headers {
		if h[0] != "host" {
			req.Header.Set(h[0], h[1])
		}
	}
	req.Header.Set("authorization", Authorization("POST", "/", headers, body, t.AccessKeyID, t.SecretAccessKey, t.Region, service, now))
	nativeCalls.Add(1)
	resp, e := c.client.Do(req)
	if e != nil {
		return 0, "", url, c.transportError(url, service+": request failed")
	}
	defer resp.Body.Close()
	b, e := io.ReadAll(resp.Body)
	if e != nil {
		return 0, "", url, c.transportError(url, service+": response read failed")
	}
	return resp.StatusCode, lossyUTF8(b), url, nil
}
func (c *NativeClient) JSONCall(ctx context.Context, t NativeTarget, service, prefix, operation string, input any) (any, error) {
	body, e := json.Marshal(input)
	if e != nil {
		return nil, internal(e)
	}
	th := prefix + "." + operation
	status, raw, url, e := c.post(ctx, t, service, "application/x-amz-json-1.1", &th, body)
	if e != nil {
		return nil, e
	}
	v, e := ParseStdout(raw)
	if e != nil || strings.TrimSpace(raw) == "" {
		if status >= 200 && status < 300 || status == 407 {
			return nil, c.transportError(url, fmt.Sprintf("%s: non-JSON answer (HTTP %d)", service, status))
		}
		v = nil
	}
	if status >= 200 && status < 300 {
		return v, nil
	}
	code, _ := text(v, "__type")
	message, ok := text(v, "message")
	if !ok {
		message, ok = text(v, "Message")
	}
	if !ok {
		message = raw
	}
	return nil, NativeAPIError(status, code, message, operation)
}
func NativeToken(token string) (string, bool) { return strings.CutPrefix(token, NativeTokenPrefix) }
func ForeignTokenError() error                { return invalid("this page token has expired — reload the list") }
func mapField(v any, key string) any          { m, _ := v.(map[string]any); return m[key] }
func array(v any) []any                       { a, _ := v.([]any); return a }
func (c *NativeClient) FilterLogEvents(ctx context.Context, t NativeTarget, input map[string]any, max int) (any, error) {
	in := map[string]any{}
	for k, v := range input {
		in[k] = v
	}
	events := []any{}
	next := ""
	for range 10 {
		limit := max - len(events)
		if limit < 1 {
			limit = 1
		}
		if limit > 10000 {
			limit = 10000
		}
		in["limit"] = limit
		v, e := c.JSONCall(ctx, t, "logs", "Logs_20140328", "FilterLogEvents", in)
		if e != nil {
			return nil, e
		}
		events = append(events, array(mapField(v, "events"))...)
		next, _ = text(v, "nextToken")
		if next == "" || len(events) >= max {
			break
		}
		in["nextToken"] = next
	}
	if len(events) > max {
		events = events[:max]
	}
	out := map[string]any{"events": events}
	if next != "" {
		out["NextToken"] = NativeTokenPrefix + next
	}
	return out, nil
}
func FormEncode(s string) string {
	var out strings.Builder
	const hex = "0123456789ABCDEF"
	for _, b := range []byte(s) {
		if b >= 'a' && b <= 'z' || b >= 'A' && b <= 'Z' || b >= '0' && b <= '9' || strings.ContainsRune("-_.~", rune(b)) {
			out.WriteByte(b)
		} else {
			out.WriteByte('%')
			out.WriteByte(hex[b>>4])
			out.WriteByte(hex[b&15])
		}
	}
	return out.String()
}

// Keep XML element local names: AWS query responses use a default namespace.
type xmlNode struct {
	Name     xml.Name
	Text     string
	Children []xmlNode
}

func (n *xmlNode) UnmarshalXML(d *xml.Decoder, start xml.StartElement) error {
	n.Name = start.Name
	for {
		tok, e := d.Token()
		if e != nil {
			return e
		}
		switch x := tok.(type) {
		case xml.StartElement:
			var ch xmlNode
			if e := d.DecodeElement(&ch, &x); e != nil {
				return e
			}
			n.Children = append(n.Children, ch)
		case xml.CharData:
			n.Text += string(x)
		case xml.EndElement:
			return nil
		}
	}
}
func (n xmlNode) child(name string) *xmlNode {
	for _, ch := range n.Children {
		if ch.Name.Local == name {
			return &ch
		}
	}
	return nil
}
func (n xmlNode) text(name string) *string {
	ch := n.child(name)
	if ch == nil || ch.Text == "" {
		return nil
	}
	v := ch.Text
	return &v
}
func (n xmlNode) find(name string) *xmlNode {
	if n.Name.Local == name {
		return &n
	}
	for _, ch := range n.Children {
		if got := ch.find(name); got != nil {
			return got
		}
	}
	return nil
}
func xmlItems(n *xmlNode) []xmlNode {
	out := []xmlNode{}
	if n != nil {
		for _, ch := range n.Children {
			if ch.Name.Local == "item" {
				out = append(out, ch)
			}
		}
	}
	return out
}
func ptrValue(p *string) any {
	if p == nil {
		return nil
	}
	return *p
}
func xmlInstance(n xmlNode) map[string]any {
	out := map[string]any{}
	for _, pair := range [][2]string{{"InstanceId", "instanceId"}, {"InstanceType", "instanceType"}, {"PrivateIpAddress", "privateIpAddress"}, {"PublicIpAddress", "ipAddress"}, {"LaunchTime", "launchTime"}, {"PlatformDetails", "platformDetails"}, {"Platform", "platform"}, {"VpcId", "vpcId"}, {"SubnetId", "subnetId"}} {
		if v := n.text(pair[1]); v != nil {
			out[pair[0]] = *v
		}
	}
	if st := n.child("instanceState"); st != nil {
		out["State"] = map[string]any{"Name": ptrValue(st.text("name"))}
	}
	if p := n.child("placement"); p != nil {
		out["Placement"] = map[string]any{"AvailabilityZone": ptrValue(p.text("availabilityZone"))}
	}
	if tags := n.child("tagSet"); tags != nil {
		a := []any{}
		for _, t := range xmlItems(tags) {
			value := ""
			if v := t.text("value"); v != nil {
				value = *v
			}
			a = append(a, map[string]any{"Key": ptrValue(t.text("key")), "Value": value})
		}
		out["Tags"] = a
	}
	return out
}

const ec2MaxPages = 20

type ec2RawPage struct {
	status int
	body   string
	url    string
	err    error
}

func (c *NativeClient) queryEC2Page(ctx context.Context, t NativeTarget, state *string, ids []string, token string) ec2RawPage {
	form := [][2]string{{"Action", "DescribeInstances"}, {"Version", "2016-11-15"}}
	if len(ids) == 0 {
		form = append(form, [2]string{"MaxResults", "1000"})
	}
	for i, id := range ids {
		form = append(form, [2]string{fmt.Sprintf("InstanceId.%d", i+1), id})
	}
	if state != nil {
		form = append(form, [2]string{"Filter.1.Name", "instance-state-name"}, [2]string{"Filter.1.Value.1", *state})
	}
	if token != "" {
		form = append(form, [2]string{"NextToken", token})
	}
	pairs := make([]string, len(form))
	for i, p := range form {
		pairs[i] = FormEncode(p[0]) + "=" + FormEncode(p[1])
	}
	status, raw, url, err := c.post(ctx, t, "ec2", "application/x-www-form-urlencoded; charset=utf-8", nil, []byte(strings.Join(pairs, "&")))
	return ec2RawPage{status: status, body: raw, url: url, err: err}
}

func (c *NativeClient) DescribeInstances(ctx context.Context, t NativeTarget, state *string, ids []string) (any, error) {
	return c.decodeEC2Pages(func(token string) ec2RawPage {
		return c.queryEC2Page(ctx, t, state, ids, token)
	})
}

func (c *NativeClient) decodeEC2Pages(fetch func(string) ec2RawPage) (any, error) {
	reservations := []any{}
	token := ""
	for range ec2MaxPages {
		page := fetch(token)
		if page.err != nil {
			return nil, page.err
		}
		var root xmlNode
		if err := xml.Unmarshal([]byte(page.body), &root); err != nil {
			return nil, c.transportError(page.url, "ec2: unreadable response")
		}
		if page.status < 200 || page.status >= 300 {
			code, message := "", ""
			if err := root.find("Error"); err != nil {
				if v := err.text("Code"); v != nil {
					code = *v
				}
				if v := err.text("Message"); v != nil {
					message = *v
				}
			}
			return nil, NativeAPIError(page.status, code, message, "DescribeInstances")
		}
		for _, reservation := range xmlItems(root.child("reservationSet")) {
			instances := []any{}
			for _, instance := range xmlItems(reservation.child("instancesSet")) {
				instances = append(instances, xmlInstance(instance))
			}
			reservations = append(reservations, map[string]any{"Instances": instances})
		}
		token = ""
		if v := root.text("nextToken"); v != nil {
			token = *v
		}
		if token == "" {
			break
		}
	}
	return map[string]any{"Reservations": reservations}, nil
}
