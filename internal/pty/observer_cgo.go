//go:build (darwin || linux) && cgo

package pty

/*
#include <sys/types.h>
#include <sys/wait.h>
#include <errno.h>
#include <string.h>
#include <unistd.h>
#include <pwd.h>
#include <stdlib.h>
#include <stdint.h>
// siginfo_t stays entirely in C: Darwin and Linux layouts differ.
static int otto_wait_unreaped(int pid) {
 siginfo_t info;
 int result;
 do {
  memset(&info, 0, sizeof(info));
  result = waitid(P_PID, (id_t)pid, &info, WEXITED | WNOWAIT);
 } while (result < 0 && errno == EINTR);
 return result < 0 ? errno : 0;
}
// Reentrant lookup preserves the source real-UID passwd-shell default without
// sharing libc getpwuid's static buffer with other Go/C threads.
static char *otto_account_shell(void) {
 size_t length = 16384;
 for (;;) {
  char *buffer = malloc(length);
  if (!buffer) return NULL;
  struct passwd entry;
  struct passwd *result = NULL;
  int code = getpwuid_r(getuid(), &entry, buffer, length, &result);
  if (code == ERANGE) {
   free(buffer);
   if (length > SIZE_MAX / 2) return NULL;
   length *= 2;
   continue;
  }
  if (code != 0 || !result) { free(buffer); return NULL; }
  char *shell = entry.pw_shell ? strdup(entry.pw_shell) : NULL;
  free(buffer);
  return shell;
 }
}
*/
import "C"
import (
	"golang.org/x/sys/unix"
	"syscall"
	"unicode/utf8"
	"unsafe"
)

func runtimeSupported() error { return nil }
func waitUnreaped(pid int) error {
	if code := C.otto_wait_unreaped(C.int(pid)); code != 0 {
		return syscall.Errno(code)
	}
	return nil
}

func accountShell() string {
	raw := C.otto_account_shell()
	if raw == nil {
		return "/bin/sh"
	}
	defer C.free(unsafe.Pointer(raw))
	value := C.GoString(raw)
	if !utf8.ValidString(value) || unix.Access(value, unix.X_OK) != nil {
		return "/bin/sh"
	}
	return value
}
