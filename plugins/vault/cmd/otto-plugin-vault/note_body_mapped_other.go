//go:build !unix

package main

import (
	"errors"
	"os"
)

func runMappedMode(snapshot, socket *os.File) error {
	return errors.New("mapped note body stream unavailable")
}
