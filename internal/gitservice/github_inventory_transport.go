package gitservice

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"otto/internal/core"
	"otto/internal/githubinventory"
	"otto/internal/serdejson"
	"strings"
)

// maxGithubInventoryBodyBytes matches Rust's MAX_PROVIDER_BODY_BYTES (16 MiB).
const maxGithubInventoryBodyBytes = 16 << 20

var errInventoryProtocol = errors.New("unexpected GitHub inventory transport sequence")

// newInventoryReader binds one host-owned authenticated transport closure to
// this Github client. Credentials, the fixed api.github.com origin, TLS,
// redirect stripping, retry, bounded body reading, and status classification
// all remain inside the host; githubinventory receives only canonical JSON or
// a classified upstream error.
func (g *Github) newInventoryReader(search bool) githubinventory.ReadPage {
	calls := 0
	orgFailed := false
	return func(ctx context.Context, req githubinventory.PageRequest) (githubinventory.Page, error) {
		if err := ctx.Err(); err != nil {
			return githubinventory.Page{}, err
		}
		if err := validateInventoryTransition(search, calls, orgFailed, req.Endpoint()); err != nil {
			return githubinventory.Page{}, err
		}
		if err := validateInventoryRelativeURI(req.Endpoint(), req.RelativeURI()); err != nil {
			return githubinventory.Page{}, err
		}
		calls++

		httpReq, err := g.request(ctx, http.MethodGet, req.RelativeURI(), nil)
		if err != nil {
			if ctxErr := ctx.Err(); ctxErr != nil {
				return githubinventory.Page{}, ctxErr
			}
			if req.Endpoint() == githubinventory.Organization {
				orgFailed = true
			}
			return githubinventory.Page{Failure: err}, nil
		}

		resp, err := g.http.Send(httpReq)
		if err != nil {
			if ctxErr := ctx.Err(); ctxErr != nil {
				return githubinventory.Page{}, ctxErr
			}
			if req.Endpoint() == githubinventory.Organization {
				orgFailed = true
			}
			return githubinventory.Page{Failure: err}, nil
		}
		defer resp.Body.Close()

		raw, err := readBoundedInventoryJSON(resp)
		if err != nil {
			if ctxErr := ctx.Err(); ctxErr != nil {
				return githubinventory.Page{}, ctxErr
			}
			if req.Endpoint() == githubinventory.Organization {
				orgFailed = true
			}
			return githubinventory.Page{Failure: err}, nil
		}
		return githubinventory.Page{JSON: raw}, nil
	}
}

func validateInventoryTransition(search bool, calls int, orgFailed bool, endpoint githubinventory.Endpoint) error {
	if search {
		if calls == 0 && endpoint == githubinventory.Search {
			return nil
		}
		return errInventoryProtocol
	}
	switch {
	case calls == 0 && endpoint == githubinventory.Organization:
		return nil
	case calls == 1 && orgFailed && endpoint == githubinventory.User:
		return nil
	default:
		return errInventoryProtocol
	}
}

func validateInventoryRelativeURI(endpoint githubinventory.Endpoint, uri string) error {
	if uri == "" || strings.Contains(uri, "://") || strings.HasPrefix(uri, "//") {
		return errInventoryProtocol
	}
	for i := 0; i < len(uri); i++ {
		if uri[i] < 0x20 || uri[i] == 0x7f {
			return errInventoryProtocol
		}
	}
	switch endpoint {
	case githubinventory.Search:
		if !strings.HasPrefix(uri, "/search/repositories?per_page=50&q=") {
			return errInventoryProtocol
		}
		return nil
	case githubinventory.Organization, githubinventory.User:
		prefix := "/orgs/"
		if endpoint == githubinventory.User {
			prefix = "/users/"
		}
		const suffix = "/repos?per_page=50&sort=updated"
		if !strings.HasPrefix(uri, prefix) || !strings.HasSuffix(uri, suffix) {
			return errInventoryProtocol
		}
		segment := uri[len(prefix) : len(uri)-len(suffix)]
		// Refuse path traversal, extra path segments, query/fragment injection,
		// or percent-encoded separators before touching api.github.com.
		if segment == "" || segment == "." || segment == ".." || strings.ContainsAny(segment, "/\\?#% \t") {
			return errInventoryProtocol
		}
		return nil
	default:
		return errInventoryProtocol
	}
}

func readBoundedInventoryJSON(resp *http.Response) (json.RawMessage, error) {
	if resp.ContentLength > maxGithubInventoryBodyBytes {
		return nil, core.Error{
			Kind:   core.Upstream,
			Detail: fmt.Sprintf("github: response body (%d bytes) exceeded %d byte cap", resp.ContentLength, maxGithubInventoryBodyBytes),
		}
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, maxGithubInventoryBodyBytes+1))
	if err != nil {
		return nil, core.Error{Kind: core.Upstream, Detail: "github: bad json: " + err.Error()}
	}
	if len(body) > maxGithubInventoryBodyBytes {
		return nil, core.Error{
			Kind:   core.Upstream,
			Detail: fmt.Sprintf("github: response body exceeded %d byte cap", maxGithubInventoryBodyBytes),
		}
	}
	if _, err := serdejson.ParseValue(body); err != nil {
		return nil, core.Error{Kind: core.Upstream, Detail: "github: bad json: " + err.Error()}
	}
	return json.RawMessage(body), nil
}

func (g *Github) listReposViaInventory(ctx context.Context, namespace string, query *string) ([]RemoteRepoSummary, error) {
	search := query != nil && *query != ""
	rows, err := githubinventory.ListRepos(ctx, g.newInventoryReader(search), namespace, query)
	if err != nil {
		if errors.Is(err, githubinventory.ErrNamespaceRequired) {
			return nil, providerInvalid(err.Error())
		}
		if errors.Is(err, githubinventory.ErrInvalidPage) || errors.Is(err, githubinventory.ErrTransportRequired) || errors.Is(err, errInventoryProtocol) {
			return nil, core.Error{Kind: core.Upstream, Detail: "github: " + err.Error()}
		}
		return nil, err
	}
	result := make([]RemoteRepoSummary, len(rows))
	for i, row := range rows {
		result[i] = RemoteRepoSummary{
			FullName:    row.FullName,
			Name:        row.Name,
			CloneURL:    row.CloneURL,
			SSHURL:      row.SSHURL,
			Description: row.Description,
			Private:     row.Private,
			UpdatedAt:   row.UpdatedAt,
		}
	}
	return result, nil
}
