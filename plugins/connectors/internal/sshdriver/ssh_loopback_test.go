package sshdriver

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/json"
	"encoding/pem"
	"fmt"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"testing"
	"time"

	"golang.org/x/crypto/ssh"
	"golang.org/x/crypto/ssh/knownhosts"
)

func TestProbeAuthenticatesUsingOpenSSHAgainstLoopbackFixture(t *testing.T) {
	executable, err := exec.LookPath("ssh")
	if err != nil || runtime.GOOS == "windows" {
		t.Skip("fixture requires OpenSSH and a POSIX shell")
	}
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()

	clientKey, client := testSSHKey(t)
	_, server := testSSHKey(t)
	config := &ssh.ServerConfig{
		PublicKeyCallback: func(meta ssh.ConnMetadata, got ssh.PublicKey) (*ssh.Permissions, error) {
			if meta.User() != "fixture" || !bytes.Equal(got.Marshal(), client.PublicKey().Marshal()) {
				return nil, fmt.Errorf("wrong fixture user or key")
			}
			return &ssh.Permissions{}, nil
		},
	}
	config.AddHostKey(server)
	served := make(chan error, 1)
	go func() {
		conn, err := listener.Accept()
		if err == nil {
			err = serveSSHFixture(conn, config)
		}
		served <- err
	}()

	files := t.TempDir()
	identity := filepath.Join(files, "client-key")
	block, err := ssh.MarshalPrivateKey(clientKey, "sshdriver fixture")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(identity, pem.EncodeToMemory(block), 0600); err != nil {
		t.Fatal(err)
	}
	knownHosts := filepath.Join(files, "known_hosts")
	line := knownhosts.Line([]string{listener.Addr().String()}, server.PublicKey()) + "\n"
	if err := os.WriteFile(knownHosts, []byte(line), 0600); err != nil {
		t.Fatal(err)
	}
	quote := func(value string) string { return "'" + strings.ReplaceAll(value, "'", `'\''`) + "'" }
	launcher := fixtureSSH(t, "#!/bin/sh\nexec "+quote(executable)+" -F /dev/null -o GlobalKnownHostsFile=/dev/null -o "+quote("UserKnownHostsFile="+knownHosts)+" \"$@\"\n")

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	port := listener.Addr().(*net.TCPAddr).Port
	response, err := probe(ctx, launcher, Profile{
		Host: "127.0.0.1", User: "fixture", IdentityFile: identity,
		Port: json.RawMessage(strconv.Itoa(port)),
	})
	if err != nil || response.Kind != "ok" {
		t.Fatalf("native OpenSSH did not complete fixture probe: %+v, %v", response, err)
	}
	select {
	case err := <-served:
		if err != nil {
			t.Fatal(err)
		}
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
}

func testSSHKey(t *testing.T) (ed25519.PrivateKey, ssh.Signer) {
	t.Helper()
	_, private, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	signer, err := ssh.NewSignerFromKey(private)
	if err != nil {
		t.Fatal(err)
	}
	return private, signer
}

func serveSSHFixture(conn net.Conn, config *ssh.ServerConfig) error {
	defer conn.Close()
	if err := conn.SetDeadline(time.Now().Add(5 * time.Second)); err != nil {
		return err
	}
	peer, channels, requests, err := ssh.NewServerConn(conn, config)
	if err != nil {
		return err
	}
	defer peer.Close()
	go ssh.DiscardRequests(requests)
	incoming, ok := <-channels
	if !ok || incoming.ChannelType() != "session" {
		return fmt.Errorf("OpenSSH did not open a fixture session")
	}
	channel, commands, err := incoming.Accept()
	if err != nil {
		return err
	}
	defer channel.Close()
	for request := range commands {
		if request.Type != "exec" {
			_ = request.Reply(false, nil)
			continue
		}
		var payload struct{ Command string }
		if err := ssh.Unmarshal(request.Payload, &payload); err != nil || payload.Command != "exit" {
			return fmt.Errorf("unexpected fixture command %q: %v", payload.Command, err)
		}
		if err := request.Reply(true, nil); err != nil {
			return err
		}
		_, err := channel.SendRequest("exit-status", false, ssh.Marshal(struct{ Status uint32 }{}))
		return err
	}
	return fmt.Errorf("OpenSSH did not send its headless probe command")
}
