package brokers

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"sort"
	"strings"
	"sync"
	"time"

	"otto/internal/core"
	"otto/internal/netguard"
	"otto/internal/orderedjson"
	"otto/internal/serdejson"
)

type RegistryOptions struct{ Lifecycle context.Context }
type registryAuth struct {
	username string
	password *string
}
type registryFailure struct {
	until   time.Time
	message string
}
type registrySubjects struct {
	at     time.Time
	values []SchemaSubject
}

// SchemaRegistry owns one profile generation's HTTP client and source caches.
// Successful schema documents/parsed schemas are append-only; failures expire.
type SchemaRegistry struct {
	base       string
	client     *http.Client
	auth       *registryAuth
	viaTunnel  bool
	ctx        context.Context
	cancel     context.CancelFunc
	mu         sync.Mutex
	closed     bool
	done       chan struct{}
	operations sync.WaitGroup
	cache      map[int32]string
	parsed     map[int32]*ParsedAvroSchema
	negative   map[int32]registryFailure
	subjects   *registrySubjects
}

func newSchemaRegistry(base string, client *http.Client, viaTunnel bool, auth *registryAuth) *SchemaRegistry {
	ctx, cancel := context.WithCancel(context.Background())
	return &SchemaRegistry{base: strings.TrimRight(base, "/"), client: client, viaTunnel: viaTunnel, auth: auth, ctx: ctx, cancel: cancel,
		done: make(chan struct{}), cache: make(map[int32]string), parsed: make(map[int32]*ParsedAvroSchema), negative: make(map[int32]registryFailure)}
}

func NewSchemaRegistry(base string, username, password *string, skipTLSVerify bool, socksProxy *string, options RegistryOptions) (*SchemaRegistry, error) {
	viaTunnel := socksProxy != nil
	if username != nil && !viaTunnel {
		if err := netguard.RequireTLSOrLoopback(base); err != nil {
			return nil, core.Error{Kind: core.Invalid, Detail: "schema registry url: " + err.Error()}
		}
	}
	client, err := newBrokerHTTPClient(skipTLSVerify, socksProxy, 10*time.Second, "schema registry")
	if err != nil {
		return nil, err
	}
	var auth *registryAuth
	if username != nil {
		auth = &registryAuth{username: *username}
		if password != nil {
			value := *password
			auth.password = &value
		}
	}
	registry := newSchemaRegistry(base, client, viaTunnel, auth)
	if options.Lifecycle != nil {
		registry.cancel()
		registry.ctx, registry.cancel = context.WithCancel(options.Lifecycle)
	}
	return registry, nil
}

