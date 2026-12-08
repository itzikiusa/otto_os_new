// Package kafka provides a Kafka-aware loopback relay over a host-owned tunnel.
package kafka

import (
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"net"
	"strconv"
	"strings"
)

// BrokerDial opens a connection through a host-authorized tunnel. It must
// honor the context and pass the original broker name to the remote resolver.
type BrokerDial func(context.Context, Endpoint) (net.Conn, error)

// Proxy owns the local listeners and broker sockets for a single cluster.
// The caller retains ownership of the tunnel used by BrokerDial.
type Proxy struct {
	state     *brokerProxyState
	bootstrap string
	stopWatch func() bool
}

// OpenProxy starts loopback listeners for the supplied Kafka bootstrap servers.
// Each listener resolves through dial. Pass a TLS configuration with the
// cluster's trust roots to enable TLS, or nil for a plaintext broker.
func OpenProxy(ctx context.Context, bootstrap string, dial BrokerDial, tlsConfig *tls.Config) (*Proxy, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	endpoints := ParseBootstrap(bootstrap)
	if len(endpoints) == 0 {
		return nil, errors.New("no bootstrap servers to tunnel")
	}
	state, err := newBrokerProxyState(ctx, dial, tlsConfig)
	if err != nil {
		return nil, err
	}
	locals := make([]string, 0, len(endpoints))
	for _, endpoint := range endpoints {
		port, err := state.ensureListener(endpoint)
		if err != nil {
			state.close()
			return nil, fmt.Errorf("bind broker listener: %w", err)
		}
		locals = append(locals, net.JoinHostPort("127.0.0.1", strconv.Itoa(int(port))))
	}
	if err := ctx.Err(); err != nil {
		state.close()
		return nil, err
	}
	return &Proxy{
		state: state, bootstrap: strings.Join(locals, ","),
		stopWatch: context.AfterFunc(ctx, state.close),
	}, nil
}

func (p *Proxy) LocalBootstrap() string { return p.bootstrap }

func (p *Proxy) RealEndpoint(port uint16) (Endpoint, bool) {
	return p.state.realEndpoint(port)
}

// Close stops the relay and joins accepted sockets and in-flight broker dials.
func (p *Proxy) Close() {
	p.stopWatch()
	p.state.close()
}
