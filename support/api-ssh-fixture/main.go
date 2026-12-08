// api-ssh-fixture is a root-run process fixture, never an application transport.
// It accepts the source ssh -D argv but serves only SOCKS domain requests to one
// explicitly supplied private loopback peer. It never launches ssh or resolves
// the requested target host. The parent pins and copies this artifact as ssh.
package main

import (
	"fmt"
	"io"
	"net"
	"os"
	"strconv"
	"strings"
)

func forwardingAddress(args []string) (string, error) {
	address := ""
	for i, arg := range args {
		if arg == "-D" && i+1 < len(args) {
			if address != "" {
				return "", fmt.Errorf("duplicate dynamic forward")
			}
			address = args[i+1]
		}
	}
	host, port, err := net.SplitHostPort(address)
	if err != nil || host != "127.0.0.1" {
		return "", fmt.Errorf("private dynamic forward required")
	}
	n, err := strconv.ParseUint(port, 10, 16)
	if err != nil || n == 0 {
		return "", fmt.Errorf("invalid private port")
	}
	return address, nil
}
func privateTarget(address string) bool {
	host, port, err := net.SplitHostPort(address)
	if err != nil || host != "127.0.0.1" {
		return false
	}
	n, err := strconv.ParseUint(port, 10, 16)
	return err == nil && n > 0
}
func main() {
	address, err := forwardingAddress(os.Args[1:])
	target := os.Getenv("OTTO_API_SSH_FIXTURE_TARGET")
	if err != nil || !privateTarget(target) {
		fmt.Fprintln(os.Stderr, "invalid private fixture configuration")
		os.Exit(2)
	}
	listener, err := net.Listen("tcp", address)
	if err != nil {
		fmt.Fprintln(os.Stderr, "bind:", err)
		os.Exit(1)
	}
	_, port, _ := net.SplitHostPort(address)
	fmt.Fprintf(os.Stderr, "debug1: Local forwarding listening on 127.0.0.1 port %s.\n", port)
	for {
		conn, err := listener.Accept()
		if err != nil {
			os.Exit(3)
		}
		go serve(conn, target)
	}
}
func serve(conn net.Conn, target string) {
	defer conn.Close()
	head := make([]byte, 2)
	if _, err := io.ReadFull(conn, head); err != nil || head[0] != 5 {
		return
	}
	methods := make([]byte, int(head[1]))
	if _, err := io.ReadFull(conn, methods); err != nil {
		return
	}
	if _, err := conn.Write([]byte{5, 0}); err != nil {
		return
	}
	request := make([]byte, 5)
	if _, err := io.ReadFull(conn, request); err != nil || request[0] != 5 || request[1] != 1 || request[3] != 3 {
		return
	}
	domain := make([]byte, int(request[4])+2)
	if _, err := io.ReadFull(conn, domain); err != nil || !strings.HasSuffix(string(domain[:len(domain)-2]), ".invalid") {
		return
	}
	peer, err := net.Dial("tcp", target)
	if err != nil {
		return
	}
	defer peer.Close()
	if _, err := conn.Write([]byte{5, 0, 0, 1, 127, 0, 0, 1, 0, 80}); err != nil {
		return
	}
	done := make(chan struct{})
	go func() { _, _ = io.Copy(peer, conn); _ = peer.Close(); close(done) }()
	_, _ = io.Copy(conn, peer)
	_ = conn.Close()
	<-done
}
