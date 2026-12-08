//go:build darwin && cgo && otto_installed_qualification
#import <Cocoa/Cocoa.h>
#import <WebKit/WebKit.h>
#include <stdio.h>
extern void ottoInstalledQualificationCheck(int);
extern int ottoInstalledQualificationPeerReady(void);
extern unsigned int ottoInstalledQualificationReadiness(void);

@interface OttoInstalledQualification : NSObject
@property(strong) NSWindow *window;
@property(strong) WKWebView *view;
@property NSInteger attempts;
@property NSInteger failures;
@property BOOL launched;
@property BOOL finished;
@property NSInteger authAttempts;
@property NSInteger idleSeconds;
@property BOOL idlePresented;
@end
static OttoInstalledQualification *installedQualification;
@implementation OttoInstalledQualification
-(void)check:(NSString*)name passed:(BOOL)passed {
 printf("%s %s\n",passed?"PASS":"FAIL",name.UTF8String);fflush(stdout);
 ottoInstalledQualificationCheck(passed?1:0);if(!passed)self.failures++;
}
-(void)finish {
 if(self.finished)return;self.finished=YES;
 printf("RESULT installed-qualification failures=%ld\n",(long)self.failures);fflush(stdout);
 // Exercise the real production Quit action, rather than kill the process or
 // synthesize lifecycle completion. Post-shell persistence is checked outside.
 for(NSMenuItem *top in NSApp.mainMenu.itemArray){NSMenuItem *quit=[top.submenu itemWithTitle:@"Quit Otto"];if(quit){[top.submenu performActionForItemAtIndex:[top.submenu indexOfItem:quit]];return;}}
 [self check:@"installed-real-quit-menu-present" passed:NO];[self.window performClose:nil];
}
-(void)poll {
 if(self.finished)return;
 if(self.attempts%100==0)[self diagnostic];
 if(++self.attempts>2400){[self check:@"installed-native-watchdog" passed:NO];[self finish];return;}
 NSString *expression=self.launched?@"JSON.stringify(window.__ottoInstalledQualification||null)":@"typeof __OTTO_NATIVE__==='object'&&document.readyState==='complete'";
 [self.view evaluateJavaScript:expression completionHandler:^(id value,NSError *error){@autoreleasepool{
  if(self.finished)return;
  if(!self.launched&&[value isKindOfClass:NSNumber.class]&&[value boolValue]){self.launched=YES;[self launch];return;}
  if(self.launched&&[value isKindOfClass:NSString.class]){
   NSData *data=[value dataUsingEncoding:NSUTF8StringEncoding];id result=[NSJSONSerialization JSONObjectWithData:data options:0 error:nil];
   if([result isKindOfClass:NSDictionary.class]&&[result[@"done"] boolValue]){
    if(![result[@"passed"] boolValue]){id stage=result[@"stage"];NSInteger safe=[stage isKindOfClass:NSNumber.class]?[stage integerValue]:-1;fprintf(stderr,"DIAG installed-failed-stage=%ld\n",(long)((safe>=0&&safe<=12)?safe:-1));[self check:@"installed-four-real-bridge-commands" passed:NO];[self finish];return;}
    if(ottoInstalledQualificationPeerReady()){
     for(NSString *name in result[@"checks"])[self check:name passed:YES];
     [self check:@"installed-actual-REG-peer-connected" passed:YES];
     NSString *idle=NSProcessInfo.processInfo.environment[@"OTTO_INSTALLED_IDLE_HOLD_SECONDS"];
     if(idle){
      NSScanner *scanner=[NSScanner scannerWithString:idle];NSInteger seconds=0;
      if(![scanner scanInteger:&seconds]||!scanner.isAtEnd||seconds<75||seconds>90){[self check:@"installed-idle-duration-valid" passed:NO];[self finish];return;}
      [self prepareAuthenticatedMainUI:seconds];return;
     }
     [self finish];return;
    }
   }
  }
  dispatch_after(dispatch_time(DISPATCH_TIME_NOW,50*NSEC_PER_MSEC),dispatch_get_main_queue(),^{[self poll];});
 }}];
}