func (r *SchemaRegistry) operation(parent context.Context) (context.Context, func(), error) {
	r.mu.Lock()
	if r.closed {
		r.mu.Unlock()
		return nil, nil, net.ErrClosed
	}
	r.operations.Add(1)
	r.mu.Unlock()
	ctx, cancel := context.WithCancel(parent)
	stop := context.AfterFunc(r.ctx, cancel)
	return ctx, func() { stop(); cancel(); r.operations.Done() }, nil
}
func (r *SchemaRegistry) Close() {
	r.mu.Lock()
	if r.closed {
		r.mu.Unlock()
		<-r.done
		return
	}
	r.closed = true
	r.cancel()
	r.mu.Unlock()
	r.operations.Wait()
	r.client.CloseIdleConnections()
	close(r.done)
}
func (r *SchemaRegistry) negativeHit(id int32) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if failure, ok := r.negative[id]; ok {
		if time.Now().Before(failure.until) {
			return core.Error{Kind: core.Upstream, Detail: failure.message}
		}
		delete(r.negative, id)
	}
	return nil
}
func (r *SchemaRegistry) rememberFailure(id int32, ttl time.Duration, err error) {
	message := err.Error()
	var problem core.Error
	if errors.As(err, &problem) && problem.Kind == core.Upstream {
		message = problem.Detail
	}
	now := time.Now()
	r.mu.Lock()
	defer r.mu.Unlock()
	for key, failure := range r.negative {
		if !failure.until.After(now) {
			delete(r.negative, key)
		}
	}
	if _, exists := r.negative[id]; !exists && len(r.negative) >= 512 {
		var oldest int32
		var until time.Time
		for key, failure := range r.negative {
			if until.IsZero() || failure.until.Before(until) {
				oldest = key
				until = failure.until
			}
		}
		delete(r.negative, oldest)
	}
	r.negative[id] = registryFailure{until: now.Add(ttl), message: message}
}
func registrySourceHTTPError(kind, target string) error {
	return brokerSourceHTTPError("schema registry", kind, target)
}
func registryResponseURL(response *http.Response) string {
	if response.Request != nil && response.Request.URL != nil {
		return response.Request.URL.String()
	}
	return ""
}
func registryStatus(status int) string {
	text := fmt.Sprint(status)
	reason := http.StatusText(status)
	if reason == "" {
		reason = "<unknown status code>"
	}
	text += " " + reason
	return text
}
func (r *SchemaRegistry) guard(ctx context.Context, target string) error {
	if r.viaTunnel {
		return nil
	}
	if err := netguard.CheckURL(ctx, target); err != nil {
		return core.Error{Kind: core.Forbidden, Detail: "schema registry blocked: " + err.Error()}
	}
	return nil
}
func (r *SchemaRegistry) request(ctx context.Context, method, target string, body []byte) (*http.Response, error) {
	return brokerRequest(ctx, r.client, r.auth, method, target, body, "schema registry")
}
func registryRead(response *http.Response) ([]byte, error) {
	defer response.Body.Close()
	body, err := io.ReadAll(response.Body)
	if err != nil {
		return nil, registrySourceHTTPError("error decoding response body", registryResponseURL(response))
	}
	return body, nil
}
func registryFields(body []byte, schema serdejson.Schema, target string) (map[string]json.RawMessage, error) {
	fields, err := serdejson.Parse(body, schema)
	if err != nil {
		return nil, registrySourceHTTPError("error decoding response body", target)
	}
	return fields, nil
}

