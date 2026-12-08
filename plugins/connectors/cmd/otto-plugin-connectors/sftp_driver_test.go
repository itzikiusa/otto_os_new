package main

import (
	"bufio"
	"context"
	"encoding/json"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/itzikiusa/otto-plugin-connectors/internal/sftp"
)

type localSFTPFixture struct {
	runner   *sftp.OSRunner
	server   string
	commands chan string
}

func (fixture localSFTPFixture) Run(ctx context.Context, command sftp.Command) (sftp.Output, error) {
	if fixture.commands != nil {
		fixture.commands <- string(command.Input)
	}
	command.Program = "/usr/bin/sftp"
	command.Args = []string{"-b", "-", "-D", fixture.server}
	return fixture.runner.Run(ctx, command)
}

func TestSFTPWorkerUsesRealLocalOpenSSHForRoutineOperations(t *testing.T) {
	if _, err := os.Stat("/usr/bin/sftp"); err != nil {
		t.Skip("system sftp client unavailable")
	}
	server := "/usr/libexec/sftp-server"
	if _, err := os.Stat(server); err != nil {
		server = "/usr/lib/openssh/sftp-server"
		if _, err := os.Stat(server); err != nil {
			t.Skip("system sftp server unavailable")
		}
	}
	fixture := localSFTPFixture{runner: sftp.NewOSRunner(nil), server: server, commands: make(chan string, 64)}
	root := t.TempDir()
	pool := sftp.NewPool(sftp.PoolOptions{Session: sftp.Options{Runner: fixture, TempDir: root}})
	client, worker := net.Pipe()
	t.Cleanup(func() { client.Close(); worker.Close() })
	client.SetDeadline(time.Now().Add(3 * time.Second))
	done := make(chan error, 1)
	go func() { done <- serveSFTPWithPool(worker, worker, pool) }()
	line := bufio.NewReader(client)
	conn := &sftpProfile{Actor: "fixture-editor", Connection: "saved-fixture", Host: "fixture.invalid"}
	var id uint64
	call := func(operation, path, to string, output any) {
		t.Helper()
		id++
		request := sftpRequest{Version: protocolVersion, ID: id, Operation: operation, Profile: conn, Path: path, To: to}
		if operation == "upload" || operation == "download" {
			request.TransferID = "fixture-transfer"
		}
		if err := json.NewEncoder(client).Encode(request); err != nil {
			t.Fatal(err)
		}
		response, err := line.ReadBytes('\n')
		if err != nil {
			t.Fatal(err)
		}
		var reply struct {
			ID     uint64          `json:"id"`
			Output json.RawMessage `json:"output"`
			Error  *sftpProblem    `json:"error"`
		}
		if err := json.Unmarshal(response, &reply); err != nil || reply.ID != id || reply.Error != nil {
			t.Fatalf("%s: %s (%v)", operation, response, err)
		}
		if request.TransferID != "" {
			var result sftpStageResult
			if err := json.Unmarshal(reply.Output, &result); err != nil || result.Error != nil {
				t.Fatalf("%s: %s (%v)", operation, reply.Output, err)
			}
		}
		if output != nil {
			if err := json.Unmarshal(reply.Output, output); err != nil {
				t.Fatal(err)
			}
		}
	}
	dir := filepath.Join(root, "directory with spaces")
	call("mkdir", dir, "", nil)
	path := filepath.Join(dir, "first file")
	if err := os.WriteFile(path, []byte("real SFTP contents"), 0600); err != nil {
		t.Fatal(err)
	}
	var listing sftpListing
	call("list", dir, "", &listing)
	if listing.Path != dir || listing.Truncated || len(listing.Entries) != 2 || listing.Entries[1].Name != "first file" {
		t.Fatalf("unexpected directory listing: %+v", listing)
	}
	var preview sftpPreview
	readPreview := func(remote string) {
		t.Helper()
		for len(fixture.commands) != 0 {
			<-fixture.commands
		}
		call("read", remote, "", &preview)
		var commands []string
		for len(fixture.commands) != 0 {
			commands = append(commands, <-fixture.commands)
		}
		if len(commands) != 1 || !strings.HasPrefix(commands[0], "get ") {
			t.Fatalf("preview should fetch one snapshot, got commands %q", commands)
		}
	}
	readPreview(path)
	if preview.Text != "real SFTP contents" || preview.Truncated || preview.Binary {
		t.Fatal(preview)
	}
	symlink := filepath.Join(dir, "symlink")
	if err := os.Symlink(path, symlink); err != nil {
		t.Fatal(err)
	}
	readPreview(symlink)
	if preview.Text != "real SFTP contents" || preview.Truncated || preview.Binary {
		t.Fatal(preview)
	}
	call("remove", symlink, "", nil)
	stage := filepath.Join(dir, ".otto-transfer-fixture.part")
	call("upload", path, stage, nil)
	var size uint64
	call("file_size", stage, "", &size)
	if size != uint64(len(preview.Text)) {
		t.Fatalf("staged upload size = %d", size)
	}
	published := filepath.Join(dir, "published")
	call("publish_no_replace", stage, published, nil)
	call("remove", stage, "", nil)
	local := filepath.Join(root, "downloaded")
	call("download", published, local, nil)
	if data, err := os.ReadFile(local); err != nil || string(data) != preview.Text {
		t.Fatalf("downloaded %q (%v)", data, err)
	}
	call("remove", published, "", nil)
	large := filepath.Join(root, "large.txt")
	prefix := strings.Repeat("a", sftp.ReadCap-1)
	if err := os.WriteFile(large, []byte(prefix+"é"), 0600); err != nil {
		t.Fatal(err)
	}
	readPreview(large)
	if preview.Text != prefix || !preview.Truncated || preview.Binary {
		t.Fatalf("unexpected large text preview: length=%d truncated=%t binary=%t", len(preview.Text), preview.Truncated, preview.Binary)
	}
	binary := filepath.Join(root, "binary.data")
	if err := os.WriteFile(binary, []byte{0xff}, 0600); err != nil {
		t.Fatal(err)
	}
	readPreview(binary)
	if preview.Text != "" || preview.Truncated || !preview.Binary {
		t.Fatal(preview)
	}
	renamed := filepath.Join(dir, "renamed file")
	call("rename", path, renamed, nil)
	call("remove", renamed, "", nil)
	call("rmdir", dir, "", nil)
	if _, err := os.Stat(dir); !os.IsNotExist(err) {
		t.Fatalf("directory survived remove: %v", err)
	}
	client.Close()
	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(time.Second):
		t.Fatal("worker quit with owned SFTP sessions still open")
	}
}
