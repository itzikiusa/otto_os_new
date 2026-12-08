package memory

import (
	"context"
	"otto/internal/state"
)

// NewRemote retains the local repository for source governance/graph operations;
// only the explicitly remote-enabled source operations are dispatched to host.
func NewRemote(store *state.Store, base, token string) (*Service, error) {
	s, e := New(store)
	if e != nil {
		return nil, e
	}
	s.remote = NewRemoteClient(base, token)
	return s, nil
}
func NewWithVault(store *state.Store, root string) (*Service, error) {
	s, e := New(store)
	if e != nil {
		return nil, e
	}
	s.vault = NewVaultWriter(root)
	return s, nil
}
func (s *Service) ReindexVault(ctx context.Context, ws, by, dir string) (int, error) {
	notes, e := ReadDirNotes(dir)
	if e != nil {
		return 0, e
	}
	n := len(notes)
	_, e = s.Save(ctx, ws, by, notes)
	if e != nil {
		return 0, e
	}
	return n, nil
}

// UsesStore checks the borrowed repository identity for host composition.
func (s *Service) UsesStore(store *state.Store) bool { return s != nil && s.store == store }
