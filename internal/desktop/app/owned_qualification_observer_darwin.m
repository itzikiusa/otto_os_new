//go:build darwin && cgo && otto_owned_qualification

#import <Cocoa/Cocoa.h>
#import <WebKit/WebKit.h>
#include <stdio.h>
extern void ottoOwnedQualificationCheck(int);
extern int ottoOwnedQualificationPeerReady(void);
extern unsigned int ottoOwnedQualificationFlags(void);
@interface OttoOwnedQualification : NSObject
@property(weak) NSWindow *window;
@property(weak) WKWebView *view;
@property BOOL launched;
@property BOOL finished;
@property BOOL finishing;
@property NSInteger polls;
@property NSInteger failures;
@end
static OttoOwnedQualification *ownedQualification;
@implementation OttoOwnedQualification
-(void)check:(NSString*)name passed:(BOOL)passed {
 printf("%s %s\n",passed?"PASS":"FAIL",name.UTF8String);fflush(stdout);
 ottoOwnedQualificationCheck(passed?1:0);if(!passed)self.failures++;
}
-(void)quit {
 if(self.finished)return;self.finished=YES;
 printf("RESULT owned-native-qualification failures=%ld\n",(long)self.failures);fflush(stdout);
 for(NSMenuItem *top in NSApp.mainMenu.itemArray){NSMenuItem *quit=[top.submenu itemWithTitle:@"Quit Otto"];if(quit){[top.submenu performActionForItemAtIndex:[top.submenu indexOfItem:quit]];return;}}
 [self check:@"owned-real-quit-menu-present" passed:NO];[self.window performClose:nil];
}
-(void)finish {
 if(self.finishing||self.finished)return;self.finishing=YES;
 NSString *root=NSProcessInfo.processInfo.environment[@"OTTO_OWNED_QUAL_ROOT"];
 if(!self.view||!root){[self check:@"owned-own-WK-snapshot" passed:NO];[self quit];return;}
 __block BOOL completed=NO;
 dispatch_after(dispatch_time(DISPATCH_TIME_NOW,4*NSEC_PER_SEC),dispatch_get_main_queue(),^{if(!completed){completed=YES;[self check:@"owned-own-WK-snapshot" passed:NO];[self quit];}});
 [self.view takeSnapshotWithConfiguration:nil completionHandler:^(NSImage *image,NSError *error){@autoreleasepool{
  if(completed)return;completed=YES;BOOL saved=NO;
  if(image&&!error){NSData *tiff=image.TIFFRepresentation;NSBitmapImageRep *bitmap=tiff?[NSBitmapImageRep imageRepWithData:tiff]:nil;NSData *png=bitmap?[bitmap representationUsingType:NSBitmapImageFileTypePNG properties:@{}]:nil;
   if(png.length){NSString *path=[root stringByAppendingPathComponent:@"owned-native-main.png"];saved=[png writeToFile:path options:NSDataWritingWithoutOverwriting error:nil];}}
  [self check:@"owned-own-WK-snapshot" passed:saved];[self quit];
 }}];
}
-(void)poll {
 if(self.finished||self.finishing)return;
 if(++self.polls%100==0){unsigned int flags=ottoOwnedQualificationFlags();fprintf(stderr,"DIAG owned-native peer-exists=%d started=%d document-ready=%d connected=%d closed=%d error-present=%d canceled=%d\n",!!(flags&1),!!(flags&2),!!(flags&4),!!(flags&8),!!(flags&16),!!(flags&32),!!(flags&64));}
 NSString *expression=self.launched?@"JSON.stringify({e:window.__ottoOwnedQualification||null,onboarding:!!document.querySelector('.ob-wrap')})":@"typeof __OTTO_NATIVE__==='object'&&document.readyState==='complete'";
 [self.view evaluateJavaScript:expression completionHandler:^(id value,NSError *error){@autoreleasepool{
  if(self.finished||self.finishing)return;
  if(!self.launched&&[value isKindOfClass:NSNumber.class]&&[value boolValue]){self.launched=YES;[self.view evaluateJavaScript:@"(()=>{const s=window.__ottoOwnedQualification={done:false,passed:false,stage:0};(async()=>{try{const n=window.__OTTO_NATIVE__;await n.ready();s.stage=1;const c=await n.context();s.main=c.label==='main'&&c.owner===null&&/^http:\\/\\/127\\.0\\.0\\.1:\\d+$/.test(c.apiOrigin);if(!s.main)throw 0;s.stage=2;const abort=new AbortController();const timer=setTimeout(()=>abort.abort(),5000);let r;try{r=await fetch(c.apiOrigin+'/api/v1/meta',{signal:abort.signal})}finally{clearTimeout(timer)}const meta=await r.json();s.meta=r.status===200&&meta.needs_onboarding===true;if(!s.meta)throw 0;s.stage=3;const pane=await n.invoke('pane_state',{});const labels=await n.invoke('windows_registry',{});s.providers=(pane===null||typeof pane==='object')&&Array.isArray(labels)&&labels.includes('main');if(!s.providers)throw 0;s.stage=4;const shortcuts=await n.invoke('shortcuts_list',{});s.shortcuts=Array.isArray(shortcuts)&&shortcuts.length===3&&shortcuts.every(v=>v.accel===''&&v.active===false);if(!s.shortcuts)throw 0;s.stage=5;s.supervisor=true;for(const name of ['daemon_status','daemon_start','daemon_restart','daemon_install']){let denied=false;try{await n.invoke(name,{})}catch(e){denied=String(e).includes('native command is not implemented or its service is unavailable')}s.supervisor=s.supervisor&&denied}if(!s.supervisor)throw 0;s.stage=6;s.passed=true}catch(_){s.passed=false}finally{s.done=true}})()})()" completionHandler:nil];}
  else if(self.launched&&[value isKindOfClass:NSString.class]){
   id result=[NSJSONSerialization JSONObjectWithData:[value dataUsingEncoding:NSUTF8StringEncoding] options:0 error:nil];
   if([result isKindOfClass:NSDictionary.class]){id e=result[@"e"];
    if([e isKindOfClass:NSDictionary.class]&&[e[@"done"] boolValue]){
     if(![e[@"passed"] boolValue]){NSInteger stage=[e[@"stage"] isKindOfClass:NSNumber.class]?[e[@"stage"] integerValue]:-1;fprintf(stderr,"DIAG owned-native-script-stage=%ld\n",(long)((stage>=0&&stage<=6)?stage:-1));[self check:@"owned-real-bridge-and-source-HTTP" passed:NO];[self finish];return;}
     if([result[@"onboarding"] boolValue]&&ottoOwnedQualificationPeerReady()){
      [self check:@"owned-actual-main-bridge-context" passed:[e[@"main"] boolValue]];
      [self check:@"owned-fresh-shared-daemon-meta-and-native-origin" passed:[e[@"meta"] boolValue]];
      [self check:@"owned-real-pane-provider-and-window-registry" passed:[e[@"providers"] boolValue]];
      [self check:@"owned-private-all-disabled-shortcuts" passed:[e[@"shortcuts"] boolValue]];
      [self check:@"owned-development-supervisor-commands-unavailable" passed:[e[@"supervisor"] boolValue]];
      [self check:@"owned-real-built-SPA-onboarding" passed:YES];
      [self check:@"owned-actual-kernel-REG-original-child" passed:YES];
      BOOL quitPresent=NO;for(NSMenuItem *top in NSApp.mainMenu.itemArray)if([top.submenu itemWithTitle:@"Quit Otto"]){quitPresent=YES;break;}
      [self check:@"owned-real-quit-menu-present" passed:quitPresent];[self finish];return;
     }
    }
   }
  }
  dispatch_after(dispatch_time(DISPATCH_TIME_NOW,50*NSEC_PER_MSEC),dispatch_get_main_queue(),^{[self poll];});
 }}];
}
@end
void otto_owned_qualification_start(void *window,void *view){
 __weak NSWindow *weakWindow=(__bridge NSWindow*)window;__weak WKWebView *weakView=(__bridge WKWebView*)view;
 dispatch_async(dispatch_get_main_queue(),^{@autoreleasepool{
  ownedQualification=[OttoOwnedQualification new];ownedQualification.window=weakWindow;ownedQualification.view=weakView;
  [ownedQualification check:@"owned-real-primary-native-window-and-view" passed:[ownedQualification.window isKindOfClass:NSWindow.class]&&[ownedQualification.view isKindOfClass:WKWebView.class]&&ownedQualification.view.window==ownedQualification.window];
  dispatch_after(dispatch_time(DISPATCH_TIME_NOW,80*NSEC_PER_SEC),dispatch_get_main_queue(),^{if(!ownedQualification.finished&&!ownedQualification.finishing){[ownedQualification check:@"owned-native-watchdog" passed:NO];[ownedQualification finish];}});
  [ownedQualification poll];
 }});
}
