//go:build darwin && cgo && !usage_sampler_fixture

package sampler

/*
#include <mach/mach.h>
#include <mach/mach_time.h>
#include <mach/processor_info.h>
#include <sys/sysctl.h>
#include <sys/proc_info.h>
#include <libproc.h>
#include <unistd.h>
#include <stdlib.h>
#include <stdint.h>

typedef struct {int32_t user, system, idle, nice;} otto_usage_cpu;
static int otto_usage_cpus(otto_usage_cpu **out, unsigned *length){
 mach_port_t host=mach_host_self();natural_t n=0;processor_info_array_t info=NULL;mach_msg_type_number_t count=0;
 kern_return_t result=host_processor_info(host,PROCESSOR_CPU_LOAD_INFO,&n,&info,&count);
 mach_port_deallocate(mach_task_self(),host);
 if(result!=KERN_SUCCESS)return -1;
 otto_usage_cpu *rows=calloc(n,sizeof(otto_usage_cpu));
 if(!rows){vm_deallocate(mach_task_self(),(vm_address_t)info,count*sizeof(integer_t));return -1;}
 for(unsigned i=0;i<n;i++){rows[i].user=info[i*CPU_STATE_MAX+CPU_STATE_USER];rows[i].system=info[i*CPU_STATE_MAX+CPU_STATE_SYSTEM];rows[i].idle=info[i*CPU_STATE_MAX+CPU_STATE_IDLE];rows[i].nice=info[i*CPU_STATE_MAX+CPU_STATE_NICE];}
 vm_deallocate(mach_task_self(),(vm_address_t)info,count*sizeof(integer_t));*out=rows;*length=n;return 0;
}
typedef struct{uint64_t total,page;uint32_t internal,purgeable,wired,compressed;} otto_usage_memory;
static int otto_usage_mem(otto_usage_memory *out){
 size_t size=sizeof(out->total);sysctlbyname("hw.memsize",&out->total,&size,NULL,0);out->page=(uint64_t)sysconf(_SC_PAGESIZE);
 vm_statistics64_data_t stat={0};mach_msg_type_number_t count=HOST_VM_INFO64_COUNT;mach_port_t host=mach_host_self();kern_return_t result=host_statistics64(host,HOST_VM_INFO64,(host_info64_t)&stat,&count);mach_port_deallocate(mach_task_self(),host);
 if(result!=KERN_SUCCESS)return -1;out->internal=stat.internal_page_count;out->purgeable=stat.purgeable_count;out->wired=stat.wire_count;out->compressed=stat.compressor_page_count;return 0;
}
typedef struct{uint64_t rss,user,system,thread_user,thread_system,absolute;} otto_usage_process;
static int otto_usage_proc_for(uint32_t pid,otto_usage_process *out){
 struct proc_taskinfo task={0};int size=proc_pidinfo((int)pid,PROC_PIDTASKINFO,0,&task,sizeof(task));out->rss=task.pti_resident_size;out->user=task.pti_total_user;out->system=task.pti_total_system;
 struct proc_threadinfo thread={0};proc_pidinfo((int)pid,PROC_PIDTHREADINFO,0,&thread,sizeof(thread));out->thread_user=thread.pth_user_time;out->thread_system=thread.pth_system_time;out->absolute=mach_absolute_time();
 return size==(int)sizeof(task);
}
// Legacy own-PID path intentionally keeps its original result handling.
static void otto_usage_proc(otto_usage_process *out){(void)otto_usage_proc_for((uint32_t)getpid(),out);}
static int otto_usage_coalition(uint32_t pid,uint64_t *id){
 uint64_t info[5]={0};int size=proc_pidinfo((int)pid,20,0,info,sizeof(info));
 if(size!=(int)sizeof(info)||info[0]==0)return 0;*id=info[0];return 1;
}
static double otto_usage_load(){double values[3]={0};getloadavg(values,3);return values[0];}
static void otto_usage_clock(uint32_t *numer,uint32_t *denom,double *ticks){mach_timebase_info_data_t info={0};if(mach_timebase_info(&info)!=KERN_SUCCESS){info.numer=1;info.denom=1;}*numer=info.numer;*denom=info.denom;*ticks=(double)sysconf(_SC_CLK_TCK);}
*/
import "C"
import (
	"errors"
	"os"
	"otto/internal/processidentity"
	"unicode/utf8"
	"unsafe"
)

type nativeReader struct{}

// New creates a real local Mach/libproc sampler. Snapshot collection occurs
// during sampling, except the source process-clock baseline captured at creation.
func New() (*Sampler, error) { return NewWithReader(nativeReader{}, Options{}) }
func (nativeReader) CPUs() ([]CPUTicks, error) {
	var data *C.otto_usage_cpu
	var count C.uint
	if C.otto_usage_cpus(&data, &count) != 0 {
		return nil, errors.New("host_processor_info failed")
	}
	defer C.free(unsafe.Pointer(data))
	raw := unsafe.Slice(data, int(count))
	out := make([]CPUTicks, len(raw))
	for i, c := range raw {
		out[i] = CPUTicks{int32(c.user), int32(c.system), int32(c.idle), int32(c.nice)}
	}
	return out, nil
}
func (r nativeReader) Clock() (Clock, error) {
	cpus, err := r.CPUs()
	if err != nil {
		return Clock{}, err
	}
	var n, d C.uint32_t
	var ticks C.double
	C.otto_usage_clock(&n, &d, &ticks)
	return Clock{float64(ticks), uint32(n), uint32(d), cpus}, nil
}
func (nativeReader) Memory() (Memory, error) {
	var value C.otto_usage_memory
	if C.otto_usage_mem(&value) != 0 {
		return Memory{}, errors.New("host_statistics64 failed")
	}
	return Memory{uint64(value.total), uint64(value.page), uint32(value.internal), uint32(value.purgeable), uint32(value.wired), uint32(value.compressed)}, nil
}
func (nativeReader) Process() (Process, error) {
	var value C.otto_usage_process
	C.otto_usage_proc(&value)
	return Process{true, uint64(value.rss), uint64(value.user), uint64(value.system), uint64(value.thread_user), uint64(value.thread_system), uint64(value.absolute)}, nil
}

// ProcessForPID exposes raw source counters only after a full native task read.
// Caller rechecks exact birth/UID/exe around this operation.
func (nativeReader) ProcessForPID(pid processidentity.PID) (Process, error) {
	var value C.otto_usage_process
	if C.otto_usage_proc_for(C.uint32_t(pid), &value) == 0 {
		return Process{}, nil
	}
	return Process{true, uint64(value.rss), uint64(value.user), uint64(value.system), uint64(value.thread_user), uint64(value.thread_system), uint64(value.absolute)}, nil
}
func (nativeReader) Coalition(pid processidentity.PID) (uint64, bool, error) {
	var id C.uint64_t
	if C.otto_usage_coalition(C.uint32_t(pid), &id) == 0 {
		return 0, false, nil
	}
	return uint64(id), true, nil
}
func (nativeReader) LoadAverage() (float64, error) { return float64(C.otto_usage_load()), nil }
func (nativeReader) Hostname() (string, error) {
	host, err := os.Hostname()
	if err == nil && !utf8.ValidString(host) {
		err = errors.New("invalid hostname UTF-8")
	}
	return host, err
}
