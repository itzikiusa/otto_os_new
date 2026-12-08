package ownedchild

import (
	"errors"
	"io"
	"os"
	"syscall"
)

// prepareInherited keeps configuration ahead of both Go wrappers. The private
// injection tests ordering/error ownership without touching any real descriptor.
func prepareInherited(r, w int, configure func(int) error, wrap func(int, int) (io.ReadWriteCloser, error)) (io.ReadWriteCloser, error) {
	if r < 0 || w < 0 || r == w || configure == nil || wrap == nil {
		return nil, errors.New("distinct inherited control descriptors required")
	}
	if e := configure(r); e != nil {
		return nil, e
	}
	if e := configure(w); e != nil {
		return nil, e
	}
	return wrap(r, w)
}
func adoptInherited(r, w int) (io.ReadWriteCloser, error) {
	return prepareInherited(r, w, func(fd int) error {
		// exec.ExtraFiles obtains File.Fd(), which can switch a pipe to blocking.
		// NewFile(kindNewFile) needs this flag already set to enroll it in netpoll;
		// otherwise Close cannot interrupt a blocked inherited read/write and join.
		if e := syscall.SetNonblock(fd, true); e != nil {
			return e
		}
		syscall.CloseOnExec(fd)
		return nil
	}, func(r, w int) (io.ReadWriteCloser, error) {
		return &pipeControl{r: os.NewFile(uintptr(r), "owned-config"), w: os.NewFile(uintptr(w), "owned-ready")}, nil
	})
}

// InheritedControl adopts only the exact internal ottod FD3/4 entrypoint. Error
// is propagated before profile composition; no blocking-wrapper fallback exists.
func InheritedControl() (io.ReadWriteCloser, error) {
	control, e := adoptInherited(3, 4)
	if e != nil {
		_ = syscall.Close(3)
		_ = syscall.Close(4)
	}
	if e == nil {
		pipes, ok := control.(*pipeControl)
		if !ok {
			return nil, errors.New("inherited control wrapper unavailable")
		}
		for _, file := range []*os.File{pipes.r, pipes.w} {
			info, err := file.Stat()
			if err != nil || info.Mode()&os.ModeNamedPipe == 0 {
				_ = control.Close()
				return nil, errors.New("inherited control requires original pipe descriptors")
			}
		}
		return &inheritedControl{pipeControl: pipes}, nil
	}
	return control, e
}
