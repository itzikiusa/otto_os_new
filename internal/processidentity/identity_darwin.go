//go:build darwin && cgo

package processidentity

/*
#cgo LDFLAGS: -lproc
#include <libproc.h>
#include <sys/proc_info.h>
#include <sys/proc.h>
#include <errno.h>
#include <stdlib.h>
#include <stdint.h>
#include <sys/wait.h>
#include <string.h>
static int otto_wait_unreaped(int pid){siginfo_t info;int code;do{memset(&info,0,sizeof(info));code=waitid(P_PID,(id_t)pid,&info,WEXITED|WNOWAIT);}while(code<0&&errno==EINTR);return code<0?errno:0;}
static int otto_listpids(int **out) {
 int count=proc_listallpids(NULL,0);
 if(count<0)return -1;
 count+=64;
 *out=calloc((size_t)count,sizeof(int));
 if(!*out){errno=ENOMEM;return -1;}
 int actual=proc_listallpids(*out,count*(int)sizeof(int));
 if(actual<0){free(*out);*out=NULL;return -1;}
 return actual;
}
static int otto_basic(int pid,uint32_t *uid,uint32_t *ppid,uint64_t *seconds,uint32_t *fraction,int *zombie,char *path,int cap){
 struct proc_bsdinfo info={0};
 int n=proc_pidinfo(pid,PROC_PIDTBSDINFO,0,&info,sizeof(info));
 if(n!=(int)sizeof(info))return -1;
 *uid=info.pbi_ruid;*ppid=info.pbi_ppid;*seconds=info.pbi_start_tvsec;*fraction=(uint32_t)info.pbi_start_tvusec*1000;*zombie=info.pbi_status==SZOMB;
 int length=proc_pidpath(pid,path,(uint32_t)cap);
 return length>0?length:0;
}
*/
import "C"
import (
	"context"
	"errors"
	"golang.org/x/sys/unix"
	"syscall"
	"unsafe"
)

type platformReader struct{}

func newNativeReader() (nativeReader, error) { return platformReader{}, nil }
func (r platformReader) list(ctx context.Context) ([]Basic, error) {
	var pids *C.int
	n, err := C.otto_listpids(&pids)
	if n < 0 {
		if err == nil {
			err = errors.New("native process enumeration failed")
		}
		return nil, err
	}
	defer C.free(unsafe.Pointer(pids))
	rows := make([]Basic, 0, int(n))
	for _, pid := range unsafe.Slice(pids, int(n)) {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		if pid <= 0 {
			continue
		}
		b, err := r.basic(ctx, PID(pid))
		if err != nil {
			continue
		}
		if b != nil {
			rows = append(rows, *b)
		}
	}
	return rows, nil
}
func (r platformReader) basic(ctx context.Context, pid PID) (*Basic, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	var uid, ppid, fraction C.uint32_t
	var seconds C.uint64_t
	var zombie C.int
	path := make([]byte, 4096)
	n, err := C.otto_basic(C.int(pid), &uid, &ppid, &seconds, &fraction, &zombie, (*C.char)(unsafe.Pointer(&path[0])), C.int(len(path)))
	if n < 0 {
		if errors.Is(err, syscall.ESRCH) {
			return nil, nil
		}
		if err == nil {
			err = errors.New("native process inspection unavailable")
		}
		return nil, err
	}
	u := uint32(uid)
	b := &Basic{PID: pid, PPID: PID(ppid), RealUID: &u, Birth: Birth{uint64(seconds), uint32(fraction)}, Zombie: zombie != 0}
	if n > 0 {
		for i, c := range path {
			if c == 0 {
				s := string(path[:i])
				b.Executable = &s
				break
			}
		}
	}
	return b, nil
}
func (r platformReader) args(ctx context.Context, pid PID) ([]string, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	raw, err := unix.SysctlRaw("kern.procargs2", int(pid))
	if err != nil {
		return nil, err
	}
	return parseDarwinArgs(raw)
}
func (r platformReader) signal(pid PID, s syscall.Signal) error { return syscall.Kill(int(pid), s) }

// WaitChildUnreaped is only for a child owned by this process. Observation does
// not release its PID; the sole Cmd.Wait owner reaps after fencing signals.
func WaitChildUnreaped(pid PID) error {
	if code := C.otto_wait_unreaped(C.int(pid)); code != 0 {
		return syscall.Errno(code)
	}
	return nil
}