-(NSString*)idleMainUIReadyExpression {return @"(()=>{const e=window.__ottoInstalledIdleAppEvidence;return !window.__ottoInstalledQualification&&document.readyState==='complete'&&location.hash==='#/agents'&&document.visibilityState==='visible'&&!!localStorage.getItem('otto_token')&&!!document.querySelector('.shell .shell-main')&&!!document.querySelector('.shell .sidebar')&&!!document.querySelector('.agents .coach-wrap')&&!document.querySelector('.login-wrap')&&!document.querySelector('.ob-wrap')&&e&&e.nativeMain&&e.me&&e.capabilities&&e.meta&&e.wsAckAlive})()";}
-(void)prepareAuthenticatedMainUI:(NSInteger)seconds {
 self.idleSeconds=seconds;self.authAttempts=0;
 // Qualification setup only: present the actual owned window once, before the
 // authenticated reload. Never refocus during readiness polling or the idle run.
 if(!self.idlePresented&&self.window&&self.view.window==self.window){
  self.idlePresented=YES;
  if(NSApp.hidden)[NSApp unhide:nil];
  [NSApp activateIgnoringOtherApps:YES];
  if(self.window.miniaturized)[self.window deminiaturize:nil];
  [self.window makeKeyAndOrderFront:nil];
  [self.window makeFirstResponder:self.view];
 }
 // Passive observations of requests made by the real freshly booted SPA.
 // No response, auth phase, DOM, receipt or PID is fabricated by the observer.
 WKUserScript *observer=[[WKUserScript alloc]initWithSource:@"(()=>{const e=window.__ottoInstalledIdleAppEvidence={nativeMain:false,me:false,capabilities:false,meta:false,wsAckAlive:false,fetchInstalled:false,wsInstalled:false,contextReady:false,contextRejected:false};let origin='';const candidates=new Map();const reconcile=()=>{if(!origin)return false;let expected;try{expected=new URL(origin)}catch{return false}for(const [socket,entry]of candidates){if(entry.ack&&socket.readyState===NativeSocket.OPEN&&socket.protocol==='otto-bearer'&&entry.host===expected.host&&entry.scheme===expected.protocol.replace(/^http/,'ws'))return true}return false};Object.defineProperty(e,'wsAckAlive',{get:reconcile,enumerable:true,configurable:false});__OTTO_NATIVE__.ready().then(()=>__OTTO_NATIVE__.context()).then(c=>{origin=c.apiOrigin;e.contextReady=true;e.nativeMain=c.label==='main'&&c.owner===null;reconcile()}).catch(()=>{e.contextRejected=true});const original=window.fetch;window.fetch=function(...args){return original.apply(this,args).then(response=>{try{const url=new URL(typeof args[0]==='string'?args[0]:args[0].url,location.href);if(url.origin===origin&&response.ok){const path=url.pathname;if(['/api/v1/auth/me','/api/v1/auth/capabilities','/api/v1/meta'].includes(path)){response.clone().json().then(body=>{if(path==='/api/v1/auth/me')e.me=body?.user?.is_root===true;if(path==='/api/v1/auth/capabilities')e.capabilities=!!body?.capabilities&&typeof body.capabilities==='object';if(path==='/api/v1/meta')e.meta=body?.needs_onboarding===false}).catch(()=>{})}}}catch{}return response})};e.fetchInstalled=true;const NativeSocket=window.WebSocket;window.WebSocket=class extends NativeSocket{constructor(...args){super(...args);let candidate=null;try{const u=new URL(String(args[0]),location.href);if(u.pathname==='/ws/events'&&(u.protocol==='ws:'||u.protocol==='wss:'))candidate={host:u.host,scheme:u.protocol,ack:false}}catch{}if(candidate){candidates.set(this,candidate);this.addEventListener('open',reconcile);this.addEventListener('message',event=>{try{const value=JSON.parse(event.data);if(this.protocol==='otto-bearer'&&value.type==='hello_ack'&&typeof value.boot_id==='string'&&typeof value.conn_id==='string'&&value.conn_id.length>0){candidate.ack=true;reconcile()}}catch{}});this.addEventListener('close',()=>{candidates.delete(this);reconcile()})}}};e.wsInstalled=true;})();void 0" injectionTime:WKUserScriptInjectionTimeAtDocumentStart forMainFrameOnly:YES];
 [self.view.configuration.userContentController addUserScript:observer];
 NSString *reload=@"(()=>{if(!localStorage.getItem('otto_token'))throw Error('actual sign-in token missing');sessionStorage.removeItem('otto_onboarding_step');location.hash='#/agents';location.reload()})();void 0";
 [self.view evaluateJavaScript:reload completionHandler:^(id value,NSError *error){@autoreleasepool{
  if(error){[self check:@"installed-idle-source-auth-reload" passed:NO];[self finish];return;}
  dispatch_after(dispatch_time(DISPATCH_TIME_NOW,100*NSEC_PER_MSEC),dispatch_get_main_queue(),^{[self pollAuthenticatedMainUI];});
 }}];
}


