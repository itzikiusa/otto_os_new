package aws

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"otto/internal/chronotime"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"otto/internal/auth"
	"otto/internal/awsenv"
	"otto/internal/core"
	"otto/internal/events"
	"otto/internal/identity"
	"otto/internal/pty"
	"otto/internal/secrets"
	"otto/internal/serdejson"
	"otto/internal/sessionmodel"
	"otto/internal/state"
)

// CommandSpawner must use the connection-session path, preserving the spec's
// ordered env overrides. Agent sessions apply a different trust/sandbox flow.
type CommandSpawner func(context.Context, string, string, string, pty.CommandSpec, string, json.RawMessage) (sessionmodel.Session, error)
type Options struct {
	Lifecycle    context.Context
	Home         string
	Store        *state.Store
	Secrets      secrets.SecretStore
	Events       *events.Bus
	DataDir      string
	Binary       func() (string, error)
	Runner       *Runner
	SpawnCommand CommandSpawner
	Credentials  *CredentialCache
	Native       *NativeClient
}
type assumed struct {
	expires *chronotime.Time
	creds   StaticCreds
	fetched time.Time
}
type credentialFlight struct {
	gate  chan struct{}
	users int
}
type Service struct {
	lifecycle        context.Context
	stop             context.CancelFunc
	closeOnce        sync.Once
	closed           bool
	background       sync.WaitGroup
	athenaWorkgroups map[athenaWorkgroupCacheKey]athenaWorkgroupCacheEntry
	metricCache      map[string]metricEntry
	home             string
	downloads        map[string]*downloadEntry
	cleanupLive      atomic.Int64
	regions          *RegionCache
	native           *NativeClient
	Repo             *AccountRepo
	store            *state.Store
	secrets          secrets.SecretStore
	events           *events.Bus
	dataDir          string
	binary           func() (string, error)
	runner           *Runner
	spawn            CommandSpawner
	credentials      *CredentialCache
	mu               sync.Mutex
	assumed          map[string]assumed
	flights          map[string]*credentialFlight
	touched          map[string]time.Time
}

func NewService(o Options) (*Service, error) {
	if o.Store == nil || o.Secrets == nil || o.Events == nil || o.DataDir == "" || o.Binary == nil || o.SpawnCommand == nil {
		return nil, core.Error{Kind: core.Internal, Detail: "AWS service requires state, secrets, events, data directory, binary resolver and command spawner"}
	}
	if o.Runner == nil {
		o.Runner = defaultRunner
	}
	if o.Credentials == nil {
		o.Credentials = defaultCredentials
	}
	if o.Native == nil {
		o.Native = NewNativeClient(NativeOptions{})
	}
	if o.Home == "" {
		o.Home, _ = os.UserHomeDir()
	}
	if o.Lifecycle == nil {
		o.Lifecycle = context.Background()
	}
	lifecycle, stop := context.WithCancel(o.Lifecycle)
	svc := &Service{lifecycle: lifecycle, stop: stop, metricCache: map[string]metricEntry{}, home: o.Home, downloads: map[string]*downloadEntry{}, regions: NewRegionCache(), native: o.Native, Repo: NewAccountRepo(o.Store), store: o.Store, secrets: o.Secrets, events: o.Events, dataDir: o.DataDir, binary: o.Binary, runner: o.Runner, spawn: o.SpawnCommand, credentials: o.Credentials, assumed: map[string]assumed{}, flights: map[string]*credentialFlight{}, touched: map[string]time.Time{}}
	go func() { <-lifecycle.Done(); svc.Close() }()
	return svc, nil
}
func (s *Service) List(ctx context.Context) ([]Account, error) {
	rows, e := s.Repo.List(ctx)
	if e != nil {
		return nil, e
	}
	out := make([]Account, 0, len(rows))
	for _, r := range rows {
		out = append(out, AccountFromRow(r))
	}
	return out, nil
}
func (s *Service) Get(ctx context.Context, id string) (Account, error) {
	r, e := s.Repo.Get(ctx, id)
	if e != nil {
		return Account{}, e
	}
	return AccountFromRow(r), nil
}
func invalid(m string) error { return core.Error{Kind: core.Invalid, Detail: m} }
func internal(e error) error { return core.Error{Kind: core.Internal, Detail: e.Error()} }
func trimmed(v *string) *string {
	if v == nil {
		return nil
	}
	x := strings.TrimSpace(*v)
	if x == "" {
		return nil
	}
	return &x
}
func (s *Service) emit(id string, deleted bool) {
	s.regions.Invalidate(id)
	_, _ = s.events.Publish(&events.AwsAccountUpdated{AccountID: id, Deleted: deleted})
}
func (s *Service) evict(id string) {
	s.credentials.Evict(id)
	s.mu.Lock()
	delete(s.assumed, id)
	s.mu.Unlock()
}

