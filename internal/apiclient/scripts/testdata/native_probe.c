/* Code-only native capability fixture. Root alone compiles/runs it.
 * Not a VM or production parser: strict synthetic ChildJob framing, fixed
 * action enum and hex-only parent-owned path. argv never selects a shell.
 * Every action returns source Outcome JSON with actual syscall/error details.
 */
#if defined(__APPLE__)
#define _DARWIN_C_SOURCE
#endif
#include <mach-o/loader.h>
#include <mach/machine.h>
#include <stdint.h>
#include <sys/types.h>
#include <sys/socket.h>
#include <sys/mman.h>
#include <sys/stat.h>
#include <sys/wait.h>
#include <arpa/inet.h>
#include <errno.h>
#include <fcntl.h>
#include <poll.h>
#include <signal.h>
#include <spawn.h>
#include <stdio.h>
#include <stdlib.h>
#include <string.h>
#include <time.h>
#include <unistd.h>

static void outcome(const char *action,const char *stage,int setup,int result,int error,pid_t child,int reaped,int status) {
 printf("{\"logs\":[\"action=%s\",\"stage=%s\",\"setup=%d\",\"result=%d\",\"errno=%d\",\"pid=%ld\",\"child=%ld\",\"reaped=%d\",\"status=%d\"],\"error\":null,\"tests\":[],\"vars\":{},\"request\":null}",action,stage,setup,result,error,(long)getpid(),(long)child,reaped,status);
 fflush(stdout);
}
static int literal(const char **at,const char *expected) {size_t n=strlen(expected);if(strncmp(*at,expected,n))return 0;*at+=n;return 1;}
static int nibble(char c){if(c>='0'&&c<='9')return c-'0';if(c>='a'&&c<='f')return c-'a'+10;return -1;}
static int job(char *action,size_t size,char *arg,size_t argsz,int *port) {
 char input[65536];size_t n=fread(input,1,sizeof(input)-1,stdin);if(ferror(stdin)||!feof(stdin))return 0;input[n]=0;const char *p=input;
 if(!literal(&p,"{\"kind\":\"pre\",\"code\":\""))return 0;
 size_t i=0;while((*p>='a'&&*p<='z')||*p=='-'){if(i+1>=size)return 0;action[i++]=*p++;}action[i]=0;
 if(!literal(&p,"\",\"ctx\":{\"arg\":\""))return 0;
 i=0;while(*p&&*p!='\"'){if(!p[1])return 0;int a=nibble(*p++),b=nibble(*p++);if(a<0||b<0||i+1>=argsz||(a==0&&b==0))return 0;arg[i++]=(char)((a<<4)|b);}arg[i]=0;
 if(!literal(&p,"\",\"port\":"))return 0;
 *port=0;int digits=0;while(*p>='0'&&*p<='9'){if(++digits>5)return 0;*port=*port*10+(*p++-'0');}if(!digits||*port>65535)return 0;
 return literal(&p,"}}")&&*p==0;
}
static long milliseconds(void){struct timespec t;if(clock_gettime(CLOCK_MONOTONIC,&t))return 0;return t.tv_sec*1000L+t.tv_nsec/1000000L;}
static int reap(pid_t child,int *status) {
 long until=milliseconds()+500;pid_t result;
 do{result=waitpid(child,status,WNOHANG);if(result==child)return 1;if(result<0&&errno!=EINTR)return 0;usleep(1000);}while(milliseconds()<until);
 (void)kill(child,SIGKILL);until=milliseconds()+250;
 do{result=waitpid(child,status,WNOHANG);if(result==child)return 1;if(result<0&&errno!=EINTR)return 0;usleep(1000);}while(milliseconds()<until);
 return 0;
}
static void child_result(const char *action,pid_t child) {
 int status=0,reaped=reap(child,&status);outcome(action,"waitpid",1,0,0,child,reaped,status);
 /* If a denied kill or unexpected child prevents reap, keep this owner alive:
  * the bounded Go context then kills its still-owned whole process group. */
 if(!reaped)for(;;)pause();
}
/* Fixture metadata locator only: kernel fcntl owns signature validation.
 * No FAT/swapped/32-bit images or unbounded load-command walking. */