-(void)authSnapshot:(BOOL)ready then:(dispatch_block_t)done {
 __block BOOL completed=NO;
 void(^complete)(BOOL)=^(BOOL ok){if(completed)return;completed=YES;fprintf(stderr,"DIAG installed-idle-auth-snapshot success=%d\n",ok?1:0);fflush(stderr);done();};
 dispatch_after(dispatch_time(DISPATCH_TIME_NOW,4*NSEC_PER_SEC),dispatch_get_main_queue(),^{complete(NO);});
 NSString *root=NSProcessInfo.processInfo.environment[@"OTTO_INSTALLED_QUAL_ROOT"];
 if(root.length==0||!self.view||self.view.window!=self.window){complete(NO);return;}
 [self.view takeSnapshotWithConfiguration:nil completionHandler:^(NSImage *image,NSError *error){@autoreleasepool{
  if(completed)return;
  NSBitmapImageRep *bitmap=image?[[NSBitmapImageRep alloc]initWithData:image.TIFFRepresentation]:nil;
  NSData *data=bitmap?[bitmap representationUsingType:NSBitmapImageFileTypePNG properties:@{}]:nil;
  NSString *path=[root stringByAppendingPathComponent:ready?@"idle-auth-success.png":@"idle-auth-failure.png"];
  complete(!error&&data.length>0&&[data writeToFile:path options:NSDataWritingWithoutOverwriting error:nil]);
 }}];
}
-(void)authDiagnostic:(BOOL)final {
 NSString *script=@"(()=>{const e=window.__ottoInstalledIdleAppEvidence;return JSON.stringify({documentComplete:document.readyState==='complete',nativeObject:typeof __OTTO_NATIVE__==='object',evidence:!!e,fetchInstalled:!!e?.fetchInstalled,wsInstalled:!!e?.wsInstalled,contextReady:!!e?.contextReady,contextRejected:!!e?.contextRejected,nativeMain:!!e?.nativeMain,me:!!e?.me,capabilities:!!e?.capabilities,meta:!!e?.meta,wsAckAlive:!!e?.wsAckAlive,storedToken:!!localStorage.getItem('otto_token'),routeAgents:location.hash==='#/agents',visible:document.visibilityState==='visible',oldDocument:!!window.__ottoInstalledQualification,shell:!!document.querySelector('.shell .shell-main'),sidebar:!!document.querySelector('.shell .sidebar'),agents:!!document.querySelector('.agents'),coach:!!document.querySelector('.agents .coach-wrap'),login:!!document.querySelector('.login-wrap'),onboarding:!!document.querySelector('.ob-wrap')})})()";
 [self.view evaluateJavaScript:script completionHandler:^(id value,NSError *error){@autoreleasepool{
  NSDictionary *observed=nil;
  if([value isKindOfClass:NSString.class]){id decoded=[NSJSONSerialization JSONObjectWithData:[value dataUsingEncoding:NSUTF8StringEncoding] options:0 error:nil];if([decoded isKindOfClass:NSDictionary.class])observed=decoded;}
  NSMutableDictionary *safe=[NSMutableDictionary dictionaryWithDictionary:@{@"evalError":@(error!=nil),@"reg":@(ottoInstalledQualificationPeerReady()!=0),@"windowVisible":@(self.window!=nil&&self.window.visible),@"miniaturized":@(self.window!=nil&&self.window.miniaturized),@"occluded":@(self.window!=nil&&(self.window.occlusionState&NSWindowOcclusionStateVisible)==0),@"appActive":@(NSApp.active)}];
  NSArray *keys=@[@"documentComplete",@"nativeObject",@"evidence",@"fetchInstalled",@"wsInstalled",@"contextReady",@"contextRejected",@"nativeMain",@"me",@"capabilities",@"meta",@"wsAckAlive",@"storedToken",@"routeAgents",@"visible",@"oldDocument",@"shell",@"sidebar",@"agents",@"coach",@"login",@"onboarding"];
  for(NSString *key in keys){id bit=observed[key];safe[key]=@([bit isKindOfClass:NSNumber.class]&&[bit boolValue]);}
  NSData *data=[NSJSONSerialization dataWithJSONObject:safe options:NSJSONWritingSortedKeys error:nil];NSString *text=[[NSString alloc]initWithData:data encoding:NSUTF8StringEncoding];
  fprintf(stderr,"DIAG installed-idle-auth phase=%s attempts=%ld flags=%u booleans=%s\n",final?"final":"initial",(long)self.authAttempts,ottoInstalledQualificationReadiness(),text.UTF8String);fflush(stderr);
 }}];
}
-(void)pollAuthenticatedMainUI {
 if(self.finished)return;
 if(self.authAttempts%100==0)[self authDiagnostic:NO];
 if(++self.authAttempts>600){[self check:@"installed-idle-spa-real-authenticated-main-ui" passed:NO];[self authSnapshot:NO then:^{[self finish];}];return;}
 [self.view evaluateJavaScript:[self idleMainUIReadyExpression] completionHandler:^(id value,NSError *error){@autoreleasepool{
  if(self.finished)return;
  if(!error&&[value isKindOfClass:NSNumber.class]&&[value boolValue]&&ottoInstalledQualificationPeerReady()){
   [self check:@"installed-idle-spa-real-authenticated-main-ui" passed:YES];
   printf("IDLE_BEGIN seconds=%ld\n",(long)self.idleSeconds);fflush(stdout);
   dispatch_after(dispatch_time(DISPATCH_TIME_NOW,(int64_t)self.idleSeconds*NSEC_PER_SEC),dispatch_get_main_queue(),^{[self finishAuthenticatedIdle];});return;
  }
  dispatch_after(dispatch_time(DISPATCH_TIME_NOW,50*NSEC_PER_MSEC),dispatch_get_main_queue(),^{[self pollAuthenticatedMainUI];});
 }}];
}
-(void)finishAuthenticatedIdle {
 if(self.finished)return;
 [self authDiagnostic:YES];
 dispatch_after(dispatch_time(DISPATCH_TIME_NOW,5*NSEC_PER_SEC),dispatch_get_main_queue(),^{if(!self.finished){[self check:@"installed-idle-end-evaluation-completed" passed:NO];[self finish];}});
 [self.view evaluateJavaScript:[self idleMainUIReadyExpression] completionHandler:^(id value,NSError *error){@autoreleasepool{
  if(self.finished)return;
  [self check:@"installed-idle-main-ui-remains-authenticated" passed:!error&&[value isKindOfClass:NSNumber.class]&&[value boolValue]];
  [self check:@"installed-idle-window-REG-still-connected" passed:ottoInstalledQualificationPeerReady()!=0];
  [self authSnapshot:YES then:^{printf("IDLE_END\n");fflush(stdout);[self finish];}];
 }}];
}
-(void)diagnostic {
 // Bounded tag-only observations. The JSON contains whitelisted state and
 // booleans/numeric stage only: no URL, body, context, token or error detail.
 NSString *script=@"(()=>{const n=window.__OTTO_NATIVE__,q=window.__ottoInstalledQualification;if(n&&typeof n.ready==='function'&&!window.__ottoInstalledReadyDiagnostic){const d=window.__ottoInstalledReadyDiagnostic={ready:false,rejected:false};n.ready().then(()=>{d.ready=true},()=>{d.rejected=true})}const d=window.__ottoInstalledReadyDiagnostic,s=document.readyState;return JSON.stringify({document:['loading','interactive','complete'].includes(s)?s:'other',native:typeof n==='object',ready:!!d?.ready,rejected:!!d?.rejected,qPresent:!!q,qDone:!!q?.done,stage:Number.isInteger(q?.stage)&&q.stage>=0&&q.stage<=12?q.stage:-1})})()";
 [self.view evaluateJavaScript:script completionHandler:^(id value,NSError *error){@autoreleasepool{
  NSString *safe=[value isKindOfClass:NSString.class]?value:@"unavailable";
  fprintf(stderr,"DIAG installed-readiness attempts=%ld launched=%d evalError=%d nativeFlags=%u state=%s\n",(long)self.attempts,self.launched?1:0,error?1:0,ottoInstalledQualificationReadiness(),safe.UTF8String);fflush(stderr);
 }}];
}
-(void)launch {
 // Synthetic credentials stay only in this owned private profile and JS heap.
 // Output contains assertion names only, never tokens/passwords or WS frames.
 NSString *script=@"(async()=>{const q=window.__ottoInstalledQualification={done:false,passed:false,checks:[],stage:0};let unlisten;try{q.stage=1;const n=__OTTO_NATIVE__,c=await n.context();q.stage=2;if(c.label!=='main'||c.owner!==null)throw Error('context');const sleep=ms=>new Promise(r=>setTimeout(r,ms));const until=async f=>{for(let i=0;i<800;i++){try{const v=await f();if(v)return v}catch{}await sleep(50)}throw Error('deadline')};const health=()=>fetch(c.apiOrigin+'/api/v1/health').then(r=>r.ok);q.stage=3;await until(health);let events=0;unlisten=n.listen('otto://daemon-state',()=>events++);const report=r=>r&&r.healthy===true&&r.installed===true&&typeof r.app_version==='string'&&typeof r.daemon_version==='string';q.stage=4;if(!report(await n.invoke('daemon_status',{})))throw Error('status');q.checks.push('installed-bridge-daemon-status-real-healthy');q.stage=5;const root=await fetch(c.apiOrigin+'/api/v1/onboarding/root',{method:'POST',headers:{'Content-Type':'application/json'},body:JSON.stringify({password:'Owned qualification password 2026!',display_name:'Owned installed qualification'})});if(!root.ok)throw Error('owned onboarding');const token=(await root.json()).token;if(typeof token!=='string'||!token)throw Error('token');const boot=()=>new Promise((resolve,reject)=>{const ws=new WebSocket(c.apiOrigin.replace(/^http/,'ws')+'/ws/events',['otto-bearer',token]);const timer=setTimeout(()=>{ws.close();reject(Error('ws deadline'))},3000);ws.onopen=()=>ws.send(JSON.stringify({type:'subscribe',topics:[]}));ws.onmessage=e=>{try{const a=JSON.parse(e.data);if(a.type==='subscribe_ack'&&typeof a.boot_id==='string'){clearTimeout(timer);ws.close();resolve(a.boot_id)}}catch{}};ws.onerror=()=>{clearTimeout(timer);ws.close();reject(Error('ws'))}});q.stage=6;const first=await boot();q.stage=7;if(!report(await n.invoke('daemon_start',{})))throw Error('start');if(await boot()!==first)throw Error('start restarted healthy daemon');await until(()=>events>0);q.checks.push('installed-bridge-daemon-start-idempotent-and-real-event');q.stage=8;if(await n.invoke('daemon_restart',{})!=='restarted')throw Error('restart');q.stage=9;await until(health);const second=await until(async()=>{const b=await boot();return b!==first?b:false});q.checks.push('installed-bridge-daemon-restart-real-new-boot');q.stage=10;const detail=await n.invoke('daemon_install',{});if(typeof detail!=='string'||!detail)throw Error('install');q.stage=11;await until(health);await until(async()=>report(await n.invoke('daemon_status',{})));q.checks.push('installed-bridge-daemon-install-real-healthy');q.stage=12;q.passed=true;}catch{q.passed=false}finally{if(unlisten)unlisten();q.done=true}})();void 0";
 if(NSProcessInfo.processInfo.environment[@"OTTO_INSTALLED_IDLE_HOLD_SECONDS"]){script=[script stringByReplacingOccurrencesOfString:@"const boot=()=>" withString:@"localStorage.setItem('otto_token',token);window.dispatchEvent(new Event('otto:auth-changed'));const boot=()=>"]; }
 [self.view evaluateJavaScript:script completionHandler:^(id value,NSError *error){if(error){[self check:@"installed-bridge-script-started" passed:NO];[self finish];}else [self poll];}];
}
@end

void otto_installed_qualification_start(void *window,void *view){@autoreleasepool{
 if(!NSThread.isMainThread||installedQualification){ottoInstalledQualificationCheck(0);return;}
 installedQualification=[OttoInstalledQualification new];installedQualification.window=(__bridge NSWindow*)window;installedQualification.view=(__bridge WKWebView*)view;[installedQualification poll];
}}