type keySecret struct {
	SecretAccessKey string  `json:"secret_access_key"`
	SessionToken    *string `json:"session_token,omitempty"`
}

func (k *keySecret) UnmarshalJSON(raw []byte) error {
	fields, e := serdejson.Parse(raw, serdejson.Schema{Name: "KeySecret", Fields: []serdejson.Field{
		{Name: "secret_access_key", Kind: serdejson.String, Required: true},
		{Name: "session_token", Kind: serdejson.String, Nullable: true, Default: true},
	}})
	if e != nil {
		return e
	}
	var value keySecret
	if e := json.Unmarshal(fields["secret_access_key"], &value.SecretAccessKey); e != nil {
		return e
	}
	if token, ok := fields["session_token"]; ok {
		if e := json.Unmarshal(token, &value.SessionToken); e != nil {
			return e
		}
	}
	*k = value
	return nil
}
func (s *Service) Create(ctx context.Context, creator string, req UpsertAccountRequest) (Account, error) {
	user, e := identity.New(s.store).Get(ctx, creator)
	if e != nil {
		return Account{}, e
	}
	if e = RequireSetupAuthority(ctx, user); e != nil {
		return Account{}, e
	}
	name := trimmed(req.Name)
	if name == nil {
		return Account{}, invalid("name is required")
	}
	if req.AuthMode == nil {
		return Account{}, invalid("auth_mode is required ('profile' | 'access_keys')")
	}
	region := "us-east-1"
	if v := trimmed(req.Region); v != nil {
		region = *v
	}
	params := map[string]any{}
	var profile *string
	var secret *keySecret
	switch *req.AuthMode {
	case Profile:
		profile = trimmed(req.Profile)
		if profile == nil {
			return Account{}, invalid("profile mode needs 'profile'")
		}
	case AccessKeys:
		ak := trimmed(req.AccessKeyID)
		if ak == nil {
			return Account{}, invalid("access_keys mode needs 'access_key_id'")
		}
		sk := trimmed(req.SecretAccessKey)
		if sk == nil {
			return Account{}, invalid("access_keys mode needs 'secret_access_key'")
		}
		params["access_key_id"] = *ak
		secret = &keySecret{*sk, trimmed(req.SessionToken)}
	default:
		return Account{}, invalid("invalid auth_mode")
	}
	for _, f := range []struct {
		k string
		v *string
	}{{"role_arn", req.RoleARN}, {"color", req.Color}} {
		if v := trimmed(f.v); v != nil {
			params[f.k] = *v
		}
	}
	if v := trimmed(req.EndpointURL); v != nil {
		u, e := ValidateEndpointURL(*v)
		if e != nil {
			return Account{}, e
		}
		params["endpoint_url"] = u
	}
	b, _ := json.Marshal(params)
	environment := Environment("")
	if req.Environment != nil {
		environment = *req.Environment
	}
	row, e := s.Repo.Create(ctx, NewAccount{Name: *name, AuthMode: string(*req.AuthMode), Profile: profile, Region: region, Params: b, Environment: environment, CreatedBy: &creator})
	if e != nil {
		return Account{}, e
	}
	user, e = identity.New(s.store).Get(ctx, creator)
	if e != nil {
		return Account{}, e
	}
	if e = InitializeAccess(ctx, s.store, user, row.ID); e != nil {
		return Account{}, e
	}
	if secret != nil {
		ref := "aws-" + row.ID
		raw, _ := json.Marshal(secret)
		if e = s.secrets.Put(ref, string(raw)); e != nil {
			return Account{}, internal(e)
		}
		row, e = s.Repo.Update(ctx, row.ID, AccountPatch{SecretRef: NullableString{true, &ref}})
		if e != nil {
			return Account{}, e
		}
	}
	_, _ = s.probeIdentity(ctx, row)
	s.emit(row.ID, false)
	return s.Get(ctx, row.ID)
}
func (s *Service) Delete(ctx context.Context, id string) error {
	row, e := s.Repo.Get(ctx, id)
	if e != nil {
		return e
	}
	if row.SecretRef != nil {
		_ = s.secrets.Delete(*row.SecretRef)
	}
	s.evict(id)
	if e = s.Repo.Delete(ctx, id); e != nil {
		return e
	}
	s.emit(id, true)
	return nil
}
func paramsOf(a AccountRow) map[string]any {
	v, e := ParseStdout(string(a.Params))
	if e != nil {
		return map[string]any{}
	}
	m, ok := v.(map[string]any)
	if !ok {
		return map[string]any{}
	}
	return m
}
func ResolveRegion(a AccountRow, override *string) (string, error) {
	if v := trimmed(override); v != nil {
		if len(*v) > 32 {
			return "", invalid(fmt.Sprintf("invalid region '%s'", *v))
		}
		for _, c := range *v {
			if !(c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || c == '-') {
				return "", invalid(fmt.Sprintf("invalid region '%s'", *v))
			}
		}
		return *v, nil
	}
	return a.Region, nil
}
func endpointOf(a AccountRow) *string {
	v, _ := text(paramsOf(a), "endpoint_url")
	if v == "" {
		return nil
	}
	return &v
}
func (s *Service) staticCreds(a AccountRow) (*StaticCreds, error) {
	ak, ok := text(paramsOf(a), "access_key_id")
	if !ok {
		return nil, invalid("account has no access_key_id")
	}
	if a.SecretRef == nil {
		return nil, invalid("account has no stored secret")
	}
	raw, ok, e := s.secrets.Get(*a.SecretRef)
	if e != nil {
		return nil, internal(e)
	}
	if !ok {
		return nil, invalid("login required: the stored secret key is missing from the Keychain — re-enter the access keys")
	}
	var k keySecret
	if e = json.Unmarshal([]byte(raw), &k); e != nil {
		return nil, internal(e)
	}
	return &StaticCreds{AccessKeyID: ak, SecretAccessKey: k.SecretAccessKey, SessionToken: k.SessionToken}, nil
}

