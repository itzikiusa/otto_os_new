package awshttp

import (
	"context"
	"errors"
	"io"
	"net/http"
	"os"
	"otto/internal/access"
	"otto/internal/auth"
	"otto/internal/aws"
	"otto/internal/aws/install"
	"otto/internal/awsconsole"
	"otto/internal/events"
	"otto/internal/identity"
	"otto/internal/state"
	"otto/internal/streamguard"
	"path/filepath"
)

type Options struct {
	Store            *state.Store
	Service          *aws.Service
	EC2ListProjector aws.EC2ListProjector
	Installer        *install.Installer
	Events           *events.Bus
	Home             string
	Env              []string
	Resolve          func(*http.Request) (auth.Context, error)
	Guard            func(*http.Request, auth.Context, string) error
}
type Handler struct {
	*awsconsole.Handler
	o          Options
	operations map[string]awsconsole.Operation
}

func New(o Options) (*Handler, error) {
	if o.Store == nil || o.Service == nil || o.Installer == nil || o.Events == nil || o.Resolve == nil || o.Guard == nil {
		return nil, errors.New("awshttp requires actual state, service, installer, events, authentication resolver and request guard")
	}
	h := &Handler{o: o}
	h.operations = h.bindConsole()
	for _, endpoint := range awsconsole.Endpoints() {
		if h.operations[endpoint.Operation] == nil {
			return nil, errors.New("missing AWS Console operation: " + endpoint.Operation)
		}
	}
	mux, err := awsconsole.New(awsconsole.Options{Store: o.Store, Resolve: o.Resolve, Guard: o.Guard},
		func(op string, w http.ResponseWriter, r *http.Request, a auth.Context, p map[string]string) {
			h.operations[op](w, r, a, p)
		})
	if err != nil {
		return nil, err
	}
	h.Handler = mux
	return h, nil
}

func writeJSON(w http.ResponseWriter, r *http.Request, status int, value any) {
	awsconsole.WriteJSON(w, r, status, value)
}
func problem(w http.ResponseWriter, r *http.Request, err error) { awsconsole.Problem(w, r, err) }
func forbidden(message string) error                            { return awsconsole.Forbidden(message) }

func (h *Handler) account(w http.ResponseWriter, r *http.Request, a auth.Context, id, operation string, bucket *string) (aws.AccountRow, bool) {
	if e := aws.CheckAccount(r.Context(), h.o.Store, a.EffectiveUser, id, operation, bucket); e != nil {
		problem(w, r, e)
		return aws.AccountRow{}, false
	}
	row, e := h.o.Service.Repo.Get(r.Context(), id)
	if e != nil {
		problem(w, r, e)
		return row, false
	}
	return row, true
}
func reply[T any](w http.ResponseWriter, r *http.Request, value T, e error) {
	if e != nil {
		problem(w, r, e)
		return
	}
	writeJSON(w, r, 200, value)
}
func (h *Handler) ssoIndex() *aws.SSOIndex {
	env := h.o.Env
	if env == nil {
		env = os.Environ()
	}
	config, credentials := aws.DiscoveryPaths(h.o.Home, env)
	return aws.LoadSSOIndex(config, credentials, filepath.Join(h.o.Home, ".aws", "sso", "cache"))
}
func (h *Handler) streamAuthorized(ctx context.Context, id, bucket, user string) bool {
	fresh, e := identity.New(h.o.Store).Get(ctx, user)
	if e != nil || fresh.Disabled {
		return false
	}
	cap, e := access.NewGrantsRepo(h.o.Store).CapabilityOf(ctx, fresh, access.AwsS3)
	if e != nil || cap < access.View {
		return false
	}
	ok, e := aws.AccessAllowed(ctx, h.o.Store, fresh, id, "s3_read", &bucket)
	return e == nil && ok
}
func (h *Handler) guardedBody(ctx context.Context, body io.ReadCloser, id, bucket, user string) (io.ReadCloser, error) {
	return streamguard.GuardBody(ctx, body, func(ctx context.Context) bool { return h.streamAuthorized(ctx, id, bucket, user) })
}
