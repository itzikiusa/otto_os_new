package mcpstdio

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"
	"unicode/utf8"

	"otto/internal/mcp/outward"
	"otto/internal/mcp/profiles"
	"otto/internal/mcp/valuejson"
	"otto/internal/netguard"
	"otto/internal/orderedjson"
	"otto/internal/rustutf8"
	"otto/internal/serdejson"
)

const serverProtocolVersion = "2024-11-05"
const serverGetTimeout = 35 * time.Second

type serverContext struct {
	http        *http.Client
	base, token string
	profiles    *string
	version     string
}

// RunServer is source's sequential external helper. IO remains borrowed. A
// caller must unblock its reader on cancellation; this function does not spawn
// an orphan reader goroutine or close borrowed process stdin/stdout.
func RunServer(ctx context.Context, reader io.Reader, writer io.Writer, options Options) error {
	if ctx == nil || reader == nil || writer == nil {
		return errors.New("MCP server requires context and protocol IO")
	}
	if err := options.validate(); err != nil {
		return err
	}
	token, _ := environment(options.LookupEnv, "OTTO_API_TOKEN")
	if token == "" {
		return errors.New("OTTO_API_TOKEN not set (mint a restricted MCP token in the MCP Control Plane → Otto Server tab)")
	}
	base, ok := environment(options.LookupEnv, "OTTO_MCP_BASE")
	if !ok || strings.TrimSpace(base) == "" {
		var err error
		base, err = options.FallbackBase()
		if err != nil {
			return err
		}
	}
	client, closeClient, err := options.HTTPClient(ctx)
	if err != nil {
		return fmt.Errorf("build http client: %w", err)
	}
	if closeClient != nil {
		defer closeClient()
	}
	if client == nil || closeClient == nil {
		return errors.New("build http client: factory returned incomplete ownership")
	}
	filter, err := serverProfiles(options.Args, options.LookupEnv)
	if err != nil {
		return err
	}
	c := serverContext{http: client, base: base, token: token, profiles: filter, version: options.Version}
	input := bufio.NewReader(reader)
	for {
		if err := ctx.Err(); err != nil {
			return err
		}
		line, readErr := input.ReadString('\n')
		if readErr != nil && readErr != io.EOF {
			return fmt.Errorf("read stdin: %w", readErr)
		}
		if len(line) == 0 && readErr == io.EOF {
			return nil
		}
		if !utf8.ValidString(line) {
			return errors.New("read stdin: stream did not contain valid UTF-8")
		}
		line = strings.TrimSpace(line)
		if line != "" {
			message, decodeErr := orderedjson.Decode([]byte(line))
			var response any
			if decodeErr != nil {
				response = serverRPCError(nil, -32700, "parse error: "+decodeErr.Error())
			} else {
				response = c.handle(ctx, message)
			}
			if response != nil {
				if err := serverWriteLine(writer, response); err != nil {
					return err
				}
			}
		}
		if readErr == io.EOF {
			return nil
		}
	}
}
func serverObject(entries ...orderedjson.Entry) *orderedjson.Object {
	o := orderedjson.New()
	for _, entry := range entries {
		o.Set(entry.Key, entry.Value)
	}
	return o
}
func serverField(value any, key string) (any, bool) {
	if object, ok := value.(*orderedjson.Object); ok {
		return object.Get(key)
	}
	return nil, false
}
func serverValue(value any, key string) any     { v, _ := serverField(value, key); return v }
func serverString(value any, key string) string { v, _ := serverValue(value, key).(string); return v }
func serverRPCOK(id, result any) any {
	return serverObject(orderedjson.Entry{Key: "jsonrpc", Value: "2.0"}, orderedjson.Entry{Key: "id", Value: id}, orderedjson.Entry{Key: "result", Value: result})
}
func serverRPCError(id any, code int, message string) any {
	return serverObject(orderedjson.Entry{Key: "jsonrpc", Value: "2.0"}, orderedjson.Entry{Key: "id", Value: id}, orderedjson.Entry{Key: "error", Value: serverObject(orderedjson.Entry{Key: "code", Value: code}, orderedjson.Entry{Key: "message", Value: message})})
}
func serverToolResult(value any, failed bool) any {
	raw, err := valuejson.MarshalIndent(value)
	if err != nil {
		raw, _ = valuejson.Marshal(value)
	}
	return serverObject(orderedjson.Entry{Key: "content", Value: []any{serverObject(orderedjson.Entry{Key: "type", Value: "text"}, orderedjson.Entry{Key: "text", Value: string(raw)})}}, orderedjson.Entry{Key: "isError", Value: failed})
}
func serverWriteLine(writer io.Writer, value any) error {
	raw, err := valuejson.Marshal(value)
	if err != nil {
		return fmt.Errorf("encode: %w", err)
	}
	raw = append(raw, '\n')
	n, err := writer.Write(raw)
	if err == nil && n != len(raw) {
		err = io.ErrShortWrite
	}
	if err != nil {
		return fmt.Errorf("write: %w", err)
	}
	if flusher, ok := writer.(interface{ Flush() error }); ok {
		if err := flusher.Flush(); err != nil {
			return fmt.Errorf("flush: %w", err)
		}
	}
	return nil
}
func (c *serverContext) handle(ctx context.Context, message any) any {
	id, present := serverField(message, "id")
	if !present {
		return nil
	}
	method := serverString(message, "method")
	switch method {
	case "initialize":
		return serverRPCOK(id, serverObject(orderedjson.Entry{Key: "protocolVersion", Value: serverProtocolVersion}, orderedjson.Entry{Key: "capabilities", Value: serverObject(orderedjson.Entry{Key: "tools", Value: orderedjson.New()})}, orderedjson.Entry{Key: "serverInfo", Value: serverObject(orderedjson.Entry{Key: "name", Value: "otto"}, orderedjson.Entry{Key: "version", Value: c.version})}))
	case "notifications/initialized", "initialized":
		return nil
	case "ping":
		return serverRPCOK(id, orderedjson.New())
	case "tools/list":
		return serverRPCOK(id, c.toolsList(ctx))
	case "tools/call":
		params := serverValue(message, "params")
		args, present := serverField(params, "arguments")
		if !present {
			args = orderedjson.New()
		}
		return serverRPCOK(id, c.toolsCall(ctx, serverString(params, "name"), args))
	default:
		return serverRPCError(id, -32601, "method not found: "+method)
	}
}
func serverInvokeTimeout(name string, args any) time.Duration {
	return outward.CallTimeout(strings.TrimPrefix(name, "otto."), args) + 15*time.Second
}
func (c *serverContext) enabledPath() string {
	path := "/mcp/otto-server/enabled"
	if c.profiles != nil {
		path += "?profiles=" + *c.profiles
	}
	return path
}
func (c *serverContext) request(ctx context.Context, path, method string, body any, budget time.Duration) (any, error) {
	ctx, cancel := context.WithTimeout(ctx, budget)
	defer cancel()
	var input io.Reader
	if method == http.MethodPost {
		raw, err := valuejson.Marshal(body)
		if err != nil {
			return nil, fmt.Errorf("request failed: %w", err)
		}
		input = bytes.NewReader(raw)
	}
	target, err := netguard.ParseURL(strings.TrimRight(c.base, "/") + "/api/v1" + path)
	if err != nil {
		return nil, fmt.Errorf("request failed: %w", err)
	}
	req, err := http.NewRequestWithContext(ctx, method, target.String(), input)
	if err != nil {
		return nil, fmt.Errorf("request failed: %w", err)
	}
	req.Header.Set("Authorization", "Bearer "+c.token)
	if method == http.MethodPost {
		req.Header.Set("Content-Type", "application/json")
	}
	response, err := c.http.Do(req)
	if err != nil {
		return nil, fmt.Errorf("request failed: %w", err)
	}
	defer response.Body.Close()
	raw, err := io.ReadAll(response.Body)
	if err != nil {
		return nil, fmt.Errorf("read body: %w", err)
	}
	text := rustutf8.Lossy(raw)
	if response.StatusCode < 200 || response.StatusCode >= 300 {
		chars := []rune(text)
		if len(chars) > 300 {
			chars = chars[:300]
		}
		reason := http.StatusText(response.StatusCode)
		if reason == "" {
			reason = "<unknown status code>"
		}
		return nil, fmt.Errorf("daemon returned %d %s: %s", response.StatusCode, reason, string(chars))
	}
	value, err := orderedjson.Decode([]byte(text))
	if err != nil {
		return nil, fmt.Errorf("parse json: %w", err)
	}
	return value, nil
}
func (c *serverContext) get(ctx context.Context, path string) (any, error) {
	return c.request(ctx, path, http.MethodGet, nil, serverGetTimeout)
}
func (c *serverContext) toolsList(ctx context.Context) any {
	result := serverObject(orderedjson.Entry{Key: "tools", Value: []any{}})
	// The light enabled endpoint is global. Use the authenticated outward
	// catalog so only this token's enabled and profile-visible names qualify.
	path := "/mcp/http"
	if c.profiles != nil {
		path += "?profile=" + *c.profiles
	}
	const id = "stdio-tools-list"
	request := serverObject(
		orderedjson.Entry{Key: "jsonrpc", Value: "2.0"},
		orderedjson.Entry{Key: "id", Value: id},
		orderedjson.Entry{Key: "method", Value: "tools/list"},
	)
	answer, err := c.request(ctx, path, http.MethodPost, request, serverGetTimeout)
	if err != nil || serverString(answer, "jsonrpc") != "2.0" || serverString(answer, "id") != id {
		return result
	}
	if _, failed := serverField(answer, "error"); failed {
		return result
	}
	rows, ok := serverValue(serverValue(answer, "result"), "tools").([]any)
	if !ok {
		return result
	}
	visible := make(map[string]bool, len(rows))
	for _, row := range rows {
		name := serverString(row, "name")
		if name == "" {
			return result
		}
		visible[name] = true
	}
	// The external helper advertises its own built-in descriptors in source
	// order. The host list supplies visibility, not new or provider schemas.
	tools := make([]any, 0, len(visible))
	for _, spec := range outward.ToolSpecs() {
		name, _ := spec["name"].(string)
		if visible[name] {
			tools = append(tools, serverObject(orderedjson.Entry{Key: "name", Value: spec["name"]}, orderedjson.Entry{Key: "description", Value: spec["description"]}, orderedjson.Entry{Key: "inputSchema", Value: spec["inputSchema"]}))
		}
	}
	result.Set("tools", tools)
	return result
}
func (c *serverContext) toolsCall(ctx context.Context, name string, args any) any {
	request := serverObject(orderedjson.Entry{Key: "tool", Value: name}, orderedjson.Entry{Key: "arguments", Value: args})
	if c.profiles != nil {
		answer, err := c.get(ctx, c.enabledPath())
		if err != nil {
			return serverToolResult(serverObject(orderedjson.Entry{Key: "error", Value: "cannot verify MCP profile restriction: " + err.Error()}), true)
		}
		filter := c.filterIn(answer)
		if filter == nil {
			return serverToolResult(serverObject(orderedjson.Entry{Key: "error", Value: "daemon did not resolve the configured MCP profile"}), true)
		}
		if !filter.Allows(name) {
			return serverToolResult(serverObject(orderedjson.Entry{Key: "error", Value: filter.Denial(name)}), true)
		}
		request.Set("profile", *c.profiles)
	}
	value, err := c.request(ctx, "/mcp/otto-tools/invoke", http.MethodPost, request, serverInvokeTimeout(name, args))
	if err != nil {
		return serverToolResult(serverObject(orderedjson.Entry{Key: "error", Value: err.Error()}), true)
	}
	decision := serverString(value, "decision")
	explicit, _ := serverValue(value, "is_error").(bool)
	return serverToolResult(value, decision == "denied" || decision == "error" || explicit)
}