// A reference-counted per-account lock is removed only after all waiters release.
func (s *Service) flight(ctx context.Context, key string) (func(), error) {
	s.mu.Lock()
	f := s.flights[key]
	if f == nil {
		f = &credentialFlight{gate: make(chan struct{}, 1)}
		s.flights[key] = f
	}
	f.users++
	s.mu.Unlock()
	drop := func() {
		s.mu.Lock()
		f.users--
		if f.users == 0 {
			delete(s.flights, key)
		}
		s.mu.Unlock()
	}
	select {
	case f.gate <- struct{}{}:
		return func() { <-f.gate; drop() }, nil
	case <-ctx.Done():
		drop()
		return nil, ctx.Err()
	}
}
func (s *Service) exported(ctx context.Context, a AccountRow, profile string, env [][2]string) (*StaticCreds, error) {
	if c := s.credentials.Get(a.ID, profile); c != nil {
		return c, nil
	}
	if s.credentials.RecentlyFailed(a.ID) {
		return nil, nil
	}
	unlock, e := s.flight(ctx, "export:"+a.ID)
	if e != nil {
		return nil, e
	}
	defer unlock()
	if c := s.credentials.Get(a.ID, profile); c != nil {
		return c, nil
	}
	if s.credentials.RecentlyFailed(a.ID) {
		return nil, nil
	}
	bin, e := s.binary()
	if e != nil {
		return nil, e
	}
	out, e := s.runner.RunRaw(ctx, bin, []string{"configure", "export-credentials", "--profile", profile, "--format", "process"}, env, ProbeTimeout, nil)
	if e != nil {
		if strings.Contains(e.Error(), "not installed") {
			return nil, e
		}
		s.credentials.MarkFailed(a.ID)
		return nil, nil
	}
	if !out.OK() {
		if ClassifyStderr(out.Stderr) == LoginRequired {
			s.credentials.Evict(a.ID)
			return nil, invalid(fmt.Sprintf("login required: the sign-in for AWS profile '%s' has expired — press Sign in (runs `aws sso login --profile %s`) and retry", profile, profile))
		}
		s.credentials.MarkFailed(a.ID)
		return nil, nil
	}
	v, e := ParseStdout(out.Stdout)
	if e == nil {
		if c, exp := ParseExported(v); c != nil {
			s.credentials.Put(a.ID, profile, *c, exp)
			return c, nil
		}
	}
	s.credentials.MarkFailed(a.ID)
	return nil, nil
}
func (s *Service) assumedGet(id string) *StaticCreds {
	s.mu.Lock()
	defer s.mu.Unlock()
	c, ok := s.assumed[id]
	if !ok || time.Since(c.fetched) >= 55*time.Minute {
		return nil
	}
	v := cloneCreds(c.creds)
	return &v
}
func (s *Service) EnvFor(ctx context.Context, a AccountRow, override *string) ([][2]string, error) {
	region, e := ResolveRegion(a, override)
	if e != nil {
		return nil, e
	}
	auth := awsenv.Auth{Mode: awsenv.Profile, Profile: a.Profile}
	if a.AuthMode == string(AccessKeys) {
		c, e := s.staticCreds(a)
		if e != nil {
			return nil, e
		}
		auth = awsenv.Auth{Mode: awsenv.AccessKeys, Credentials: c}
	}
	base := awsenv.Build(auth, region, endpointOf(a))
	if auth.Mode == awsenv.Profile && a.Profile != nil {
		c, e := s.exported(ctx, a, *a.Profile, base)
		if e != nil {
			return nil, e
		}
		if c != nil {
			base = append(base, [2]string{"AWS_ACCESS_KEY_ID", c.AccessKeyID}, [2]string{"AWS_SECRET_ACCESS_KEY", c.SecretAccessKey})
			if c.SessionToken != nil {
				base = append(base, [2]string{"AWS_SESSION_TOKEN", *c.SessionToken})
			}
		}
	}
	role, _ := text(paramsOf(a), "role_arn")
	if role == "" {
		return base, nil
	}
	c := s.assumedGet(a.ID)
	if c == nil {
		unlock, e := s.flight(ctx, "assume:"+a.ID)
		if e != nil {
			return nil, e
		}
		defer unlock()
		c = s.assumedGet(a.ID)
		if c == nil {
			bin, e := s.binary()
			if e != nil {
				return nil, e
			}
			id := a.ID
			if len(id) > 24 {
				id = id[:24]
			}
			v, e := s.runner.RunJSON(ctx, bin, []string{"sts", "assume-role", "--role-arn", role, "--role-session-name", "otto-" + id, "--output", "json"}, base, DefaultTimeout)
			if e != nil {
				return nil, e
			}
			c = ParseAssumed(v)
			if c == nil {
				return nil, core.Error{Kind: core.Upstream, Detail: "sts assume-role returned no Credentials"}
			}
			s.mu.Lock()
			var expiry *chronotime.Time
			if raw := stringPtr(mapField(v, "Credentials"), "Expiration"); raw != nil {
				if parsed, e := chronotime.ParseRFC3339(*raw); e == nil {
					expiry = &parsed
				}
			}
			s.assumed[a.ID] = assumed{creds: cloneCreds(*c), fetched: time.Now(), expires: expiry}
			s.mu.Unlock()
		}
	}
	return awsenv.Build(awsenv.Auth{Mode: awsenv.AccessKeys, Credentials: c}, region, endpointOf(a)), nil
}
func (s *Service) RunWith(ctx context.Context, a AccountRow, region *string, args []string, timeout time.Duration, stdin []byte) (CLIOutput, error) {
	bin, e := s.binary()
	if e != nil {
		return CLIOutput{}, e
	}
	env, e := s.EnvFor(ctx, a, region)
	if e != nil {
		return CLIOutput{}, e
	}
	out, e := s.runner.Run(ctx, bin, WithJSONOutput(args), env, timeout, stdin)
	if e == nil {
		s.touch(ctx, a.ID)
	}
	return out, e
}
func (s *Service) Run(ctx context.Context, a AccountRow, region *string, args []string) (CLIOutput, error) {
	return s.RunWith(ctx, a, region, args, DefaultTimeout, nil)
}
func (s *Service) RunJSON(ctx context.Context, a AccountRow, region *string, args []string) (any, error) {
	o, e := s.Run(ctx, a, region, args)
	if e != nil {
		return nil, e
	}
	return ParseStdout(o.Stdout)
}
func (s *Service) probeIdentity(ctx context.Context, a AccountRow) (*Identity, error) {
	v, e := s.RunJSON(ctx, a, nil, []string{"sts", "get-caller-identity"})
	if e != nil {
		return nil, e
	}
	i := ParseIdentity(v)
	if i == nil {
		return nil, core.Error{Kind: core.Upstream, Detail: "sts get-caller-identity returned no Account/Arn"}
	}
	b, _ := json.Marshal(i)
	if e = s.Repo.SetIdentity(ctx, a.ID, b); e != nil {
		return nil, e
	}
	return i, nil
}
func (s *Service) Login(ctx context.Context, id, workspace, userID string) (sessionmodel.Session, error) {
	user, e := identity.New(s.store).Get(ctx, userID)
	if e != nil {
		return sessionmodel.Session{}, e
	}
	if e = CheckAccount(ctx, s.store, user, id, "configure", nil); e != nil {
		return sessionmodel.Session{}, e
	}
	a, e := s.Repo.Get(ctx, id)
	if e != nil {
		return sessionmodel.Session{}, e
	}
	if a.AuthMode != string(Profile) {
		return sessionmodel.Session{}, invalid("login is only for profile accounts — access-keys accounts have nothing to sign in to; re-enter the keys instead")
	}
	if a.Profile == nil {
		return sessionmodel.Session{}, invalid("account has no profile")
	}
	bin, e := s.binary()
	if e != nil {
		return sessionmodel.Session{}, e
	}
	s.credentials.Evict(a.ID)
	env := awsenv.Build(awsenv.Auth{Mode: awsenv.Profile, Profile: a.Profile}, a.Region, endpointOf(a))
	meta, _ := json.Marshal(map[string]any{"aws": map[string]any{"account_id": id, "profile": *a.Profile}})
	return s.spawn(ctx, workspace, userID, "aws", pty.CommandSpec{Program: bin, Args: []string{"sso", "login", "--profile", *a.Profile}, Env: env}, "aws sso login · "+a.Name, meta)
}

