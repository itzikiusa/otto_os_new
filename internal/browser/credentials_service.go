package browser

import (
	"context"
	"errors"
	"log/slog"
	"otto/internal/core"
	"otto/internal/secrets"
	"reflect"
	"strings"
)

type CreateCredentialRequest struct {
	Domain, Username, Password string
	AllowAgentUse              bool
	Notes                      string
}
type PatchCredentialRequest struct {
	Username        *string
	AllowAgentUse   *bool
	Notes, Password *string
}

// CredentialService borrows its real repository and SecretStore. Its callers
// enforce workspace and (for Reveal) human credential policy before entry.
// It never logs or returns credentials from ordinary row responses.
type CredentialService struct {
	repo    *CredentialsRepo
	secrets secrets.SecretStore
}

func NewCredentialService(repo *CredentialsRepo, store secrets.SecretStore) (*CredentialService, error) {
	if repo == nil || store == nil || (reflect.ValueOf(store).Kind() == reflect.Pointer && reflect.ValueOf(store).IsNil()) {
		return nil, errors.New("browser credential service requires repository and SecretStore")
	}
	if err := checkStore(repo.store); err != nil {
		return nil, err
	}
	return &CredentialService{repo, store}, nil
}
func (s *CredentialService) Create(ctx context.Context, workspace string, req CreateCredentialRequest) (Credential, error) {
	domain, username := NormalizeDomain(req.Domain), strings.TrimSpace(req.Username)
	if domain == "" {
		return Credential{}, core.Error{Kind: core.Invalid, Detail: "domain is required"}
	}
	if username == "" {
		return Credential{}, core.Error{Kind: core.Invalid, Detail: "username is required"}
	}
	if req.Password == "" {
		return Credential{}, core.Error{Kind: core.Invalid, Detail: "password is required"}
	}
	if err := ctx.Err(); err != nil {
		return Credential{}, err
	}
	id := core.NewID()
	ref := "browser-cred-" + id
	if err := s.secrets.Put(ref, req.Password); err != nil {
		return Credential{}, err
	}
	created, err := s.repo.Create(ctx, NewCredential{ID: id, WorkspaceID: workspace, Domain: domain, Username: username, KeychainRef: ref, AllowAgentUse: req.AllowAgentUse, Notes: req.Notes})
	if err != nil {
		if cleanupErr := s.secrets.Delete(ref); cleanupErr != nil {
			slog.Warn("failed to clean up browser credential secret after rejected create", "credential", id)
		}
	} // Preserve original row error, cleanup best effort.
	return created, err
}
func (s *CredentialService) existing(ctx context.Context, id string) (Credential, error) {
	row, ok, err := s.repo.Get(ctx, id)
	if err != nil {
		return Credential{}, err
	}
	if !ok {
		return Credential{}, core.Error{Kind: core.NotFound, Detail: "browser credential " + id}
	}
	return row, nil
}
func (s *CredentialService) Update(ctx context.Context, id string, req PatchCredentialRequest) (Credential, error) {
	row, err := s.existing(ctx, id)
	if err != nil {
		return Credential{}, err
	}
	if req.Password != nil {
		if *req.Password == "" {
			return Credential{}, core.Error{Kind: core.Invalid, Detail: "password cannot be empty"}
		}
		if err = s.secrets.Put(row.KeychainRef, *req.Password); err != nil {
			return Credential{}, err
		}
	}
	// Source intentionally rotates first and does not roll back on row conflict.
	return s.repo.Update(ctx, id, CredentialPatch{Username: req.Username, AllowAgentUse: req.AllowAgentUse, Notes: req.Notes})
}
func (s *CredentialService) Delete(ctx context.Context, id string) error {
	row, err := s.existing(ctx, id)
	if err != nil {
		return err
	}
	if err := s.secrets.Delete(row.KeychainRef); err != nil {
		slog.Warn("failed to delete browser credential secret", "credential", id)
	}
	return s.repo.Delete(ctx, id)
}
func (s *CredentialService) Reveal(ctx context.Context, id string, confirm bool) (string, error) {
	row, err := s.existing(ctx, id)
	if err != nil {
		return "", err
	}
	if !confirm {
		return "", core.Error{Kind: core.Invalid, Detail: `reveal requires an explicit {"confirm": true} body`}
	}
	password, ok, err := s.secrets.Get(row.KeychainRef)
	if err != nil {
		return "", err
	}
	if !ok {
		return "", core.Error{Kind: core.NotFound, Detail: "secret for browser credential " + id}
	}
	_ = s.repo.TouchLastUsed(ctx, id)
	slog.Info("browser credential revealed", "credential", id)
	return password, nil
}
