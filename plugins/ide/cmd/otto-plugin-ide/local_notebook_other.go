//go:build !unix

package main

import (
	"errors"
	"io"
)

const notebookProtocol = ""

func runLocalNotebook(_ []string, _ io.Reader, _ io.Writer) error {
	return errors.New("local notebook worker is unsupported on this platform")
}