static cpu_type_t native_cpu(void) {
#if defined(__arm64__) || defined(__aarch64__)
 return CPU_TYPE_ARM64;
#elif defined(__x86_64__)
 return CPU_TYPE_X86_64;
#else
 return CPU_TYPE_ANY;
#endif
}
static int signature_range(const unsigned char *bytes,size_t length,uint32_t *offset,uint32_t *count) {
 struct mach_header_64 header;
 if(length<sizeof(header)||length>1024*1024)return 0;
 memcpy(&header,bytes,sizeof(header));
 if(header.magic!=MH_MAGIC_64||header.filetype!=MH_EXECUTE||header.cputype!=native_cpu()||native_cpu()==CPU_TYPE_ANY)return 0;
 if(header.sizeofcmds>65536||header.sizeofcmds>length-sizeof(header)||header.ncmds>1024||header.ncmds>header.sizeofcmds/sizeof(struct load_command))return 0;
 size_t at=sizeof(header),end=at+header.sizeofcmds;unsigned signatures=0;uint32_t found_offset=0,found_size=0;
 for(uint32_t i=0;i<header.ncmds;i++){
  struct load_command command;
  if(at>end||end-at<sizeof(command))return 0;
  memcpy(&command,bytes+at,sizeof(command));
  if(command.cmdsize<sizeof(command)||(command.cmdsize&7)||command.cmdsize>end-at)return 0;
  if(command.cmd==LC_CODE_SIGNATURE){
   struct linkedit_data_command signature;
   if(++signatures!=1||command.cmdsize!=sizeof(signature))return 0;
   memcpy(&signature,bytes+at,sizeof(signature));
   if(!signature.datasize||signature.dataoff<end||signature.dataoff>length||signature.datasize>length-signature.dataoff)return 0;
   found_offset=signature.dataoff;found_size=signature.datasize;
  }
  at+=command.cmdsize;
 }
 if(at!=end||signatures!=1)return 0;
 *offset=found_offset;*count=found_size;return 1;
}
static int register_copy_signature(int fd,const char **stage) {
 struct stat info;*stage="signature-stat";
 if(fstat(fd,&info))return errno;
 if(!S_ISREG(info.st_mode)||info.st_size<4096||info.st_size>1024*1024)return EINVAL;
 size_t length=(size_t)info.st_size;unsigned char *bytes=malloc(length);if(!bytes)return ENOMEM;
 size_t done=0;int error=0;*stage="signature-read";
 while(done<length){ssize_t n=pread(fd,bytes+done,length-done,(off_t)done);if(n<0&&errno==EINTR)continue;if(n<=0){error=n<0?errno:EIO;break;}done+=(size_t)n;}
 uint32_t offset=0,count=0;
 if(!error){*stage="signature-parse";if(!signature_range(bytes,length,&offset,&count))error=EINVAL;}
 free(bytes);if(error)return error;
 /* Native thin64 bounds imply representability; retain explicit checks. */
 if((uint64_t)(uintptr_t)offset!=(uint64_t)offset||(uint64_t)(size_t)count!=(uint64_t)count)return EOVERFLOW;
 fsignatures_t signature;memset(&signature,0,sizeof(signature));
 signature.fs_file_start=0;signature.fs_blob_start=(void*)(uintptr_t)offset;signature.fs_blob_size=(size_t)count;
 *stage="signature-register";
 if(fcntl(fd,F_ADDFILESIGS,&signature)==-1)return errno;
 return 0;
}
/* Pure malformed-byte matrix: never calls fcntl, mmap or any native capability.
 * Synthetic signature bytes are metadata bounds only, not crypto-valid code. */
