package sessionmanager

import (
	"context"
	"encoding/json"

	"otto/internal/accountsrepo"
	"otto/internal/core"
	"otto/internal/provideraccounts"
	"otto/internal/pty"
	"otto/internal/sessionmodel"
)

type launchAccount struct {
	account accountsrepo.ProviderAccount
	home    string
}

func (m *Manager) resolveAccount(ctx context.Context, owner, provider string, obj map[string]json.RawMessage) (*launchAccount, error) {
	raw, ok := obj["account_id"]
	if !ok || string(raw) == "null" {
		return nil, nil
	}
	id := stringField(obj, "account_id")
	if id == "" {
		return nil, failure(core.Invalid, "account_id must be a nonempty profile ID or null")
	}
	if m.options.ProviderAccounts == nil || m.options.ProviderAccountsRoot == "" {
		return nil, failure(core.Invalid, "provider account support is unavailable")
	}
	account, e := m.options.ProviderAccounts.Get(ctx, owner, id)
	if e != nil {
		return nil, e
	}
	if account.Provider != provider {
		return nil, failure(core.Invalid, "selected account belongs to a different provider")
	}
	home, e := provideraccounts.AccountHome(m.options.ProviderAccountsRoot, account.ID)
	if e != nil {
		return nil, e
	}
	if e = provideraccounts.PrepareHome(home); e != nil {
		return nil, e
	}
	return &launchAccount{account: account, home: home}, nil
}
func accountCommand(spec pty.CommandSpec) provideraccounts.CommandSpec {
	env := make([]provideraccounts.EnvVar, 0, len(spec.Env))
	for _, kv := range spec.Env {
		env = append(env, provideraccounts.EnvVar{Key: kv[0], Value: kv[1]})
	}
	return provideraccounts.CommandSpec{Program: spec.Program, Args: append([]string{}, spec.Args...), Cwd: spec.CWD, Env: env}
}
func validateLaunchAccount(spec pty.CommandSpec, account *launchAccount) error {
	if account == nil {
		return nil
	}
	return provideraccounts.ValidateAccount(accountCommand(spec), account.account, nil)
}
func applyLaunchAccount(spec *pty.CommandSpec, account *launchAccount) error {
	if account == nil {
		return nil
	}
	command := accountCommand(*spec)
	if e := provideraccounts.ApplyAccount(&command, account.account, account.home, nil); e != nil {
		return e
	}
	spec.Program, spec.Args, spec.CWD = command.Program, command.Args, command.Cwd
	spec.Env = make([][2]string, 0, len(command.Env))
	for _, kv := range command.Env {
		spec.Env = append(spec.Env, [2]string{kv.Key, kv.Value})
	}
	return nil
}

// ProviderHome computes the selected profile's native CLI home without opening
// credentials. Owner/provider authorization is performed afresh at every launch.
func (m *Manager) ProviderHome(row sessionmodel.Session) *string {
	if m.options.ProviderAccounts == nil || m.options.ProviderAccountsRoot == "" {
		return nil
	}
	id := stringField(metadata(row.Meta), "account_id")
	if id == "" {
		return nil
	}
	home, e := provideraccounts.AccountHome(m.options.ProviderAccountsRoot, id)
	if e != nil {
		return nil
	}
	return &home
}