func (r *SchemaRegistry) SchemaByID(parent context.Context, id int32) (string, error) {
	ctx, done, err := r.operation(parent)
	if err != nil {
		return "", err
	}
	defer done()
	return r.schemaByID(ctx, id)
}
func (r *SchemaRegistry) schemaByID(ctx context.Context, id int32) (string, error) {
	r.mu.Lock()
	schema, ok := r.cache[id]
	r.mu.Unlock()
	if ok {
		return schema, nil
	}
	if err := r.negativeHit(id); err != nil {
		return "", err
	}
	target := fmt.Sprintf("%s/schemas/ids/%d", r.base, id)
	if err := r.guard(ctx, target); err != nil {
		return "", err
	}
	response, err := r.request(ctx, http.MethodGet, target, nil)
	if err != nil {
		if ctx.Err() != nil {
			return "", ctx.Err()
		}
		r.rememberFailure(id, 10*time.Second, err)
		return "", err
	}
	if response.StatusCode < 200 || response.StatusCode >= 300 {
		response.Body.Close()
		err := core.Error{Kind: core.Upstream, Detail: fmt.Sprintf("schema registry returned %s for id %d", registryStatus(response.StatusCode), id)}
		ttl := 10 * time.Second
		if response.StatusCode >= 400 && response.StatusCode < 500 {
			ttl = time.Minute
		}
		r.rememberFailure(id, ttl, err)
		return "", err
	}
	body, err := registryRead(response)
	if err == nil {
		var fields map[string]json.RawMessage
		fields, err = registryFields(body, serdejson.Schema{Name: "SchemaResp", Fields: []serdejson.Field{{Name: "schema", Kind: serdejson.String, Required: true}}}, registryResponseURL(response))
		if err == nil {
			json.Unmarshal(fields["schema"], &schema)
		}
	}
	if err != nil {
		if ctx.Err() != nil {
			return "", ctx.Err()
		}
		r.rememberFailure(id, 10*time.Second, err)
		return "", err
	}
	r.mu.Lock()
	r.cache[id] = schema
	r.mu.Unlock()
	return schema, nil
}
func (r *SchemaRegistry) ParsedSchemaByID(parent context.Context, id int32) (*ParsedAvroSchema, error) {
	ctx, done, err := r.operation(parent)
	if err != nil {
		return nil, err
	}
	defer done()
	return r.parsedSchemaByID(ctx, id)
}
func (r *SchemaRegistry) parsedSchemaByID(ctx context.Context, id int32) (*ParsedAvroSchema, error) {
	r.mu.Lock()
	schema, ok := r.parsed[id]
	r.mu.Unlock()
	if ok {
		return schema, nil
	}
	if err := r.negativeHit(id); err != nil {
		return nil, err
	}
	doc, err := r.schemaByID(ctx, id)
	if err != nil {
		return nil, err
	}
	schema, err = ParseAvroSchema(doc)
	if err != nil {
		err = core.Error{Kind: core.Upstream, Detail: fmt.Sprintf("schema %d is not valid Avro: %s", id, err)}
		r.rememberFailure(id, time.Minute, err)
		return nil, err
	}
	r.mu.Lock()
	r.parsed[id] = schema
	r.mu.Unlock()
	return schema, nil
}
func (r *SchemaRegistry) ParsedSchemasByIDs(parent context.Context, ids []int32) map[int32]*ParsedAvroSchema {
	out := make(map[int32]*ParsedAvroSchema)
	ctx, done, err := r.operation(parent)
	if err != nil {
		return out
	}
	defer done()
	var mu sync.Mutex
	registryParallel(ctx, len(ids), func(index int) {
		if schema, err := r.parsedSchemaByID(ctx, ids[index]); err == nil {
			mu.Lock()
			out[ids[index]] = schema
			mu.Unlock()
		}
	})
	return out
}

// A fixed worker set bounds both active HTTP requests and waiting goroutines;
// duplicates remain source-visible inputs rather than an invented dedup pass.
func registryParallel(ctx context.Context, count int, fn func(int)) {
	var wg sync.WaitGroup
	var mu sync.Mutex
	next := 0
	for i := 0; i < min(count, 8); i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for {
				mu.Lock()
				if next >= count || ctx.Err() != nil {
					mu.Unlock()
					return
				}
				index := next
				next++
				mu.Unlock()
				fn(index)
			}
		}()
	}
	wg.Wait()
}

var registryVersionSchema = serdejson.Schema{Name: "Resp", Fields: []serdejson.Field{
	{Name: "subject", Kind: serdejson.String, Required: true},
	{Name: "version", Kind: serdejson.Int32, Required: true},
	{Name: "id", Kind: serdejson.Int32, Required: true},
	{Name: "schema", Kind: serdejson.String, Required: true},
	{Name: "schemaType", Kind: serdejson.String, Nullable: true},
}}

