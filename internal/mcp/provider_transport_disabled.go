//go:build otto_mcp_provider_disabled

package mcp

const ProviderTransportCompiled = false

func newProviderTransport(SecretReader) providerTransport { return disabledProviderTransport{} }
