//go:build !unix

package main

import "errors"

const sshDebugDAPProtocol = ""
const sshDebugDelveProtocol = ""

func runSSHDebugDAP() error {
	return errors.New("SSH debugger transport is unavailable")
}

func runSSHDebugDelve() error {
	return errors.New("SSH Delve launch is unavailable")
}