func (s *Service) Update(ctx context.Context, id string, user identity.User, req UpsertAccountRequest) (Account, error) {
	if e := CheckAccount(ctx, s.store, user, id, "configure", nil); e != nil {
		return Account{}, e
	}
	cur, e := s.Repo.Get(ctx, id)
	if e != nil {
		return Account{}, e
	}
	params := paramsOf(cur)
	editParam := func(key string, v *string) {
		if v == nil {
			return
		}
		if x := trimmed(v); x != nil {
			params[key] = *x
		} else {
			delete(params, key)
		}
	}
	if !auth.RootAuthority(ctx, user) {
		current := AccountFromRow(cur)
		changed := func(value, existing *string) bool {
			if value == nil {
				return false
			}
			old := ""
			if existing != nil {
				old = *existing
			}
			return strings.TrimSpace(*value) != old
		}
		if req.AuthMode != nil && *req.AuthMode != current.AuthMode || changed(req.Profile, current.Profile) || changed(req.AccessKeyID, current.AccessKeyID) || changed(req.RoleARN, current.RoleARN) || changed(req.EndpointURL, current.EndpointURL) || changed(req.Region, &current.Region) || req.Environment != nil && *req.Environment != current.Environment || trimmed(req.SecretAccessKey) != nil || req.SessionToken != nil {
			return Account{}, core.Error{Kind: core.Forbidden, Detail: "only root can change AWS identity or execution configuration"}
		}
		editParam("color", req.Color)
		b, _ := json.Marshal(params)
		if _, e = s.Repo.Update(ctx, id, AccountPatch{Name: trimmed(req.Name), Params: (*json.RawMessage)(&b)}); e != nil {
			return Account{}, e
		}
		s.emit(id, false)
		return s.Get(ctx, id)
	}
	mode := AccountFromRow(cur).AuthMode
	if req.AuthMode != nil {
		mode = *req.AuthMode
	}
	patch := AccountPatch{Name: trimmed(req.Name), Region: trimmed(req.Region), Environment: req.Environment}
	if req.AuthMode != nil {
		v := string(mode)
		patch.AuthMode = &v
	}
	editParam("color", req.Color)
	if req.RoleARN != nil {
		editParam("role_arn", req.RoleARN)
		s.evict(id)
	}
	if req.EndpointURL != nil {
		if v := trimmed(req.EndpointURL); v != nil {
			u, e := ValidateEndpointURL(*v)
			if e != nil {
				return Account{}, e
			}
			params["endpoint_url"] = u
		} else {
			delete(params, "endpoint_url")
		}
		s.evict(id)
	}
	switch mode {
	case Profile:
		p := trimmed(req.Profile)
		if p == nil {
			p = cur.Profile
		}
		if p == nil {
			return Account{}, invalid("profile mode needs 'profile'")
		}
		patch.Profile = NullableString{true, p}
		if req.AuthMode != nil && cur.AuthMode != string(Profile) {
			if cur.SecretRef != nil {
				_ = s.secrets.Delete(*cur.SecretRef)
			}
			patch.SecretRef = NullableString{Set: true}
			delete(params, "access_key_id")
		}
	case AccessKeys:
		if v := trimmed(req.AccessKeyID); v != nil {
			params["access_key_id"] = *v
		}
		if _, ok := params["access_key_id"]; !ok {
			return Account{}, invalid("access_keys mode needs 'access_key_id'")
		}
		ref := "aws-" + id
		if cur.SecretRef != nil {
			ref = *cur.SecretRef
		}
		raw, ok, e := s.secrets.Get(ref)
		if e != nil {
			return Account{}, internal(e)
		}
		var existing *keySecret
		if ok {
			var k keySecret
			if json.Unmarshal([]byte(raw), &k) == nil {
				existing = &k
			}
		}
		sk := trimmed(req.SecretAccessKey)
		if sk == nil && existing == nil {
			return Account{}, invalid("access_keys mode needs 'secret_access_key'")
		}
		merged := keySecret{}
		if existing != nil {
			merged = *existing
		}
		if sk != nil {
			merged.SecretAccessKey = *sk
		}
		if req.SessionToken != nil {
			merged.SessionToken = trimmed(req.SessionToken)
		}
		b, _ := json.Marshal(merged)
		if e = s.secrets.Put(ref, string(b)); e != nil {
			return Account{}, internal(e)
		}
		patch.SecretRef = NullableString{true, &ref}
		if req.AuthMode != nil && cur.AuthMode != string(AccessKeys) {
			patch.Profile = NullableString{Set: true}
		}
		s.evict(id)
	default:
		return Account{}, invalid("invalid auth_mode")
	}
	b, _ := json.Marshal(params)
	patch.Params = (*json.RawMessage)(&b)
	row, e := s.Repo.Update(ctx, id, patch)
	if e != nil {
		return Account{}, e
	}
	_, _ = s.probeIdentity(ctx, row)
	s.emit(id, false)
	return s.Get(ctx, id)
}

