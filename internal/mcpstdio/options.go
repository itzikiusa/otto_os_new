// Package mcpstdio implements the source helper protocols over owned HTTP
// clients. It never opens daemon state or constructs application authority.
package mcpstdio

import (
	"context"
	"errors"
	"io"
	"net/http"
)

type Options struct {
	Args         []string
	LookupEnv    func(string) (string, bool)
	ReadFile     func(string) ([]byte, error)
	FallbackBase func() (string, error)
	Version      string
	HTTPClient   func(context.Context) (*http.Client, func(), error)
	Stderr       io.Writer
}

func (o Options) validate() error {
	if o.LookupEnv == nil || o.ReadFile == nil || o.FallbackBase == nil || o.HTTPClient == nil || o.Stderr == nil || o.Version == "" {
		return errors.New("MCP stdio requires explicit environment, file, fallback, version, owned HTTP factory and diagnostics")
	}
	return nil
}
