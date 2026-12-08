//go:build !darwin || !cgo

package secrets

type unsupportedBackend struct{}

func NewNativeBackend() Backend                                     { return unsupportedBackend{} }
func (unsupportedBackend) Get(string, string) (string, bool, error) { return "", false, ErrUnsupported }
func (unsupportedBackend) Add(string, string, string) (bool, error) { return false, ErrUnsupported }
func (unsupportedBackend) Set(string, string, string) error         { return ErrUnsupported }
func (unsupportedBackend) Delete(string, string) error              { return ErrUnsupported }
