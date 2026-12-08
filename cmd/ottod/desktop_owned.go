package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"otto/internal/adoption"
	"otto/internal/config"
	"otto/internal/daemon"
	"otto/internal/daemonpath"
	"otto/internal/desktop/ownedchild"
	"otto/internal/desktop/reservedendpoint"
	"otto/internal/desktopipc"
	"otto/internal/hostguard"
	"otto/internal/spa"
	"strconv"
)

// This internal argv mode accepts selectors only over the original parent's
// inherited FD3/4 pair. It does not read a ready-file/PID/environment receipt.
func runOwnedDesktopDaemon(ctx context.Context, stderr io.Writer) int {
	control, err := ownedchild.InheritedControl()
	if err != nil {
		fmt.Fprintf(stderr, "ottod owned inherited control: %v\n", err)
		return 1
	}
	err = ownedchild.Serve(ctx, control, func(owner context.Context, v ownedchild.Start, ready func(string) error) error {
		// FD5 is validated against the exact selected origin before any profile
		// mutation or service composition. FD3/4 remain the private control pair.
		listener, e := reservedendpoint.AdoptInherited("http://127.0.0.1:" + strconv.Itoa(int(v.Port)))
		if e != nil {
			return e
		}
		defer listener.Close()
		executable, e := os.Executable()
		if e != nil {
			return e
		}
		actual, e := ownedchild.CaptureArtifact(owner, executable)
		if e != nil {
			return e
		}
		selected, e := os.Stat(v.Daemon.Path)
		if e != nil {
			return e
		}
		current, e := os.Stat(executable)
		if e != nil {
			return e
		}
		if !os.SameFile(selected, current) || actual.SHA256 != v.Daemon.SHA256 {
			return errors.New("owned child executable differs from captured finished daemon")
		}
		holders, e := capturedSessionHolders(owner, executable, v.PTYHolder)
		if e != nil {
			return e
		}
		assets, e := spa.NewDirectory(v.UIAssetDir)
		if e != nil {
			return e
		}
		defer assets.Close()
		if index, ok := assets.Load("index.html"); !ok || len(index) == 0 {
			return errors.New("owned daemon requires the selected built UI index")
		}
		var admission *adoption.StartupAdmission
		if v.Adoption != nil {
			authority, err := ownedchild.StartupAuthority(owner)
			if err != nil {
				return err
			}
			admission, e = adoption.AdmitOwnedStartup(owner, authority, *v.Adoption)
		} else {
			admission, e = adoption.AdmitCommittedStartup(owner, v.DataDir, "")
		}
		if e != nil {
			return e
		}
		// The original inherited listener supplies current origin. First boot
		// retains selected origin; committed restart may use a changed port.
		if admission != nil {
			if e = admission.ValidateStartup(owner, v.DataDir, "http://"+listener.Addr().String()); e != nil {
				return e
			}
		}
		// ReadStart/bindStartupAuthority, original listener/executable, and
		// selected startup admission above validate the unmodified spawn.
		// Derive PATH only now, leaving all archived/source environment
		// snapshots and hashes unchanged; subsequent services capture this
		// process's effective environment. No selector/envelope is re-signed.
		if e = daemonpath.ApplyProcess(owner); e != nil {
			return e
		}
		bootOptions := daemon.BootOptions{
			OwnedListener:     listener,
			AdoptionAdmission: admission,
			MCPToolsBinary:    executable, StartPlugins: true, NativeTelemetry: true, SessionHolders: daemon.SessionHoldersForExecutable(executable), DesktopPeer: &daemon.DesktopPeerOptions{SocketPath: v.SocketPath, TrustedExecutable: desktopipc.Artifact{Path: v.Desktop.Path, SHA256: v.Desktop.SHA256}},
			Assets: assets.Load, UIAssetDir: v.UIAssetDir, SQLWorkerPath: v.SQLWorkerPath, HostOptions: hostguard.Options{AllowWailsNativeOrigin: true},
		}
		bootOptions.SessionHolders = holders
		server, e := daemon.NewWithOptions(config.Config{DataDir: v.DataDir, LogDir: v.LogDir, Host: "127.0.0.1", Port: uint16(v.Port)}, bootOptions)
		if e != nil {
			return e
		}
		runCtx, cancel := context.WithCancel(owner)
		defer cancel()
		result := make(chan error, 1)
		go func() { result <- server.Run(runCtx) }()
		select {
		case e = <-result:
			if e == nil {
				e = errors.New("owned daemon exited before actual listener readiness")
			}
			return e
		case <-owner.Done():
			cancel()
			return <-result
		case <-server.Ready():
		}
		if !server.DesktopPeerListenerReady() {
			cancel()
			return errors.Join(errors.New("owned daemon lacks actual bound native peer listener"), <-result)
		}
		if e = ready(server.Address()); e != nil {
			cancel()
			return errors.Join(e, <-result)
		}
		return <-result
	})
	if err != nil {
		fmt.Fprintf(stderr, "ottod owned desktop: %v\n", err)
		return 1
	}
	return 0
}
