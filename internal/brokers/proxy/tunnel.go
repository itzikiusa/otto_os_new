package proxy

import (
	"context"
	"crypto/tls"
	"net"
	"strconv"
	"strings"
	"sync"

	"otto/internal/core"
	"otto/internal/sshplan"
	"otto/internal/sshruntime"
)

// Options reuses the actual shared SSH child owner. TLSConfig permits explicit
// private trust roots; absent roots use the frozen Mozilla pool in runtime.go.
type Options struct {
	SSH       sshruntime.Options
	TLSConfig *tls.Config
}

// BrokerTunnel owns a SOCKS SSH child and the Kafka-aware local listeners.
// Its context is the cached generation's lifetime, not an individual request.
type BrokerTunnel struct {
	ssh       *sshruntime.Tunnel
	state     *brokerProxyState
	bootstrap string
	stop      chan struct{}
	done      chan struct{}
	once      sync.Once
	closeErr  error
}

func OpenBrokerTunnel(ctx context.Context, config sshplan.TunnelConfig, bootstrap string, usesTLS, skipVerify bool, options Options) (*BrokerTunnel, error) {
	ssh, err := sshruntime.OpenSOCKS(ctx, config, options.SSH)
	if err != nil {
		return nil, err
	}
	tlsConfig := options.TLSConfig
	if usesTLS {
		if tlsConfig == nil {
			tlsConfig = &tls.Config{}
		} else {
			tlsConfig = tlsConfig.Clone()
		}
		tlsConfig.InsecureSkipVerify = skipVerify
	}
	state, err := newBrokerProxyState(ctx, net.JoinHostPort("127.0.0.1", strconv.Itoa(int(ssh.LocalPort()))), usesTLS, tlsConfig)
	if err != nil {
		ssh.Close()
		return nil, err
	}
	var locals []string
	for _, endpoint := range ParseBootstrap(bootstrap) {
		port, err := state.ensureListener(endpoint)
		if err != nil {
			state.close()
			ssh.Close()
			return nil, core.Error{Kind: core.Internal, Detail: "bind broker listener: " + err.Error()}
		}
		locals = append(locals, net.JoinHostPort("127.0.0.1", strconv.Itoa(int(port))))
	}
	if len(locals) == 0 {
		state.close()
		ssh.Close()
		return nil, core.Error{Kind: core.Invalid, Detail: "no bootstrap servers to tunnel"}
	}
	tunnel := &BrokerTunnel{ssh: ssh, state: state, bootstrap: strings.Join(locals, ","), stop: make(chan struct{}), done: make(chan struct{})}
	go func() {
		select {
		case <-ctx.Done():
		case <-tunnel.stop:
		}
		state.close()
		tunnel.closeErr = ssh.Close()
		close(tunnel.done)
	}()
	return tunnel, nil
}

func (t *BrokerTunnel) LocalBootstrap() string { return t.bootstrap }
func (t *BrokerTunnel) SOCKSURL() string {
	return "socks5h://" + net.JoinHostPort("127.0.0.1", strconv.Itoa(int(t.ssh.LocalPort())))
}
func (t *BrokerTunnel) IsAlive() bool {
	select {
	case <-t.done:
		return false
	default:
		return t.ssh.IsAlive()
	}
}
func (t *BrokerTunnel) RealEndpoint(port uint16) (Endpoint, bool) { return t.state.realEndpoint(port) }
func (t *BrokerTunnel) Close() error {
	t.once.Do(func() { close(t.stop) })
	<-t.done
	return t.closeErr
}
