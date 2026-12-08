//go:build !otto_mcp_provider_disabled

package mcp

const ProviderTransportCompiled = true

type nativeProviderTransport struct{ *ClientPool }

func newProviderTransport(secrets SecretReader) providerTransport {
	return nativeProviderTransport{NewClientPool(secrets)}
}

func (p nativeProviderTransport) Checkout(server ServerDetail) (providerLease, error) {
	lease, err := p.ClientPool.Checkout(server)
	if err != nil {
		return nil, err
	}
	return nativeProviderLease{lease}, nil
}

func (p nativeProviderTransport) borrowRecent(id string) providerLease {
	lease := p.ClientPool.borrowRecent(id)
	if lease == nil {
		return nil
	}
	return nativeProviderLease{lease}
}

type nativeProviderLease struct{ *ClientLease }

func (l nativeProviderLease) Client() providerClient { return l.ClientLease.Client() }
