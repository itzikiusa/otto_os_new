//go:build darwin && cgo && !usage_sampler_fixture

package sampler

// The same nativeReader supplies the existing Mach/libproc extraction. It does
// not call blocking Sample, alter own-PID formulas or parse another OS format.
func newNativeResourceReader() (resourceNativeReader, error) { return nativeReader{}, nil }
