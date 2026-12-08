package supervisor

import (
	"context"
	"os"
	"testing"
)

func TestFinishedPTYHolderIsDeployedAndPinnedByPeerGeneration(t *testing.T) {
	f := newFixtureSupervisor(t, "holder")
	peer := peerFixture(t, f)
	path := rawJoin(f.root, "bundle/otto-pty-holder")
	body := []byte("private inert minimal holder; never executed")
	if err := os.WriteFile(path, body, 0755); err != nil {
		t.Fatal(err)
	}
	f.options.Artifacts = append(f.options.Artifacts, Artifact{Source: path, Path: "otto-pty-holder", SHA256: digest(body), Mode: 0755})
	peer.PTYHolder = PeerArtifact{Path: rawJoin(f.options.DataDir, "bin/current/otto-pty-holder"), SHA256: digest(body)}
	s := peerService(t, f, peer)
	if _, err := s.DaemonInstall(context.Background()); err != nil {
		t.Fatal(err)
	}
	actual, err := os.ReadFile(peer.PTYHolder.Path)
	if err != nil || string(actual) != string(body) {
		t.Fatal("deployed helper differs", err)
	}
	got, err := ReadPeerDeployment(rawJoin(f.options.DataDir, "bin/current/desktop-peer.json"), uint32(os.Getuid()))
	if err != nil || got != peer {
		t.Fatal("finished helper descriptor roundtrip", got, err)
	}
	if err := os.WriteFile(peer.PTYHolder.Path, []byte("changed deployed helper"), 0755); err != nil {
		t.Fatal(err)
	}
	if _, err := ReadPeerDeployment(rawJoin(f.options.DataDir, "bin/current/desktop-peer.json"), uint32(os.Getuid())); err == nil {
		t.Fatal("changed deployed helper accepted")
	}
}

func TestFinishedPTYHolderCannotBeOmittedSubstitutedOrInvented(t *testing.T) {
	for _, mode := range []string{"omitted", "wrong_hash", "wrong_path", "invented"} {
		t.Run(mode, func(t *testing.T) {
			f := newFixtureSupervisor(t, "holder")
			peer := peerFixture(t, f)
			body := []byte("private inert helper")
			path := rawJoin(f.root, "bundle/otto-pty-holder")
			if err := os.WriteFile(path, body, 0755); err != nil {
				t.Fatal(err)
			}
			if mode != "invented" {
				f.options.Artifacts = append(f.options.Artifacts, Artifact{Source: path, Path: "otto-pty-holder", SHA256: digest(body), Mode: 0755})
			}
			peer.PTYHolder = PeerArtifact{Path: rawJoin(f.options.DataDir, "bin/current/otto-pty-holder"), SHA256: digest(body)}
			switch mode {
			case "omitted":
				peer.PTYHolder = PeerArtifact{}
			case "wrong_hash":
				peer.PTYHolder.SHA256 = digest([]byte("different"))
			case "wrong_path":
				peer.PTYHolder.Path = path
			}
			o := f.options
			o.Peer = &peer
			if s, err := New(context.Background(), o); err == nil {
				_ = s.Close(context.Background())
				t.Fatal("unbound finished helper accepted", mode)
			}
		})
	}
}