func registryVersion(body []byte, name, target string) (SchemaVersionDetail, error) {
	schema := registryVersionSchema
	schema.Name = name
	fields, err := registryFields(body, schema, target)
	if err != nil {
		return SchemaVersionDetail{}, err
	}
	value := SchemaVersionDetail{SchemaType: "AVRO"}
	json.Unmarshal(fields["subject"], &value.Subject)
	json.Unmarshal(fields["version"], &value.Version)
	json.Unmarshal(fields["id"], &value.ID)
	json.Unmarshal(fields["schema"], &value.Schema)
	if raw, ok := fields["schemaType"]; ok && string(raw) != "null" {
		json.Unmarshal(raw, &value.SchemaType)
	}
	return value, nil
}
func registryArray(body []byte, kind serdejson.Kind, out any, target string) error {
	if _, err := serdejson.ParseField(body, serdejson.Field{Kind: serdejson.Array, Element: &serdejson.Field{Kind: kind}}); err != nil {
		return registrySourceHTTPError("error decoding response body", target)
	}
	if err := json.Unmarshal(body, out); err != nil {
		return registrySourceHTTPError("error decoding response body", target)
	}
	return nil
}
func (r *SchemaRegistry) Subjects(parent context.Context) ([]SchemaSubject, error) {
	ctx, done, err := r.operation(parent)
	if err != nil {
		return nil, err
	}
	defer done()
	r.mu.Lock()
	if r.subjects != nil && time.Since(r.subjects.at) < time.Minute {
		out := append([]SchemaSubject{}, r.subjects.values...)
		r.mu.Unlock()
		return out, nil
	}
	r.mu.Unlock()
	target := r.base + "/subjects"
	if err = r.guard(ctx, target); err != nil {
		return nil, err
	}
	response, err := r.request(ctx, http.MethodGet, target, nil)
	if err != nil {
		return nil, err
	}
	if response.StatusCode < 200 || response.StatusCode >= 300 {
		response.Body.Close()
		return nil, core.Error{Kind: core.Upstream, Detail: "schema registry returned " + registryStatus(response.StatusCode)}
	}
	body, err := registryRead(response)
	if err != nil {
		return nil, err
	}
	var names []string
	if err = registryArray(body, serdejson.String, &names, registryResponseURL(response)); err != nil {
		return nil, err
	}
	out := make([]SchemaSubject, 0, len(names))
	var mu sync.Mutex
	registryParallel(ctx, len(names), func(index int) {
		// Source intentionally inserts the subject without URL encoding here.
		response, err := r.request(ctx, http.MethodGet, r.base+"/subjects/"+names[index]+"/versions/latest", nil)
		if err != nil {
			return
		}
		if response.StatusCode < 200 || response.StatusCode >= 300 {
			response.Body.Close()
			return
		}
		body, err := registryRead(response)
		if err != nil {
			return
		}
		version, err := registryVersion(body, "Version", registryResponseURL(response))
		if err != nil {
			return
		}
		mu.Lock()
		out = append(out, SchemaSubject{Subject: version.Subject, Version: version.Version, ID: version.ID, Schema: version.Schema, SchemaType: version.SchemaType})
		mu.Unlock()
	})
	if ctx.Err() != nil {
		return nil, ctx.Err()
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Subject < out[j].Subject })
	r.mu.Lock()
	r.subjects = &registrySubjects{at: time.Now(), values: append([]SchemaSubject{}, out...)}
	r.mu.Unlock()
	return out, nil
}
func (r *SchemaRegistry) SubjectVersions(parent context.Context, subject string) ([]SchemaVersion, error) {
	ctx, done, err := r.operation(parent)
	if err != nil {
		return nil, err
	}
	defer done()
	target := r.base + "/subjects/" + registryURLEncode(subject) + "/versions"
	if err = r.guard(ctx, target); err != nil {
		return nil, err
	}
	response, err := r.request(ctx, http.MethodGet, target, nil)
	if err != nil {
		return nil, err
	}
	if response.StatusCode < 200 || response.StatusCode >= 300 {
		response.Body.Close()
		return nil, core.Error{Kind: core.Upstream, Detail: fmt.Sprintf("schema registry returned %s listing versions for %s", registryStatus(response.StatusCode), subject)}
	}
	body, err := registryRead(response)
	if err != nil {
		return nil, err
	}
	var numbers []int32
	if err = registryArray(body, serdejson.Int32, &numbers, registryResponseURL(response)); err != nil {
		return nil, err
	}
	sort.Slice(numbers, func(i, j int) bool { return numbers[i] < numbers[j] })
	out := make([]SchemaVersion, 0, len(numbers))
	for _, number := range numbers {
		if len(out) == 0 || out[len(out)-1].Version != number {
			out = append(out, SchemaVersion{Version: number})
		}
	}
	return out, nil
}
func (r *SchemaRegistry) SubjectVersionDetail(parent context.Context, subject, version string) (SchemaVersionDetail, error) {
	ctx, done, err := r.operation(parent)
	if err != nil {
		return SchemaVersionDetail{}, err
	}
	defer done()
	target := r.base + "/subjects/" + registryURLEncode(subject) + "/versions/" + version
	if err = r.guard(ctx, target); err != nil {
		return SchemaVersionDetail{}, err
	}
	response, err := r.request(ctx, http.MethodGet, target, nil)
	if err != nil {
		return SchemaVersionDetail{}, err
	}
	if response.StatusCode < 200 || response.StatusCode >= 300 {
		response.Body.Close()
		return SchemaVersionDetail{}, core.Error{Kind: core.Upstream, Detail: fmt.Sprintf("schema registry returned %s for %s/versions/%s", registryStatus(response.StatusCode), subject, version)}
	}
	body, err := registryRead(response)
	if err != nil {
		return SchemaVersionDetail{}, err
	}
	return registryVersion(body, "Resp", registryResponseURL(response))
}
func (r *SchemaRegistry) CheckCompatibility(parent context.Context, subject string, req CompatCheckReq) (CompatCheckResp, error) {
	ctx, done, err := r.operation(parent)
	if err != nil {
		return CompatCheckResp{}, err
	}
	defer done()
	target := r.base + "/compatibility/subjects/" + registryURLEncode(subject) + "/versions/latest"
	if err = r.guard(ctx, target); err != nil {
		return CompatCheckResp{}, err
	}
	value := orderedjson.New()
	value.Set("schema", req.Schema)
	if req.SchemaType != nil {
		value.Set("schemaType", *req.SchemaType)
	}
	body, err := orderedjson.Marshal(value)
	if err != nil {
		return CompatCheckResp{}, err
	}
	response, err := r.request(ctx, http.MethodPost, target, body)
	if err != nil {
		return CompatCheckResp{}, err
	}
	if response.StatusCode < 200 || response.StatusCode >= 300 {
		response.Body.Close()
		return CompatCheckResp{}, core.Error{Kind: core.Upstream, Detail: "schema registry compatibility check returned " + registryStatus(response.StatusCode)}
	}
	body, err = registryRead(response)
	if err != nil {
		return CompatCheckResp{}, err
	}
	fields, err := registryFields(body, serdejson.Schema{Name: "CompatResp", Fields: []serdejson.Field{
		{Name: "is_compatible", Kind: serdejson.Bool, Required: true},
		{Name: "messages", Kind: serdejson.Array, Default: true, Element: &serdejson.Field{Kind: serdejson.String}},
	}}, registryResponseURL(response))
	if err != nil {
		return CompatCheckResp{}, err
	}
	out := CompatCheckResp{Messages: []string{}}
	json.Unmarshal(fields["is_compatible"], &out.Compatible)
	if raw, ok := fields["messages"]; ok {
		json.Unmarshal(raw, &out.Messages)
	}
	return out, nil
}
func registryURLEncode(value string) string {
	// PathEscape leaves ':'/'@'/'+', unlike the source's RFC3986 unreserved set.
	const digits = "0123456789ABCDEF"
	var out strings.Builder
	for _, b := range []byte(value) {
		if b >= 'A' && b <= 'Z' || b >= 'a' && b <= 'z' || b >= '0' && b <= '9' || strings.ContainsRune("-_.~", rune(b)) {
			out.WriteByte(b)
		} else {
			out.WriteByte('%')
			out.WriteByte(digits[b>>4])
			out.WriteByte(digits[b&15])
		}
	}
	return out.String()
}