const PermissionsTTL = 10 * time.Minute

func (s *Service) Test(ctx context.Context, id string) (TestResponse, error) {
	a, e := s.Repo.Get(ctx, id)
	if e != nil {
		return TestResponse{}, e
	}
	started := time.Now()
	i, e := s.probeIdentity(ctx, a)
	ms := uint64(time.Since(started).Milliseconds())
	if e == nil {
		return TestResponse{OK: true, LatencyMS: ms, Message: i.Account + " · " + i.ARN, Identity: i}, nil
	}
	var typed core.Error
	message := e.Error()
	if errors.As(e, &typed) {
		message = typed.Detail
		if typed.Kind == core.Invalid && strings.Contains(message, "not installed") {
			return TestResponse{}, e
		}
	}
	return TestResponse{LatencyMS: ms, Message: message, LoginRequired: strings.HasPrefix(message, "login required:")}, nil
}
func (s *Service) Permissions(ctx context.Context, id string, refresh bool) (Permissions, error) {
	a, e := s.Repo.Get(ctx, id)
	if e != nil {
		return Permissions{}, e
	}
	if !refresh && a.Permissions != nil && a.PermissionsCheckedAt != nil {
		now := chronotime.Now()
		age, e := now.Sub(*a.PermissionsCheckedAt).ToDuration()
		if e == nil && !now.Before(*a.PermissionsCheckedAt) && age < PermissionsTTL {
			if p := DecodePermissions(*a.Permissions); p != nil {
				return *p, nil
			}
		}
	}
	bin, e := s.binary()
	if e != nil {
		return Permissions{}, e
	}
	env, e := s.EnvFor(ctx, a, nil)
	if e != nil {
		return Permissions{}, e
	}
	commands := [][]string{{"sts", "get-caller-identity"}, {"s3api", "list-buckets", "--max-items", "1"}, {"sqs", "list-queues", "--max-results", "1"}, {"ec2", "describe-instances", "--max-results", "5"}, {"athena", "list-work-groups", "--max-results", "1"}, {"eks", "list-clusters", "--max-results", "1"}, {"rds", "describe-db-instances", "--max-records", "20"}}
	type result struct {
		out CLIOutput
		err error
	}
	results := make([]result, len(commands))
	var wg sync.WaitGroup
	for i, args := range commands {
		wg.Add(1)
		go func(i int, args []string) {
			defer wg.Done()
			results[i].out, results[i].err = s.runner.RunRaw(WithLane(ctx, Background), bin, WithJSONOutput(args), env, ProbeTimeout, nil)
		}(i, args)
	}
	wg.Wait()
	states := make([]PermState, 7)
	login := false
	for i, r := range results {
		st, lr := ClassifyProbe(r.out, r.err)
		states[i] = st
		login = login || lr
	}
	var ident *Identity
	if r := results[0]; r.err == nil && r.out.OK() {
		if v, e := ParseStdout(r.out.Stdout); e == nil {
			ident = ParseIdentity(v)
		}
	}
	if ident != nil {
		b, _ := json.Marshal(ident)
		_ = s.Repo.SetIdentity(ctx, id, b)
	}
	p := Permissions{CheckedAt: chronotime.Now(), Identity: ident, Services: ServicePerms{S3: states[1], SQS: states[2], EC2: states[3], Athena: states[4], EKS: states[5], RDS: states[6]}, LoginRequired: login}
	if !login {
		b, _ := json.Marshal(p)
		if e = s.Repo.SetPermissions(ctx, id, b); e != nil {
			return Permissions{}, e
		}
	}
	s.emit(id, false)
	return p, nil
}

