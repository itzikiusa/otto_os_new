//go:build darwin && cgo

package processidentity

/*
#include <sys/types.h>
#include <sys/wait.h>
#include <signal.h>
#include <errno.h>
#include <string.h>
static int otto_wait_owned_child_exit(int pid) {
 siginfo_t info; int result;
 do { memset(&info,0,sizeof(info)); result=waitid(P_PID,(id_t)pid,&info,WEXITED|WNOWAIT); } while(result<0 && errno==EINTR);
 if(result<0)return errno;
 if(info.si_pid!=pid)return ECHILD;
 return 0;
}
*/
import "C"
import "syscall"

// WaitChildExitUnreaped blocks for the original child to exit, without WNOHANG
// polling or consuming its status. Only its retained owner may later call Wait.
// Cancellation retires through that owner; it never abandons this observer.
func WaitChildExitUnreaped(pid PID) error {
	if pid == 0 || pid > 1<<31-1 {
		return syscall.EINVAL
	}
	if code := C.otto_wait_owned_child_exit(C.int(pid)); code != 0 {
		return syscall.Errno(code)
	}
	return nil
}
