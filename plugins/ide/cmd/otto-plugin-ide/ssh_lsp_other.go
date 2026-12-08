//go:build !unix

package main

import "errors"

const sshEditorLSPProtocol = ""

func runSSHEditorLSP() error {
	return errors.New("SSH LSP worker requires Unix")
}
