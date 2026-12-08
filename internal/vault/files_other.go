//go:build !darwin && !linux

package vault

import (
	"context"
	"otto/internal/core"
)

func unsupportedFiles() error {
	return core.Error{Kind: core.Internal, Detail: "guarded Vault file operations are unsupported on this platform"}
}
func textParent(string, string) (int, string, error)             { return -1, "", unsupportedFiles() }
func closeFD(int)                                                {}
func textFileBytes(context.Context, int, string) ([]byte, error) { return nil, unsupportedFiles() }
func atomicReplaceAt(int, string, []byte) error                  { return unsupportedFiles() }