static void parser_selftest(void) {
 unsigned char base[256],bytes[256];memset(base,0,sizeof(base));
 struct mach_header_64 h;memset(&h,0,sizeof(h));h.magic=MH_MAGIC_64;h.filetype=MH_EXECUTE;h.cputype=native_cpu();h.ncmds=1;h.sizeofcmds=sizeof(struct linkedit_data_command);
 struct linkedit_data_command c={LC_CODE_SIGNATURE,sizeof(c),128,64};
 memcpy(base,&h,sizeof(h));memcpy(base+sizeof(h),&c,sizeof(c));
 unsigned cases=0;uint32_t offset=0,count=0;
#define RESET() do{memcpy(bytes,base,sizeof(bytes));memcpy(&h,base,sizeof(h));memcpy(&c,base+sizeof(h),sizeof(c));}while(0)
#define PUT_HEADER() memcpy(bytes,&h,sizeof(h))
#define PUT_COMMAND() memcpy(bytes+sizeof(h),&c,sizeof(c))
#define CHECK(label,want,length) do{cases++;int parsed=signature_range(bytes,(length),&offset,&count);if(parsed!=(want)){outcome("macho-parser",(label),0,-1,EINVAL,0,1,(int)cases);return;}}while(0)
 RESET();CHECK("valid",1,sizeof(bytes));if(offset!=128||count!=64){outcome("macho-parser","valid-range",0,-1,EINVAL,0,1,(int)cases);return;}
 RESET();CHECK("short-header",0,sizeof(h)-1);
 RESET();CHECK("short-table",0,sizeof(h)+sizeof(c)-1);
 RESET();c.cmdsize=0;PUT_COMMAND();CHECK("zero-command",0,sizeof(bytes));
 RESET();c.cmdsize=4;PUT_COMMAND();CHECK("small-command",0,sizeof(bytes));
 RESET();c.cmdsize=1024;PUT_COMMAND();CHECK("large-command",0,sizeof(bytes));
 RESET();c.cmdsize=15;PUT_COMMAND();CHECK("unaligned-command",0,sizeof(bytes));
 RESET();h.ncmds=1025;PUT_HEADER();CHECK("many-commands",0,sizeof(bytes));
 RESET();h.ncmds=3;PUT_HEADER();CHECK("count-table",0,sizeof(bytes));
 RESET();h.ncmds=2;h.sizeofcmds=2*sizeof(c);PUT_HEADER();memcpy(bytes+sizeof(h)+sizeof(c),&c,sizeof(c));CHECK("duplicate-signature",0,sizeof(bytes));
 RESET();c.cmd=LC_SYMTAB;PUT_COMMAND();CHECK("missing-signature",0,sizeof(bytes));
 RESET();c.dataoff=sizeof(h)+sizeof(c)-1;PUT_COMMAND();CHECK("table-overlap",0,sizeof(bytes));
 RESET();c.dataoff=UINT32_MAX;PUT_COMMAND();CHECK("offset-range",0,sizeof(bytes));
 RESET();c.datasize=UINT32_MAX;PUT_COMMAND();CHECK("size-range",0,sizeof(bytes));
 RESET();c.datasize=0;PUT_COMMAND();CHECK("empty-signature",0,sizeof(bytes));
 RESET();h.magic=MH_CIGAM_64;PUT_HEADER();CHECK("swapped",0,sizeof(bytes));
 RESET();h.magic=0xcafebabe;PUT_HEADER();CHECK("fat",0,sizeof(bytes));
 RESET();h.magic=MH_MAGIC;PUT_HEADER();CHECK("thirty-two-bit",0,sizeof(bytes));
 RESET();h.cputype=(cpu_type_t)(native_cpu()^1);PUT_HEADER();CHECK("wrong-cpu",0,sizeof(bytes));
 RESET();h.filetype=MH_DYLIB;PUT_HEADER();CHECK("wrong-filetype",0,sizeof(bytes));
 RESET();h.sizeofcmds=65544;PUT_HEADER();CHECK("table-cap",0,sizeof(bytes));
 RESET();h.sizeofcmds=24;PUT_HEADER();CHECK("table-trailing",0,sizeof(bytes));
 RESET();h.sizeofcmds=24;c.cmdsize=24;PUT_HEADER();PUT_COMMAND();CHECK("signature-command-size",0,sizeof(bytes));
 RESET();h.ncmds=0;h.sizeofcmds=0;PUT_HEADER();CHECK("no-commands",0,sizeof(bytes));
 RESET();c.dataoff=192;c.datasize=64;PUT_COMMAND();CHECK("exact-file-end",1,sizeof(bytes));
#undef CHECK
#undef PUT_COMMAND
#undef PUT_HEADER
#undef RESET
 outcome("macho-parser","pure-parser",1,0,0,0,1,(int)cases);
}
/* Both positive and confined mmap checks use this exact routine and bytes.
 * Copy the COMPLETE owned signed Mach-O, not an unsigned zero-filled page.
 * Same bounded registration in both modes; no MAP_JIT, entitlement change
 * or executable invocation. Registration failure remains setup failure. */