var profileDefinitionSchema = serdejson.Schema{Name: "ProfileDef", Fields: []serdejson.Field{
	{Name: "id", Kind: serdejson.String, Required: true}, {Name: "name", Kind: serdejson.String, Required: true},
	{Name: "all_tools", Kind: serdejson.Bool, Default: true}, {Name: "groups", Kind: serdejson.Array, Default: true, Element: &serdejson.Field{Kind: serdejson.String}},
	{Name: "include_tools", Kind: serdejson.Array, Default: true, Element: &serdejson.Field{Kind: serdejson.String}}, {Name: "exclude_tools", Kind: serdejson.Array, Default: true, Element: &serdejson.Field{Kind: serdejson.String}},
}}
var serverFilterSchema = serdejson.Schema{Name: "ToolFilter", Fields: []serdejson.Field{
	{Name: "ids", Kind: serdejson.Array, Required: true, Element: &serdejson.Field{Kind: serdejson.String}}, {Name: "label", Kind: serdejson.String, Required: true},
	{Name: "profiles", Kind: serdejson.Array, Required: true, Element: &serdejson.Field{Kind: serdejson.Struct, Schema: &profileDefinitionSchema}},
}}

func (c *serverContext) filterIn(answer any) *profiles.Filter {
	if c.profiles == nil {
		return nil
	}
	value, present := serverField(answer, "profile")
	if !present {
		return nil
	}
	raw, err := valuejson.Marshal(value)
	if err != nil {
		return nil
	}
	fields, parseErr := serdejson.Parse(raw, serverFilterSchema)
	if parseErr != nil {
		return nil
	}
	var result profiles.Filter
	if json.Unmarshal(fields["ids"], &result.IDs) != nil || json.Unmarshal(fields["label"], &result.Label) != nil {
		return nil
	}
	var definitions []json.RawMessage
	if json.Unmarshal(fields["profiles"], &definitions) != nil {
		return nil
	}
	result.Profiles = []profiles.Definition{}
	for _, raw := range definitions {
		fields, err := serdejson.Parse(raw, profileDefinitionSchema)
		if err != nil {
			return nil
		}
		var d profiles.Definition
		if json.Unmarshal(fields["id"], &d.ID) != nil || json.Unmarshal(fields["name"], &d.Name) != nil {
			return nil
		}
		for key, target := range map[string]any{"all_tools": &d.AllTools, "groups": &d.Groups, "include_tools": &d.IncludeTools, "exclude_tools": &d.ExcludeTools} {
			if raw, ok := fields[key]; ok {
				if json.Unmarshal(raw, target) != nil {
					return nil
				}
			}
		}
		result.Profiles = append(result.Profiles, d)
	}
	return &result
}
