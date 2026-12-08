//go:build otto_desktop_probe || otto_inproc_desktop

package main

import (
	"context"
	"errors"
	"io"
	"otto/internal/spa"
)

func runSelectedDevelopmentShell(context.Context, developmentOptions, spa.AssetLoader, io.Writer) error {
	return errors.New("selected prepared startup requires the normal external native runner")
}
