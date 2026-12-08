// Package githubinventory implements the ordinary GitHub repository picker.
// Callers bind the supplied transport to one authorized Git account.
package githubinventory

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/url"
	"strings"
)

type Endpoint uint8

const (
	Search Endpoint = iota + 1
	Organization
	User
)

// PageRequest names one relative GET. The authenticated transport owns the
// provider origin, the account scope, the headers and all redirects.
type PageRequest struct {
	endpoint Endpoint
	uri      string
}

func (r PageRequest) Endpoint() Endpoint { return r.endpoint }

func (r PageRequest) RelativeURI() string { return r.uri }

// Page contains exactly one successful provider JSON document or the
// authenticated transport's original classified upstream failure.
// The transport applies the native body budget and JSON validation before
// returning a successful body. It never includes credentials or headers.
type Page struct {
	JSON    json.RawMessage
	Failure error `json:"-"`
}

// ReadPage is scoped to this inventory call. It reports upstream status,
// quota, network and invalid upstream body failures in Page.Failure.
// The second return is reserved for authority, protocol and context errors.
type ReadPage func(context.Context, PageRequest) (Page, error)

var (
	ErrInvalidPage       = errors.New("invalid GitHub inventory transport page")
	ErrNamespaceRequired = errors.New("set a namespace on this account first")
	ErrTransportRequired = errors.New("GitHub inventory requires an authenticated transport")
)

type RepoSummary struct {
	FullName    string `json:"full_name"`
	Name        string `json:"name"`
	CloneURL    string `json:"clone_url"`
	SSHURL      string `json:"ssh_url"`
	Description string `json:"description"`
	Private     bool   `json:"private"`
	UpdatedAt   string `json:"updated_at"`
}

// ListRepos reads one successful page, following the native picker behavior.
// Browse tries the user namespace after any classified organization failure.
func ListRepos(ctx context.Context, read ReadPage, namespace string, query *string) ([]RepoSummary, error) {
	if namespace == "" {
		return nil, ErrNamespaceRequired
	}
	if read == nil {
		return nil, ErrTransportRequired
	}
	if query != nil && *query != "" {
		encoded := strings.ReplaceAll(url.QueryEscape(*query+" org:"+namespace), "+", "%20")
		page, err := requestPage(ctx, read, PageRequest{Search, "/search/repositories?per_page=50&q=" + encoded})
		if err != nil {
			return nil, err
		}
		return projectPage(page, true)
	}
	suffix := namespace + "/repos?per_page=50&sort=updated"
	page, err := requestPage(ctx, read, PageRequest{Organization, "/orgs/" + suffix})
	if err != nil {
		return nil, err
	}
	if page.Failure != nil {
		page, err = requestPage(ctx, read, PageRequest{User, "/users/" + suffix})
		if err != nil {
			return nil, err
		}
	}
	return projectPage(page, false)
}

func requestPage(ctx context.Context, read ReadPage, request PageRequest) (Page, error) {
	if err := ctx.Err(); err != nil {
		return Page{}, err
	}
	page, err := read(ctx, request)
	if err != nil {
		return Page{}, err
	}
	if err := ctx.Err(); err != nil {
		return Page{}, err
	}
	hasFailure := page.Failure != nil
	hasBody := len(page.JSON) != 0
	if hasFailure == hasBody {
		return Page{}, ErrInvalidPage
	}
	return page, nil
}

func projectPage(page Page, search bool) ([]RepoSummary, error) {
	if page.Failure != nil {
		return nil, page.Failure
	}
	var document any
	dec := json.NewDecoder(bytes.NewReader(page.JSON))
	dec.UseNumber()
	if dec.Decode(&document) != nil || dec.Decode(new(any)) != io.EOF {
		return nil, ErrInvalidPage
	}
	if search {
		object, _ := document.(map[string]any)
		document = object["items"]
	}
	entries, _ := document.([]any)
	result := make([]RepoSummary, 0, len(entries))
	for _, entry := range entries {
		row, _ := entry.(map[string]any)
		text := func(key string) string {
			value, _ := row[key].(string)
			return value
		}
		private, _ := row["private"].(bool)
		result = append(result, RepoSummary{
			FullName: text("full_name"), Name: text("name"),
			CloneURL: text("clone_url"), SSHURL: text("ssh_url"),
			Description: text("description"), Private: private, UpdatedAt: text("updated_at"),
		})
	}
	return result, nil
}
