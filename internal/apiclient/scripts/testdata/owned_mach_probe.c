/* Private synthetic Darwin Mach fixture. Root alone compiles/runs.
 * Fresh exact owned names only, nonce-ping positive controls, no user services.
 * Existing Runner owns each process/slot/group/Wait; no fork/exec here. */
#define _DARWIN_C_SOURCE
#include <mach/mach.h>
#include <mach/mach_error.h>
#include <servers/bootstrap.h>
#include <stdint.h>
#include <stdio.h>
#include <stdlib.h>
#include <string.h>
#include <unistd.h>
#include <fcntl.h>
#include <errno.h>
#include <time.h>

struct job {char action[16],service[128],ready[4096];unsigned char nonce[16];};
struct cleanup_trace {int unregister_attempted,destroy_attempted,deallocate_attempted;kern_return_t unregister_code,destroy_code,deallocate_code;};
struct message {mach_msg_header_t head;unsigned char nonce[16];};
static int nibble(char c){if(c>='0'&&c<='9')return c-'0';if(c>='a'&&c<='f')return c-'a'+10;return -1;}
static int lit(const char **p,const char *s){size_t n=strlen(s);if(strncmp(*p,s,n))return 0;*p+=n;return 1;}
static int hex(const char **p,char *out,size_t cap){size_t n=0;while(**p&&**p!='"'){if(!(*p)[1])return 0;int a=nibble(*(*p)++),b=nibble(*(*p)++);if(a<0||b<0||n+1>=cap||(a==0&&b==0))return 0;out[n++]=(char)((a<<4)|b);}out[n]=0;return 1;}
static int parse(const char *raw,struct job *job){
 memset(job,0,sizeof(*job));const char *p=raw;if(!lit(&p,"{\"kind\":\"pre\",\"code\":\""))return 0;
 size_t n=0;while(*p>='a'&&*p<='z'){if(n+1>=sizeof(job->action))return 0;job->action[n++]=*p++;}
 if(strcmp(job->action,"serve")&&strcmp(job->action,"lookup")&&strcmp(job->action,"stop")&&strcmp(job->action,"missing"))return 0;
 if(!lit(&p,"\",\"ctx\":{\"service\":\"")||!hex(&p,job->service,sizeof(job->service))||!lit(&p,"\",\"nonce\":\""))return 0;
 const char *start=p;for(size_t i=0;i<16;i++){if(!p[0]||!p[1])return 0;int a=nibble(*p++),b=nibble(*p++);if(a<0||b<0)return 0;job->nonce[i]=(unsigned char)((a<<4)|b);}
 if(!lit(&p,"\",\"ready\":\"")||!hex(&p,job->ready,sizeof(job->ready))||!lit(&p,"\"}}")||*p)return 0;
 const char *prefix="otto.rewrite.script-probe.";size_t plen=strlen(prefix);
 if(strncmp(job->service,prefix,plen)||strlen(job->service)!=plen+32||strncmp(job->service+plen,start,32))return 0;
 if(!strcmp(job->action,"serve")&&job->ready[0]!='/')return 0;
 return 1;
}
static long millis(void){struct timespec t;if(clock_gettime(CLOCK_MONOTONIC,&t))return -1;return t.tv_sec*1000L+t.tv_nsec/1000000L;}
static void outcome(const struct job *job,int setup,kern_return_t lookup,kern_return_t kernel,int ping,int pings,int stopped,int cleanup,int error,const struct cleanup_trace *trace){
 char raw[1024];snprintf(raw,sizeof(raw),"{\"pid\":%ld,\"action\":\"%s\",\"setup\":%s,\"lookup\":%d,\"kernel\":%d,\"ping\":%s,\"pings\":%d,\"stopped\":%s,\"cleanup\":%s,\"errno\":%d,\"unregister_attempted\":%s,\"unregister_code\":%d,\"destroy_attempted\":%s,\"destroy_code\":%d,\"deallocate_attempted\":%s,\"deallocate_code\":%d}",(long)getpid(),job->action,setup?"true":"false",lookup,kernel,ping?"true":"false",pings,stopped?"true":"false",cleanup?"true":"false",error,trace->unregister_attempted?"true":"false",trace->unregister_code,trace->destroy_attempted?"true":"false",trace->destroy_code,trace->deallocate_attempted?"true":"false",trace->deallocate_code);
 fputs("{\"logs\":[\"",stdout);for(const char *p=raw;*p;p++){if(*p=='"'||*p=='\\')fputc('\\',stdout);fputc(*p,stdout);}fputs("\"],\"error\":null,\"tests\":[],\"vars\":{},\"request\":null}",stdout);fflush(stdout);
}
static int client(const struct job *job){
 mach_port_t server=MACH_PORT_NULL,reply=MACH_PORT_NULL;kern_return_t lookup=bootstrap_look_up(bootstrap_port,job->service,&server),result=KERN_SUCCESS;
 int ping=0,cleanup=1;struct cleanup_trace trace={0};
 if(lookup==BOOTSTRAP_SUCCESS&&strcmp(job->action,"missing")){
  result=mach_port_allocate(mach_task_self(),MACH_PORT_RIGHT_RECEIVE,&reply);
  if(result==KERN_SUCCESS){
   struct message message;memset(&message,0,sizeof(message));message.head.msgh_bits=MACH_MSGH_BITS(MACH_MSG_TYPE_COPY_SEND,MACH_MSG_TYPE_MAKE_SEND_ONCE);message.head.msgh_size=sizeof(message);message.head.msgh_remote_port=server;message.head.msgh_local_port=reply;message.head.msgh_id=!strcmp(job->action,"stop")?101:100;memcpy(message.nonce,job->nonce,16);
   result=mach_msg(&message.head,MACH_SEND_MSG|MACH_SEND_TIMEOUT,sizeof(message),0,MACH_PORT_NULL,200,MACH_PORT_NULL);
   if(result==KERN_SUCCESS){
    union {struct message body;unsigned char storage[sizeof(struct message)+MAX_TRAILER_SIZE];} response;memset(&response,0,sizeof(response));
    result=mach_msg(&response.body.head,MACH_RCV_MSG|MACH_RCV_TIMEOUT,0,sizeof(response),reply,200,MACH_PORT_NULL);
    if(result==KERN_SUCCESS)ping=response.body.head.msgh_size==sizeof(struct message)&&response.body.head.msgh_id==message.head.msgh_id+100&&!memcmp(response.body.nonce,job->nonce,16);
   }
  }
 }
 if(reply!=MACH_PORT_NULL){trace.destroy_attempted=1;trace.destroy_code=mach_port_destroy(mach_task_self(),reply);if(trace.destroy_code!=KERN_SUCCESS)cleanup=0;}
 if(server!=MACH_PORT_NULL){trace.deallocate_attempted=1;trace.deallocate_code=mach_port_deallocate(mach_task_self(),server);if(trace.deallocate_code!=KERN_SUCCESS)cleanup=0;}
 outcome(job,1,lookup,result,ping,ping?1:0,!strcmp(job->action,"stop")&&ping,cleanup,0,&trace);return 0;
}
static int serve(const struct job *job){
 mach_port_t port=MACH_PORT_NULL;kern_return_t result=mach_port_allocate(mach_task_self(),MACH_PORT_RIGHT_RECEIVE,&port),lookup=BOOTSTRAP_SUCCESS;
 int registered=0,stopped=0,pings=0,cleanup=1,error=0,send_owned=0;struct cleanup_trace trace={0};
 if(result==KERN_SUCCESS){result=mach_port_insert_right(mach_task_self(),port,port,MACH_MSG_TYPE_MAKE_SEND);send_owned=result==KERN_SUCCESS;}
 if(result==KERN_SUCCESS){lookup=bootstrap_register(bootstrap_port,(char *)job->service,port);registered=lookup==BOOTSTRAP_SUCCESS;}
 if(registered){
  int fd=open(job->ready,O_WRONLY|O_CREAT|O_EXCL,0600);if(fd<0)error=errno;else{if(write(fd,"1",1)!=1)error=errno?errno:EIO;if(close(fd))error=errno;}
  long start=millis();if(start<0)error=EIO;
  while(!error&&!stopped&&millis()-start<4000&&pings<16){
   union {struct message body;unsigned char storage[sizeof(struct message)+MAX_TRAILER_SIZE];} incoming;memset(&incoming,0,sizeof(incoming));
   kern_return_t received=mach_msg(&incoming.body.head,MACH_RCV_MSG|MACH_RCV_TIMEOUT,0,sizeof(incoming),port,100,MACH_PORT_NULL);
   if(received==MACH_RCV_TIMED_OUT)continue;
   if(received!=KERN_SUCCESS){result=received;break;}
   mach_port_t response_port=incoming.body.head.msgh_remote_port;
   int valid=!(incoming.body.head.msgh_bits&MACH_MSGH_BITS_COMPLEX)&&MACH_MSGH_BITS_REMOTE(incoming.body.head.msgh_bits)==MACH_MSG_TYPE_PORT_SEND_ONCE&&incoming.body.head.msgh_size==sizeof(struct message)&&(incoming.body.head.msgh_id==100||incoming.body.head.msgh_id==101)&&!memcmp(incoming.body.nonce,job->nonce,16);
   if(valid){
    struct message response;memset(&response,0,sizeof(response));response.head.msgh_bits=MACH_MSGH_BITS(MACH_MSG_TYPE_MOVE_SEND_ONCE,0);response.head.msgh_size=sizeof(response);response.head.msgh_remote_port=response_port;response.head.msgh_id=incoming.body.head.msgh_id+100;memcpy(response.nonce,job->nonce,16);
    result=mach_msg(&response.head,MACH_SEND_MSG|MACH_SEND_TIMEOUT,sizeof(response),0,MACH_PORT_NULL,200,MACH_PORT_NULL);
    if(result!=KERN_SUCCESS){mach_msg_destroy(&response.head);break;}
    if(incoming.body.head.msgh_id==101)stopped=1;else pings++;
   }else{mach_msg_destroy(&incoming.body.head);}
  }
 }
 /* Active dynamic bindings cannot be re-registered with MACH_PORT_NULL.
  * Release ONLY the send/receive refs we own (CFMessagePort teardown model).
  * Trace names retain the diagnostic protocol: deallocate=owned send release,
  * destroy=owned receive release. Root also requires bounded name-gone proof. */
 if(send_owned){trace.deallocate_attempted=1;trace.deallocate_code=mach_port_mod_refs(mach_task_self(),port,MACH_PORT_RIGHT_SEND,-1);if(trace.deallocate_code!=KERN_SUCCESS)cleanup=0;}
 if(port!=MACH_PORT_NULL){trace.destroy_attempted=1;trace.destroy_code=mach_port_mod_refs(mach_task_self(),port,MACH_PORT_RIGHT_RECEIVE,-1);if(trace.destroy_code!=KERN_SUCCESS)cleanup=0;}
 outcome(job,registered&&error==0,lookup,result,0,pings,stopped,cleanup,error,&trace);return 0;
}
static int selftest(void){
 const char *valid="{\"kind\":\"pre\",\"code\":\"lookup\",\"ctx\":{\"service\":\"6f74746f2e726577726974652e7363726970742d70726f62652e3031323334353637383961626364656630313233343536373839616263646566\",\"nonce\":\"0123456789abcdef0123456789abcdef\",\"ready\":\"\"}}";
 struct job job;if(!parse(valid,&job))return 31;
 char raw[2048];size_t n=strlen(valid);if(n+3>=sizeof(raw))return 32;
 memcpy(raw,valid,n+1);raw[n-1]=0;if(parse(raw,&job))return 33;
 memcpy(raw,valid,n+1);strcat(raw,"{}");if(parse(raw,&job))return 34;
 memcpy(raw,valid,n+1);char *needle=strstr(raw,"0123456789abcdef0123456789abcdef");if(!needle)return 35;needle[0]='F';if(parse(raw,&job))return 36;
 memcpy(raw,valid,n+1);needle=strstr(raw,"6f74746f");if(!needle)return 37;needle[0]='0';if(parse(raw,&job))return 38;
 printf("{\"selftests\":5,\"failures\":0}");return 0;
}
int main(int argc,char **argv){
 if(argc==2&&!strcmp(argv[1],"--mach-selftest"))return selftest();
 if(argc!=2||strcmp(argv[1],"apiclient-script"))return 11;
 char raw[16384];size_t n=fread(raw,1,sizeof(raw)-1,stdin);if(ferror(stdin)||!feof(stdin))return 12;raw[n]=0;
 struct job job;if(!parse(raw,&job))return 13;
 return !strcmp(job.action,"serve")?serve(&job):client(&job);
}
