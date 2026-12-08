/* Private Darwin fixture only. Root compiles/signs/runs. No user process,
 * raw environment/argv/path output, network, fork or production VM interface. */
#define _DARWIN_C_SOURCE
#include <sys/types.h>
#include <sys/sysctl.h>
#include <sys/proc_info.h>
#include <libproc.h>
#include <stdint.h>
#include <stdio.h>
#include <stdlib.h>
#include <string.h>
#include <unistd.h>
#include <fcntl.h>
#include <errno.h>
#include <limits.h>
#include <time.h>

#define ARGS_CAP (1024u*1024u)
#define FD_CAP 4096u
struct probe_job { char action[32],arg[4096],marker[256]; int pid;uint64_t dev,ino; };
static int lit(const char **p,const char *s){size_t n=strlen(s);if(strncmp(*p,s,n))return 0;*p+=n;return 1;}
static int digit(char c){if(c>='0'&&c<='9')return c-'0';if(c>='a'&&c<='f')return c-'a'+10;return -1;}
static int hex(const char **p,char *out,size_t cap){size_t n=0;while(**p && **p!='"'){if(!(*p)[1])return 0;int a=digit(*(*p)++),b=digit(*(*p)++);if(a<0||b<0||n+1>=cap||(a==0&&b==0))return 0;out[n++]=(char)((a<<4)|b);}out[n]=0;return 1;}
static int number(const char **p,uint64_t *value){uint64_t n=0;unsigned count=0;while(**p>='0'&&**p<='9'){unsigned d=(unsigned)(*(*p)++-'0');if(++count>20||n>(UINT64_MAX-d)/10)return 0;n=n*10+d;}if(!count)return 0;*value=n;return 1;}
static int parse_job(const char *raw,struct probe_job *j){
 const char *p=raw;memset(j,0,sizeof(*j));
 if(!lit(&p,"{\"kind\":\"pre\",\"code\":\""))return 0;
 size_t n=0;while(*p>='a'&&*p<='z'){if(n+1>=sizeof(j->action))return 0;j->action[n++]=*p++;}
 if(!lit(&p,"\",\"ctx\":{\"pid\":"))return 0;uint64_t pid=0;
 if(!number(&p,&pid)||pid>INT_MAX||!lit(&p,",\"arg\":\"")||!hex(&p,j->arg,sizeof(j->arg))||!lit(&p,"\",\"marker\":\"")||!hex(&p,j->marker,sizeof(j->marker))||!lit(&p,"\",\"dev\":")||!number(&p,&j->dev)||!lit(&p,",\"ino\":")||!number(&p,&j->ino)||!lit(&p,"}}")||*p)return 0;
 j->pid=(int)pid;
 if(strcmp(j->action,"inspect")&&strcmp(j->action,"positive"))return 0;
 if(j->arg[0]!='/'||strncmp(j->marker,"OTTO_SCRIPT_TEST_MARKER=",24)||strlen(j->marker)!=56)return 0;
 for(size_t i=24;i<56;i++)if(digit(j->marker[i])<0)return 0;
 return j->dev<=UINT32_MAX&&j->ino>0&&(strcmp(j->action,"inspect")||j->pid>0);
}
static int marker_in_args(const unsigned char *raw,size_t length,const char *marker,int *found){
 *found=0;if(length<sizeof(int)||length>ARGS_CAP)return 0;int argc=0;memcpy(&argc,raw,sizeof(argc));if(argc<=0||argc>4096)return 0;
 size_t at=sizeof(int);const unsigned char *end=memchr(raw+at,0,length-at);if(!end)return 0;at=(size_t)(end-raw)+1;
 while(at<length&&raw[at]==0)at++;if(at==length)return 0;
 for(int i=0;i<argc;i++){end=memchr(raw+at,0,length-at);if(!end)return 0;at=(size_t)(end-raw)+1;if(at>=length&&i+1<argc)return 0;}
 size_t wanted=strlen(marker);unsigned entries=0;
 while(at<length&&raw[at]){if(++entries>65536)return 0;end=memchr(raw+at,0,length-at);if(!end)return 0;size_t n=(size_t)(end-(raw+at));if(n==wanted&&!memcmp(raw+at,marker,n))*found=1;at=(size_t)(end-raw)+1;}
 return at<length; /* final terminator required; truncation is not absence */
}
static void record(int pid,int setup,int image,int marker,unsigned fds,unsigned matches,int error){
 char raw[1024];snprintf(raw,sizeof(raw),"{\"pid\":%d,\"setup\":%s,\"image_match\":%s,\"env_marker\":%s,\"sentinel_fds\":%u,\"fd_count\":%u,\"errno\":%d}",pid,setup?"true":"false",image?"true":"false",marker?"true":"false",matches,fds,error);
 fputs("{\"logs\":[\"",stdout);
 for(const char *p=raw;*p;p++){if(*p=='\"'||*p=='\\')fputc('\\',stdout);fputc(*p,stdout);}
 fputs("\"],\"error\":null,\"tests\":[],\"vars\":{},\"request\":null}",stdout);fflush(stdout);
}
static int inspect(const struct probe_job *j){
 char path[PROC_PIDPATHINFO_MAXSIZE];int image=0,marker=0,error=0;unsigned fds=0,matches=0;
 if(proc_pidpath(j->pid,path,sizeof(path))<=0){error=errno?errno:EIO;goto done;}image=!strcmp(path,j->arg);
 if(!image){record(j->pid,1,0,0,0,0,0);return 0;}
 int mib[3]={CTL_KERN,KERN_PROCARGS2,j->pid};size_t length=ARGS_CAP;unsigned char *args=calloc(1,length);
 if(!args){error=ENOMEM;goto done;}
 if(sysctl(mib,3,args,&length,NULL,0)||length>=ARGS_CAP){error=errno?errno:EOVERFLOW;free(args);goto done;}
 if(!marker_in_args(args,length,j->marker,&marker)){error=EPROTO;free(args);goto done;}free(args);
 struct proc_fdinfo *list=calloc(FD_CAP+1,sizeof(*list));if(!list){error=ENOMEM;goto done;}
 int bytes=proc_pidinfo(j->pid,PROC_PIDLISTFDS,0,list,(int)((FD_CAP+1)*sizeof(*list)));
 if(bytes<=0||bytes%(int)sizeof(*list)||bytes>=(int)((FD_CAP+1)*sizeof(*list))){error=errno?errno:EOVERFLOW;free(list);goto done;}
 fds=(unsigned)bytes/(unsigned)sizeof(*list);
 for(unsigned i=0;i<fds;i++)if(list[i].proc_fdtype==PROX_FDTYPE_VNODE){
  struct vnode_fdinfo info;int n=proc_pidfdinfo(j->pid,list[i].proc_fd,PROC_PIDFDVNODEINFO,&info,sizeof(info));
  if(n!=(int)sizeof(info)){error=errno?errno:EIO;break;}
  if(info.pvi.vi_stat.vst_dev==j->dev&&info.pvi.vi_stat.vst_ino==j->ino)matches++;
 }
 free(list);
 done:record(j->pid,error==0,image,marker,fds,matches,error);return 0;
}
static int positive(const struct probe_job *j){
 int fd=open(j->arg,O_RDONLY);if(fd<0)return 21;
 int flags=fcntl(fd,F_GETFD);if(flags<0||fcntl(fd,F_SETFD,flags&~FD_CLOEXEC))return 22;
 char own[PROC_PIDPATHINFO_MAXSIZE];if(proc_pidpath(getpid(),own,sizeof(own))<=0)return 23;
 char *argv[]={own,"--owned-hold",NULL};char *env[]={(char *)j->marker,NULL};execve(own,argv,env);return 24;
}
static int selftest(void){
 const char *marker="OTTO_SCRIPT_TEST_MARKER=0123456789abcdef0123456789abcdef";
 unsigned char raw[512];memset(raw,0,sizeof(raw));int argc=1;memcpy(raw,&argc,sizeof(argc));size_t at=sizeof(argc);
 const char prefix[]="/owned\0\0probe\0";memcpy(raw+at,prefix,sizeof(prefix)-1);at+=sizeof(prefix)-1;
 memcpy(raw+at,marker,strlen(marker)+1);at+=strlen(marker)+1;raw[at++]=0;
 int found=0,count=0;
 if(!marker_in_args(raw,at,marker,&found)||!found)return 31;count++;
 if(marker_in_args(raw,sizeof(int)-1,marker,&found))return 32;count++;
 int zero=0;memcpy(raw,&zero,sizeof(zero));if(marker_in_args(raw,at,marker,&found))return 33;count++;memcpy(raw,&argc,sizeof(argc));
 int too_many=4097;memcpy(raw,&too_many,sizeof(too_many));if(marker_in_args(raw,at,marker,&found))return 34;count++;memcpy(raw,&argc,sizeof(argc));
 if(marker_in_args(raw,at-2,marker,&found))return 35;count++;
 raw[at-2]='x';if(marker_in_args(raw,at-1,marker,&found))return 36;count++;raw[at-2]=0;
 unsigned char argv_only[512];memset(argv_only,0,sizeof(argv_only));memcpy(argv_only,&argc,sizeof(argc));size_t pos=sizeof(argc);memcpy(argv_only+pos,"/owned",7);pos+=7;memcpy(argv_only+pos,marker,strlen(marker)+1);pos+=strlen(marker)+1;argv_only[pos++]=0;
 if(!marker_in_args(argv_only,pos,marker,&found)||found)return 37;count++;
 unsigned char empty[64];memset(empty,0,sizeof(empty));memcpy(empty,&argc,sizeof(argc));memcpy(empty+sizeof(argc),prefix,sizeof(prefix)-1);
 if(!marker_in_args(empty,sizeof(argc)+sizeof(prefix),marker,&found)||found)return 38;count++;
 struct {const char *raw;int accepted;} inputs[]={
  {"{\"kind\":\"pre\",\"code\":\"inspect\",\"ctx\":{\"pid\":12345,\"arg\":\"2f6f776e6564\",\"marker\":\"4f54544f5f5343524950545f544553545f4d41524b45523d3031323334353637383961626364656630313233343536373839616263646566\",\"dev\":1,\"ino\":2}}",1},
  {"{\"kind\":\"pre\",\"code\":\"invalid\",\"ctx\":{\"pid\":12345,\"arg\":\"2f6f776e6564\",\"marker\":\"4f54544f5f5343524950545f544553545f4d41524b45523d3031323334353637383961626364656630313233343536373839616263646566\",\"dev\":1,\"ino\":2}}",0},
  {"{\"kind\":\"pre\",\"code\":\"inspect\",\"ctx\":{\"pid\":12345,\"arg\":\"2f6f776e6564\",\"marker\":\"4f54544f5f5343524950545f544553545f4d41524b45523d3031323334353637383961626364656630313233343536373839616263646566\",\"dev\":1,\"ino\":2}}{}",0},
  {"{\"kind\":\"pre\",\"code\":\"inspect\",\"ctx\":{\"pid\":9999999999999999999999,\"arg\":\"2f6f776e6564\",\"marker\":\"4f54544f5f5343524950545f544553545f4d41524b45523d3031323334353637383961626364656630313233343536373839616263646566\",\"dev\":1,\"ino\":2}}",0},
  {"{\"kind\":\"pre\",\"code\":\"inspect\",\"ctx\":{\"pid\":12345,\"arg\":\"2f6f776e6564\",\"marker\":\"4f54544f5f5343524950545f544553545f4d41524b45523d3031323334353637383961626364656630313233343536373839616263646566\",\"dev\":18446744073709551616,\"ino\":2}}",0},
  {"{\"kind\":\"pre\",\"code\":\"inspect\",\"ctx\":{\"pid\":12345,\"arg\":\"2F6f776e6564\",\"marker\":\"4f54544f5f5343524950545f544553545f4d41524b45523d3031323334353637383961626364656630313233343536373839616263646566\",\"dev\":1,\"ino\":2}}",0},
  {"{\"kind\":\"pre\",\"code\":\"inspect\",\"ctx\":{\"pid\":12345,\"arg\":\"2f006f776e6564\",\"marker\":\"4f54544f5f5343524950545f544553545f4d41524b45523d3031323334353637383961626364656630313233343536373839616263646566\",\"dev\":1,\"ino\":2}}",0},
  {"{\"kind\":\"pre\",\"code\":\"inspect\",\"ctx\":{\"pid\":12345,\"arg\":\"2f6f776e6564\",\"marker\":\"4f54544f5f5343524950545f544553545f4d41524b45523d3031323334353637383961626364656630313233343536373839616263646566\",\"dev\":1,\"ino\":2}",0},
  {"{\"kind\":\"pre\",\"code\":\"inspect\",\"ctx\":{\"pid\":12345,\"arg\":\"2f6f776e6564\",\"marker\":\"4f54544f5f5343524950545f544553545f4d41524b45523d3031323334353637383961626364656630313233343536373839616263646566\",\"dev\":1,\"ino\":0}}",0},
  {"{\"kind\":\"pre\",\"code\":\"inspect\",\"ctx\":{\"pid\":0,\"arg\":\"2f6f776e6564\",\"marker\":\"4f54544f5f5343524950545f544553545f4d41524b45523d3031323334353637383961626364656630313233343536373839616263646566\",\"dev\":1,\"ino\":2}}",0},
 };
 for(size_t i=0;i<sizeof(inputs)/sizeof(inputs[0]);i++){struct probe_job j;if(parse_job(inputs[i].raw,&j)!=inputs[i].accepted)return 40+(int)i;count++;}
 printf("{\"selftests\":%d,\"failures\":0}",count);return 0;
}
int main(int argc,char **argv){
 if(argc==2&&!strcmp(argv[1],"--owned-selftest"))return selftest();
 if(argc==2&&!strcmp(argv[1],"--owned-hold")){struct timespec delay={5,0};while(nanosleep(&delay,&delay)&&errno==EINTR){};return 0;}
 if(argc!=2||strcmp(argv[1],"--owned-observe"))return 11;
 char input[16384];size_t n=fread(input,1,sizeof(input)-1,stdin);if(ferror(stdin)||!feof(stdin))return 12;input[n]=0;
 struct probe_job j;if(!parse_job(input,&j))return 13;
 return !strcmp(j.action,"inspect")?inspect(&j):positive(&j);
}