func (s *Service) AttachSession(index *SSOIndex, a *Account) {
	if a.AuthMode == Profile {
		a.Session = index.SessionInfo(s.credentials, a.ID, a.Profile)
	}
}
func (s *Service) DataDir() string { return s.dataDir }
func (s *Service) CachedAllRegions(ctx context.Context, key string, compute func(context.Context) (any, error)) (any, error) {
	return s.regions.CachedAll(ctx, key, compute)
}
func (s *Service) InvalidateRegions(account string) { s.regions.Invalidate(account) }

func (s *Service) CLIStats() CLIStats { return s.runner.Stats() }

func (s *Service) touch(ctx context.Context, id string) {
	s.mu.Lock()
	at, ok := s.touched[id]
	due := !ok || time.Since(at) >= time.Minute
	if due {
		s.touched[id] = time.Now()
	}
	s.mu.Unlock()
	if due {
		s.Repo.TouchUsed(ctx, id)
	}
}

// Close cancels and joins owned background work. The host drains request handlers
// before Close; foreground CLI calls retain their request context lifetimes.
func (s *Service) Close() {
	s.closeOnce.Do(func() {
		s.mu.Lock()
		s.closed = true
		jobs := make([]struct{ account, id string }, 0, len(s.downloads))
		for id, e := range s.downloads {
			jobs = append(jobs, struct{ account, id string }{e.account, id})
		}
		s.mu.Unlock()
		s.stop()
		for _, job := range jobs {
			_, _ = s.CancelS3Download(job.account, job.id)
		}
		s.background.Wait()
	})
}
func (s *Service) startBackground(work func()) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return false
	}
	s.background.Add(1)
	go func() { defer s.background.Done(); work() }()
	return true
}
