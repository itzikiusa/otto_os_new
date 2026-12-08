package netguard

import (
	"context"
	"encoding/binary"
	"fmt"
	"io"
	"net"
	"net/netip"
	"net/url"
	"strconv"
	"strings"
	"time"
)

func isSOCKS(scheme string) bool {
	switch scheme {
	case "socks4", "socks4a", "socks5", "socks5h":
		return true
	}
	return false
}

// dialAddress vets hostnames and direct-target literals, but preserves the
// source connector's numeric-proxy escape hatch (no DNS resolver invocation).
func (g *Guard) dialAddress(ctx context.Context, network, address string, proxy bool) (net.Conn, error) {
	host, p, err := net.SplitHostPort(address)
	if err != nil {
		return nil, err
	}
	port, err := strconv.ParseUint(p, 10, 16)
	if err != nil {
		return nil, err
	}
	var addrs []netip.AddrPort
	if ip, err := netip.ParseAddr(host); proxy && err == nil {
		addrs = []netip.AddrPort{netip.AddrPortFrom(ip, uint16(port))}
	} else {
		addrs, err = g.ResolveHostChecked(ctx, host, uint16(port))
		if err != nil {
			return nil, err
		}
	}
	dial := (&net.Dialer{}).DialContext
	if g != nil && g.DialContext != nil {
		dial = g.DialContext
	}
	var last error
	for _, addr := range addrs {
		conn, err := dial(ctx, network, addr.String())
		if err == nil {
			return conn, nil
		}
		last = err
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
	}
	return nil, last
}
func (g *Guard) dialSOCKS(ctx context.Context, network, address string, proxy *url.URL) (net.Conn, error) {
	host, p, err := net.SplitHostPort(address)
	if err != nil {
		return nil, err
	}
	port64, err := strconv.ParseUint(p, 10, 16)
	if err != nil {
		return nil, err
	}
	port := uint16(port64)
	// reqwest resolves the destination before connecting for socks4/socks5,
	// vetting all DNS answers, then pins the first answer into the handshake.
	if proxy.Scheme == "socks4" || proxy.Scheme == "socks5" {
		addrs, err := g.ResolveHostChecked(ctx, host, port)
		if err != nil {
			return nil, err
		}
		host = addrs[0].Addr().String()
	}
	proxyPort := proxy.Port()
	if proxyPort == "" {
		proxyPort = "1080"
	}
	conn, err := g.dialAddress(ctx, network, net.JoinHostPort(proxy.Hostname(), proxyPort), true)
	if err != nil {
		return nil, err
	}
	// Handshake IO must stop with request cancellation even without a deadline.
	stop := context.AfterFunc(ctx, func() { conn.Close() })
	if deadline, ok := ctx.Deadline(); ok {
		conn.SetDeadline(deadline)
	}
	if strings.HasPrefix(proxy.Scheme, "socks4") {
		err = socks4Handshake(conn, host, port)
	} else {
		err = socks5Handshake(conn, host, port, proxy.User)
	}
	if !stop() && ctx.Err() != nil {
		conn.Close()
		return nil, ctx.Err()
	}
	if err != nil {
		conn.Close()
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		return nil, err
	}
	conn.SetDeadline(time.Time{})
	return conn, nil
}
func writeFrame(conn net.Conn, frame []byte) error {
	for len(frame) > 0 {
		n, err := conn.Write(frame)
		if err != nil {
			return err
		}
		if n == 0 {
			return io.ErrShortWrite
		}
		frame = frame[n:]
	}
	return nil
}
func socks4Handshake(conn net.Conn, host string, port uint16) error {
	frame := []byte{4, 1, byte(port >> 8), byte(port), 0, 0, 0, 255, 0}
	if ip, err := netip.ParseAddr(host); err == nil {
		if !ip.Is4() {
			return fmt.Errorf("SOCKS4 does not support IPv6")
		}
		b := ip.As4()
		copy(frame[4:8], b[:])
	} else {
		frame = append(frame, host...)
		frame = append(frame, 0)
	}
	// hyper-util SOCKS4 always sends an empty USERID, including URL userinfo.
	if err := writeFrame(conn, frame); err != nil {
		return err
	}
	reply := make([]byte, 8)
	if _, err := io.ReadFull(conn, reply); err != nil {
		return err
	}
	if reply[0] != 0 || reply[1] != 90 {
		return fmt.Errorf("SOCKS4 connect rejected: version %d status %d", reply[0], reply[1])
	}
	return nil
}
func socks5Handshake(conn net.Conn, host string, port uint16, user *url.Userinfo) error {
	method := byte(0)
	if user != nil {
		method = 2
	}
	// Source offers exactly one method and rejects a server selecting another.
	if err := writeFrame(conn, []byte{5, 1, method}); err != nil {
		return err
	}
	reply := make([]byte, 2)
	if _, err := io.ReadFull(conn, reply); err != nil {
		return err
	}
	if reply[0] != 5 || reply[1] != method {
		return fmt.Errorf("SOCKS5 authentication method rejected")
	}
	if user != nil {
		username := user.Username()
		password, _ := user.Password()
		if len(username) > 255 || len(password) > 255 {
			return fmt.Errorf("SOCKS5 credentials too long")
		}
		frame := append([]byte{1, byte(len(username))}, username...)
		frame = append(frame, byte(len(password)))
		frame = append(frame, password...)
		if err := writeFrame(conn, frame); err != nil {
			return err
		}
		if _, err := io.ReadFull(conn, reply); err != nil {
			return err
		}
		if reply[0] != 1 || reply[1] != 0 {
			return fmt.Errorf("SOCKS5 authentication failed")
		}
	}
	frame := []byte{5, 1, 0}
	if ip, err := netip.ParseAddr(host); err == nil {
		if ip.Is4() {
			frame = append(frame, 1)
			b := ip.As4()
			frame = append(frame, b[:]...)
		} else {
			frame = append(frame, 4)
			b := ip.As16()
			frame = append(frame, b[:]...)
		}
	} else {
		if len(host) > 255 {
			return fmt.Errorf("SOCKS5 host too long")
		}
		frame = append(frame, 3, byte(len(host)))
		frame = append(frame, host...)
	}
	frame = binary.BigEndian.AppendUint16(frame, port)
	if err := writeFrame(conn, frame); err != nil {
		return err
	}
	head := make([]byte, 4)
	if _, err := io.ReadFull(conn, head); err != nil {
		return err
	}
	if head[0] != 5 || head[1] != 0 || head[2] != 0 {
		return fmt.Errorf("SOCKS5 connect rejected: status %d", head[1])
	}
	remaining := 0
	switch head[3] {
	case 1:
		remaining = 4
	case 4:
		remaining = 16
	case 3:
		var n [1]byte
		if _, err := io.ReadFull(conn, n[:]); err != nil {
			return err
		}
		remaining = int(n[0])
	default:
		return fmt.Errorf("SOCKS5 invalid response address type %d", head[3])
	}
	_, err := io.ReadFull(conn, make([]byte, remaining+2))
	return err
}
