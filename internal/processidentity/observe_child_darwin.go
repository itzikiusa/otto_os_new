//go:build darwin && cgo

package processidentity

/*
#include <sys/types.h>
#include <sys/wait.h>
#include <signal.h>
#include <errno.h>
#include <string.h>
static int otto_observe_owned_child(int pid, int *exited) {
 siginfo_t info; int result;
 do { memset(&info,0,sizeof(info)); result=waitid(P_PID,(id_t)pid,&info,WEXITED|WNOWAIT|WNOHANG); } while(result<0 && errno==EINTR);
 if(result<0)return errno;
 if(info.si_pid!=0 && info.si_pid!=pid)return ECHILD;
 *exited=info.si_pid==pid;
 return 0;
}
*/
import "C"
import "syscall"

// ObserveChildUnreaped is only for an original child owned by this process.
// A nil error proves the scoped child is still unreaped at observation time;
// false means running, true means exited. It never consumes the wait status.
// Caller retains sole-Wait authority and must fence signals before reaping.
func ObserveChildUnreaped(pid PID) (bool, error) {
	if pid == 0 {
		return false, syscall.EINVAL
	}
	var exited C.int
	if code := C.otto_observe_owned_child(C.int(pid), &exited); code != 0 {
		return false, syscall.Errno(code)
	}
	return exited != 0, nil
}