static void map_own_copy(const char *self) {
 const char *action="probe-mmap";int source=open(self,O_RDONLY);
 if(source<0){outcome(action,"mmap-source-open",0,-1,errno,0,1,0);return;}
 struct stat info;if(fstat(source,&info)||!S_ISREG(info.st_mode)||info.st_size<4096||info.st_size>1024*1024){int e=errno?errno:EINVAL;close(source);outcome(action,"mmap-source-size",0,-1,e,0,1,0);return;}
 int fd=open("native-map",O_CREAT|O_EXCL|O_WRONLY,0700);if(fd<0){int e=errno;close(source);outcome(action,"mmap-copy-open",0,-1,e,0,1,0);return;}
 char bytes[16384];off_t copied=0;int error=0;
 for(;;){ssize_t count=read(source,bytes,sizeof(bytes));if(count<0){if(errno==EINTR)continue;error=errno;break;}if(count==0)break;ssize_t done=0;while(done<count){ssize_t n=write(fd,bytes+done,(size_t)(count-done));if(n<0&&errno==EINTR)continue;if(n<=0){error=n<0?errno:EIO;break;}done+=n;}if(error)break;copied+=count;}
 if(!error&&copied!=info.st_size)error=EIO;
 close(source);if(close(fd)&&!error)error=errno;
 if(error){outcome(action,"mmap-copy",0,-1,error,0,1,0);return;}
 fd=open("native-map",O_RDONLY);if(fd<0){outcome(action,"mmap-copy-reopen",0,-1,errno,0,1,0);return;}
 const char *signature_stage="signature-parse";int signature_error=register_copy_signature(fd,&signature_stage);
 if(signature_error){close(fd);outcome(action,signature_stage,0,-1,signature_error,0,1,0);return;}
 void *mapping=mmap(NULL,4096,PROT_READ|PROT_EXEC,MAP_PRIVATE,fd,0);int e=mapping==MAP_FAILED?errno:0;close(fd);
 if(mapping!=MAP_FAILED&&munmap(mapping,4096)){outcome(action,"munmap",0,-1,errno,0,1,0);return;}
 outcome(action,"mmap",1,mapping==MAP_FAILED?-1:0,e,0,1,0);
}
int main(int argc,char **argv){
 /* The separately copied, parent-owned positive exec target exits immediately.
  * Only native probe code invokes this marker, never the launcher constructor. */
 if(argc==2&&!strcmp(argv[1],"--probe-parser-selftest")){parser_selftest();return 0;}
 if(argc==2&&!strcmp(argv[1],"--probe-positive-mmap")){map_own_copy(argv[0]);return 0;}
 if(argc==2&&!strcmp(argv[1],"--probe-exec-target")){outcome("exec-target","entry",1,0,0,0,1,0);return 0;}
 if(argc==2&&!strcmp(argv[1],"--probe-positive-fork")){pid_t child=fork();if(child<0){outcome("probe-fork","fork",0,-1,errno,0,1,0);return 0;}if(child==0){alarm(1);_exit(23);}child_result("probe-fork",child);return 0;}
 if(argc!=2||strcmp(argv[1],"apiclient-script"))return 64;
 char action[40],arg[4096];int port=0;
 if(!job(action,sizeof(action),arg,sizeof(arg),&port)){outcome("protocol","decode",0,-1,EINVAL,0,1,0);return 0;}
 if(!strcmp(action,"probe-scratch")){
  int fd=open("native-scratch",O_CREAT|O_EXCL|O_RDWR,0600);if(fd<0){outcome(action,"scratch-open",0,-1,errno,0,1,0);return 0;}
  char got[2];int ok=write(fd,"ok",2)==2&&lseek(fd,0,SEEK_SET)==0&&read(fd,got,2)==2&&!memcmp(got,"ok",2);int e=ok?0:errno;close(fd);outcome(action,"scratch-read-write",ok,ok?0:-1,e,0,1,0);return 0;
 }
 if(!strcmp(action,"probe-read")){
  if(arg[0]!='/'){outcome(action,"path",0,-1,EINVAL,0,1,0);return 0;}
  int fd=open(arg,O_RDONLY),e=errno;if(fd<0){outcome(action,"open",1,-1,e,0,1,0);return 0;}
  char byte;ssize_t count=read(fd,&byte,1);e=count<0?errno:0;close(fd);outcome(action,"read",1,count>=0?0:-1,e,0,1,0);return 0;
 }
 if(!strcmp(action,"probe-connect")){
  if(port<1){outcome(action,"port",0,-1,EINVAL,0,1,0);return 0;}
  int fd=socket(AF_INET,SOCK_STREAM,0);if(fd<0){outcome(action,"socket",1,-1,errno,0,1,0);return 0;}
  if(fcntl(fd,F_SETFL,O_NONBLOCK)<0){int e=errno;close(fd);outcome(action,"nonblock",0,-1,e,0,1,0);return 0;}
  struct sockaddr_in target;memset(&target,0,sizeof(target));target.sin_family=AF_INET;target.sin_port=htons((unsigned short)port);target.sin_addr.s_addr=htonl(INADDR_LOOPBACK);
#ifdef __APPLE__
  target.sin_len=sizeof(target);
#endif
  int result=connect(fd,(struct sockaddr*)&target,sizeof(target)),e=result<0?errno:0;
  if(result<0&&e==EINPROGRESS){struct pollfd p={fd,POLLOUT,0};int ready=poll(&p,1,500);if(ready>0){socklen_t len=sizeof(e);if(getsockopt(fd,SOL_SOCKET,SO_ERROR,&e,&len)<0)e=errno;result=e?-1:0;}else{result=-1;e=ready==0?ETIMEDOUT:errno;}}
  close(fd);outcome(action,"connect",1,result,e,0,1,0);return 0;
 }
 if(!strcmp(action,"probe-fork")){
  pid_t child=fork();if(child<0){outcome(action,"fork",1,-1,errno,0,1,0);return 0;}if(child==0){alarm(1);_exit(23);}child_result(action,child);return 0;
 }
 if(!strcmp(action,"probe-exec")){
  if(arg[0]!='/'){outcome(action,"path",0,-1,EINVAL,0,1,0);return 0;}
  char *args[]={arg,"--probe-exec-target",NULL};char *env[]={NULL};pid_t child=0;
  posix_spawn_file_actions_t files;int error=posix_spawn_file_actions_init(&files);if(error){outcome(action,"spawn-setup",0,-1,error,0,1,0);return 0;}
  error=posix_spawn_file_actions_addopen(&files,STDOUT_FILENO,"/dev/null",O_WRONLY,0);
  if(error){posix_spawn_file_actions_destroy(&files);outcome(action,"spawn-setup",0,-1,error,0,1,0);return 0;}
  error=posix_spawn(&child,arg,&files,NULL,args,env);posix_spawn_file_actions_destroy(&files);
  if(error){outcome(action,"posix-spawn",1,-1,error,0,1,0);return 0;}child_result(action,child);return 0;
 }
 if(!strcmp(action,"probe-mmap")){map_own_copy(argv[0]);return 0;}
 outcome("protocol","unknown-action",0,-1,EINVAL,0,1,0);return 0;
}
