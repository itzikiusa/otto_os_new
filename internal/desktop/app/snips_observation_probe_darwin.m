//go:build darwin && cgo && otto_desktop_probe && otto_desktop_roles_probe && otto_desktop_bar_probe && otto_desktop_snips_probe
#import <Cocoa/Cocoa.h>
#import <WebKit/WebKit.h>
#include <stdio.h>
#include <stdlib.h>
#include <math.h>
extern void otto_desktop_role_check(const char*,int);
extern void otto_desktop_roles_finish(void);
#ifdef OTTO_DESKTOP_BROWSER_PROBE
extern void otto_desktop_browser_begin(void*,void*);
#endif
@interface OttoAppSnipObjects:NSObject
@property(weak)NSWindow *window;
@property(weak)WKWebView *view;
@end
@implementation OttoAppSnipObjects @end
static NSMutableDictionary<NSString*,OttoAppSnipObjects*> *snipObjects;
@interface OttoAppSnipObservation:NSObject
@property(strong)NSWindow *main;
@property(strong)WKWebView *view;
@property NSUInteger attempts;
@property BOOL finished;
@property(copy)NSString *snipID;
@property(copy)NSString *geometryPopout;
@property NSRect savedPhysicalFrame;
@property NSRect originalNativeFrame;
@property(weak)WKWebView *paneChild;
@property(weak)NSWindow *paneCompanion;
-(void)start;
@end
static OttoAppSnipObservation *snipObservation;
// Independent physical source expectation: pre-detach saved position/inner
// size, +48 cascade, per-feature caps, then source monitor clamp and fit. Never
// inspect or overwrite controller state or substitute a successful provider.
static NSRect savedPhysical(NSWindow *window){
 double scale=window.backingScaleFactor,top=NSScreen.screens.count?NSMaxY(NSScreen.screens[0].frame):0;
 NSRect outer=window.frame;NSSize content=[window contentRectForFrameRect:outer].size;
 return NSMakeRect(llround(outer.origin.x*scale),llround((top-NSMaxY(outer))*scale),llround(content.width*scale),llround(content.height*scale));
}
static NSRect actualPhysical(NSWindow *window){
 double scale=window.backingScaleFactor,top=NSScreen.screens.count?NSMaxY(NSScreen.screens[0].frame):0;NSRect f=window.frame;
 return NSMakeRect(llround(f.origin.x*scale),llround((top-NSMaxY(f))*scale),llround(f.size.width*scale),llround(f.size.height*scale));
}
static NSRect sourceCascade(NSRect saved,double width,double height){
 NSRect f=NSMakeRect(saved.origin.x+48,saved.origin.y+48,MIN(width,saved.size.width),MIN(height,saved.size.height));
 NSMutableArray<NSValue*> *monitors=[NSMutableArray array];double top=NSScreen.screens.count?NSMaxY(NSScreen.screens[0].frame):0;
 for(NSScreen *screen in NSScreen.screens){NSRect r=screen.frame;double scale=screen.backingScaleFactor;[monitors addObject:[NSValue valueWithRect:NSMakeRect(llround(r.origin.x*scale),llround((top-NSMaxY(r))*scale),llround(r.size.width*scale),llround(r.size.height*scale))]];}
 if(!monitors.count)return f;
 BOOL visible=NO;for(NSValue *v in monitors){NSRect m=v.rectValue;if(NSMaxX(f)>NSMinX(m)+40&&NSMinX(f)<NSMaxX(m)-40&&NSMinY(f)>=NSMinY(m)-20&&NSMinY(f)<NSMaxY(m)-40){visible=YES;break;}}
 if(!visible){NSRect m=monitors[0].rectValue;f.origin=NSMakePoint(m.origin.x+MAX(0,m.size.width-f.size.width)/2,m.origin.y+MAX(0,m.size.height-f.size.height)/2);f.origin.x=floor(f.origin.x);f.origin.y=floor(f.origin.y);}
 NSRect selected=monitors[0].rectValue;double score=-1;
 for(NSValue *v in monitors){NSRect m=v.rectValue;double overlap=MAX(0,MIN(NSMaxX(f),NSMaxX(m))-MAX(NSMinX(f),NSMinX(m)))*MAX(0,MIN(NSMaxY(f),NSMaxY(m))-MAX(NSMinY(f),NSMinY(m)));if(overlap>=score){selected=m;score=overlap;}}
 f.size.width=MIN(f.size.width,selected.size.width);f.size.height=MIN(f.size.height,selected.size.height);
 f.origin.x=MAX(selected.origin.x,MIN(f.origin.x,NSMaxX(selected)-f.size.width));f.origin.y=MAX(selected.origin.y,MIN(f.origin.y,NSMaxY(selected)-f.size.height));return f;
}
static BOOL samePhysical(NSRect a,NSRect b){return fabs(a.origin.x-b.origin.x)<=2&&fabs(a.origin.y-b.origin.y)<=2&&fabs(a.size.width-b.size.width)<=2&&fabs(a.size.height-b.size.height)<=2;}
@implementation OttoAppSnipObservation
-(void)later:(void(^)(void))next{dispatch_after(dispatch_time(DISPATCH_TIME_NOW,100*NSEC_PER_MSEC),dispatch_get_main_queue(),^{@autoreleasepool{next();}});}
-(void)check:(const char*)name passed:(BOOL)passed{otto_desktop_role_check(name,passed?1:0);}
-(void)finish{if(self.finished)return;self.finished=YES;otto_desktop_roles_finish();}
-(void)complete{
#ifdef OTTO_DESKTOP_BROWSER_PROBE
 if(self.finished)return;self.finished=YES;
 otto_desktop_browser_begin((__bridge void*)self.main,(__bridge void*)self.view);
#else
 [self finish];
#endif
}
-(void)expect:(NSString*)script view:(WKWebView*)view name:(const char*)name then:(void(^)(void))next{
 if(!view){[self check:name passed:NO];[self finish];return;}
 [view evaluateJavaScript:script completionHandler:^(id value,NSError *error){@autoreleasepool{
  if(!error&&[value boolValue]){[self check:name passed:YES];self.attempts=0;next();return;}
  if(++self.attempts>100){fprintf(stderr,"actual app Snip assertion %s: %s url=%s\n",name,error.localizedDescription.UTF8String?:"condition false",view.URL.absoluteString.UTF8String?:"nil");[self check:name passed:NO];[self finish];return;}
  [self later:^{[self expect:script view:view name:name then:next];}];
 }}];
}
-(void)run:(NSString*)script view:(WKWebView*)view then:(void(^)(void))next{
 [view evaluateJavaScript:script completionHandler:^(id value,NSError *error){@autoreleasepool{if(error){fprintf(stderr,"actual app Snip script: %s\n",error.localizedDescription.UTF8String);[self check:"actual-app-Snip-script-driver" passed:NO];[self finish];return;}next();}}];
}
-(void)start{
 NSString *script=@"window.__ottoAppSnip={done:false};(async()=>{const p=__ottoAppSnip;let initial;try{initial=await __OTTO_NATIVE__.invoke('shortcuts_list');p.list=Array.isArray(initial)&&initial.length===3&&initial.every(x=>x.accel===''&&x.active===false);if(!p.list)throw Error('private disabled startup shortcut precondition failed')}catch(e){p.list=false;p.error=String(e);return}for(const [key,command,args] of [['set','shortcuts_set',{id:'snip',accel:''}],['reset','shortcuts_reset',{id:'assistant.voice'}],['getAlias','snip_get_shortcut',{}],['setAlias','snip_set_shortcut',{accel:''}]]){try{const v=await __OTTO_NATIVE__.invoke(command,args);p[key]=key==='getAlias'?v==='':true}catch(e){p[key]=false;p.error=String(e)}}})().catch(e=>__ottoAppSnip.error=String(e)).finally(()=>__ottoAppSnip.done=true);void 0";
 [self run:script view:self.view then:^{[self commands];}];
}
-(void)commands{
 [self.view evaluateJavaScript:@"__ottoAppSnip.done?__ottoAppSnip:null" completionHandler:^(id result,NSError *error){@autoreleasepool{
  if(![result isKindOfClass:NSDictionary.class]){if(++self.attempts<100){[self later:^{[self commands];}];return;}[self check:"actual-app-shortcut-command-owned-timeout" passed:NO];[self finish];return;}
  NSArray *keys=@[@"list",@"set",@"reset",@"getAlias",@"setAlias"],*names=@[@"actual-app-registers-real-shortcuts-list-disabled-startup",@"actual-app-registers-real-shortcuts-set",@"actual-app-registers-real-shortcuts-reset-voice-only",@"actual-app-registers-real-snip-get-shortcut",@"actual-app-registers-real-snip-set-shortcut"];
  BOOL passed=YES;for(NSUInteger i=0;i<keys.count;i++){BOOL value=[result[keys[i]]boolValue];[self check:[names[i]UTF8String]passed:value];passed&=value;}
  if(!passed){fprintf(stderr,"actual app shortcut error: %s\n",[result[@"error"]description].UTF8String?:"none");[self finish];return;}self.attempts=0;[self upload];
 }}];
}
-(void)upload{
 // Byte-exact source 60x40 red PNG fixture. This is a real authenticated upload,
 // not a sidecar planted by the observation or a mocked image endpoint.
 NSString *script=@"window.__ottoAppSnip.uploadDone=false;(async()=>{const p=__ottoAppSnip,c=await __OTTO_NATIVE__.context(),token=localStorage.getItem('otto_token');const b64='iVBORw0KGgoAAAANSUhEUgAAADwAAAAoCAYAAACiu5n/AAAAS0lEQVR4nO3PQQ0AIBDAMIThXwVeQAbJro/913X2vpNavweAgYGBgYGB5wRcD7gecD3gesD1gOsB1wOuB1wPuB5wPeB6wPWA6wHXe+cRy1yXJ5HmAAAAAElFTkSuQmCC';const bytes=Uint8Array.from(atob(b64),x=>x.charCodeAt(0));const r=await fetch(c.apiOrigin+'/api/v1/snips',{method:'POST',headers:{Authorization:'Bearer '+token,'Content-Type':'image/png'},body:bytes});if(r.status!==200)throw Error('actual upload HTTP '+r.status);const item=await r.json();if(!/^[A-Z0-9]{26}$/.test(item.id)||item.width!==60||item.height!==40||item.source!=='upload')throw Error('actual source Snip shape mismatch');p.id=item.id;p.upload=true;try{await __OTTO_NATIVE__.invoke('open_snip_window',{snipId:item.id});p.open=true}catch(e){p.open=false;p.error=String(e)}})().catch(e=>__ottoAppSnip.error=String(e)).finally(()=>__ottoAppSnip.uploadDone=true);void 0";
 [self run:script view:self.view then:^{[self uploaded];}];
}
-(void)uploaded{
 [self.view evaluateJavaScript:@"__ottoAppSnip.uploadDone?__ottoAppSnip:null" completionHandler:^(id result,NSError *error){@autoreleasepool{
  if(![result isKindOfClass:NSDictionary.class]){if(++self.attempts<100){[self later:^{[self uploaded];}];return;}[self check:"actual-app-snip-upload-owned-timeout" passed:NO];[self finish];return;}
  BOOL upload=[result[@"upload"]boolValue],opened=[result[@"open"]boolValue];[self check:"actual-app-owned-authenticated-PNG-upload-returns-real-snip" passed:upload];[self check:"actual-app-registers-real-open-snip-window" passed:opened];
  if(!upload||!opened){fprintf(stderr,"actual app snip open/upload: %s\n",[result[@"error"]description].UTF8String?:"none");[self finish];return;}self.snipID=result[@"id"];self.attempts=0;[self editor];
 }}];
}
-(void)editor{
 OttoAppSnipObjects *objects=snipObjects[@"w2"];WKWebView *view=objects.view;NSWindow *window=objects.window;
 BOOL actual=window&&view&&window!=self.main&&view!=self.view&&view.window==window;
 [self check:"actual-app-snip-command-creates-distinct-native-editor" passed:actual];if(!actual){[self finish];return;}
 [self check:"actual-app-snip-editor-separate-controller-shares-authenticated-data-store" passed:view.configuration.userContentController!=self.view.configuration.userContentController&&view.configuration.websiteDataStore==self.view.configuration.websiteDataStore];
 NSString *condition=[NSString stringWithFormat:@"__ottoAppSnipFirst===true&&__ottoAppSnipContext?.label==='w2'&&__ottoAppSnipContext?.owner===null&&!!__ottoAppSnipContext?.apiOrigin&&__ottoAppSnipFirstRoute==='snip/%@'&&location.hash==='#/snip/%@'&&!!localStorage.getItem('otto_token')&&document.querySelector('canvas.snip-canvas')?.width===60&&document.querySelector('canvas.snip-canvas')?.height===40&&__ottoAppSnipRequests.some(x=>x.path==='/api/v1/snips/%@/image'&&x.status===200)",self.snipID,self.snipID,self.snipID];
 [self expect:condition view:view name:"actual-built-SPA-SnipEditor-native-first-context-route-and-real-image" then:^{
  [self check:"actual-app-snip-editor-claims-native-foreground" passed:snipObjects[@"w2"].window.keyWindow&&NSApp.isActive];[self snapshotEditor];
 }];
}
-(void)snapshotEditor{
 WKSnapshotConfiguration *configuration=[WKSnapshotConfiguration new];configuration.afterScreenUpdates=YES;
 [snipObjects[@"w2"].view takeSnapshotWithConfiguration:configuration completionHandler:^(NSImage *image,NSError *error){@autoreleasepool{
  NSString *base=[NSString stringWithUTF8String:getenv("OTTO_DESKTOP_PROBE_SNAPSHOT")?:""];BOOL saved=NO;
  if(image&&!error&&base.isAbsolutePath){NSBitmapImageRep *bitmap=[NSBitmapImageRep imageRepWithData:image.TIFFRepresentation];NSData *png=[bitmap representationUsingType:NSBitmapImageFileTypePNG properties:@{}];saved=[png writeToFile:[base stringByAppendingString:@"-snip-editor.png"]atomically:YES];}
  [self check:"actual-built-SPA-snip-editor-host-WK-snapshot" passed:saved];[self copyOriginal];
 }}];
}
-(void)copyOriginal{
 [self run:@"document.querySelector('[data-act=copy]').click();void 0" view:snipObjects[@"w2"].view then:^{
  NSString *condition=[NSString stringWithFormat:@"document.querySelector('.snip-copied')?.textContent.includes('Copied')&&__ottoAppSnipRequests.some(x=>x.path==='/api/v1/snips/%@/copy'&&x.method==='POST'&&x.status===200)",self.snipID];
  [self expect:condition view:snipObjects[@"w2"].view name:"actual-built-SPA-copy-button-uses-real-mounted-snip-copy" then:^{[self annotate];}];
 }];
}
-(void)annotate{
 // DOM keyboard placement runs the source editor's public keyboard path; no
 // physical/global keyboard event is posted and no annotation model is set.
 [self run:@"const c=document.querySelector('canvas.snip-canvas');c.focus();c.dispatchEvent(new KeyboardEvent('keydown',{key:'Enter',bubbles:true,cancelable:true}));void 0" view:snipObjects[@"w2"].view then:^{
  NSString *condition=[NSString stringWithFormat:@"document.querySelector('.snip-editor')?.dataset.count==='1'&&document.querySelector('.snip-copied')?.textContent.includes('Copied')&&__ottoAppSnipRequests.some(x=>x.path==='/api/v1/snips/%@/annotated'&&x.method==='POST'&&x.status===200)",self.snipID];
  [self expect:condition view:snipObjects[@"w2"].view name:"actual-built-SPA-annotation-flattens-and-autocopies-through-real-API" then:^{[self closeEditor];}];
 }];
}
-(void)closeEditor{
 [self run:@"document.querySelector('[data-act=close]').click();void 0" view:snipObjects[@"w2"].view then:^{[self later:^{[self waitClosed];}];}];
}
-(void)waitClosed{
 BOOL released=!snipObjects[@"w2"].window&&!snipObjects[@"w2"].view;
 if(!released&&++self.attempts<100){[self later:^{[self waitClosed];}];return;}
 [self check:"actual-built-SPA-snip-Close-releases-native-window-and-WK" passed:released];
 if(!released){[snipObjects[@"w2"].view evaluateJavaScript:@"JSON.stringify({route:location.hash,legacyWindow:window.__OTTO_WIN__,nativeContext:window.__ottoAppSnipContext})" completionHandler:^(id diagnostic,NSError *error){@autoreleasepool{fprintf(stderr,"actual editor close diagnostic: %s\n",[diagnostic description].UTF8String?:"nil");[self finish];}}];return;}
 [self registryAfterOriginalClose];
}
-(void)registryAfterOriginalClose{
 [self command:@"const labels=await __OTTO_NATIVE__.invoke('windows_registry');if(!labels.includes('main')||labels.includes('w2'))throw Error('approved editor close left stale registry or lost main');" name:"actual-approved-snip-close-registry-retains-main-and-forgets-w2" then:^{[self savedFrameJourney];}];
}
-(void)command:(NSString*)body name:(const char*)name then:(void(^)(void))next{
 NSString *script=[NSString stringWithFormat:@"__ottoAppSnip.geometryDone=false;__ottoAppSnip.geometryError=null;(async()=>{await(async()=>{%@})();__ottoAppSnip.geometryDone=true})().catch(e=>__ottoAppSnip.geometryError=String(e));void 0",body];
 [self run:script view:self.view then:^{[self expect:@"__ottoAppSnip.geometryDone===true" view:self.view name:name then:next];}];
}
-(void)savedFrameJourney{
 [self.main makeKeyAndOrderFront:nil];[NSApp activateIgnoringOtherApps:YES];[self.main makeFirstResponder:self.view];
 self.originalNativeFrame=self.main.frame;self.savedPhysicalFrame=savedPhysical(self.main);
 [self check:"actual-saved-frame-journey-starts-from-owned-normal-main" passed:self.main.visible&&self.main.keyWindow&&!(self.main.styleMask&NSWindowStyleMaskFullScreen)];
 [self command:@"const bounds={x:400,y:70,width:Math.min(500,innerWidth-400),height:Math.min(430,innerHeight-100)};const p=await __OTTO_NATIVE__.invoke('pane_open',{route:'home',bounds});if(p.host!=='main'||p.mode!=='attached')throw Error('actual pane open failed');" name:"actual-saved-frame-journey-opens-real-main-pane" then:^{
  for(NSView *child in self.main.contentView.subviews)if(child!=self.view&&[child isKindOfClass:WKWebView.class]){self.paneChild=(WKWebView*)child;break;}
  [self check:"actual-saved-frame-journey-observes-distinct-real-pane-document" passed:self.paneChild&&self.paneChild!=self.view&&self.paneChild.window==self.main];
  if(!self.paneChild){[self finish];return;}
  [self command:@"const p=await __OTTO_NATIVE__.invoke('pane_detach',{pane:'primary'});if(p.mode!=='primary')throw Error('actual primary detach failed');" name:"actual-saved-frame-journey-detaches-primary-through-real-command" then:^{[self detachedFrame];}];
 }];
}
-(void)detachedFrame{
 self.paneCompanion=self.paneChild.window;
 BOOL changed=self.paneCompanion&&self.paneCompanion!=self.main&&!NSEqualRects(self.originalNativeFrame,self.main.frame);
 [self check:"actual-saved-frame-journey-main-frame-changes-and-same-child-detaches" passed:changed];
 if(!changed){[self finish];return;}
 [self.main makeKeyAndOrderFront:nil];[NSApp activateIgnoringOtherApps:YES];[self.main makeFirstResponder:self.view];
 [self command:[NSString stringWithFormat:@"await __OTTO_NATIVE__.invoke('open_snip_window',{snipId:'%@'});",self.snipID] name:"actual-saved-frame-journey-opens-second-real-snip" then:^{
  [self expect:[NSString stringWithFormat:@"__ottoAppSnipContext?.label==='w3'&&location.hash==='#/snip/%@'&&!!document.querySelector('canvas.snip-canvas')",self.snipID] view:snipObjects[@"w3"].view name:"actual-saved-frame-second-snip-built-SPA-ready" then:^{[self snipFrame];}];
 }];
}
-(void)snipFrame{
 NSWindow *editor=snipObjects[@"w3"].window;NSRect expected=sourceCascade(self.savedPhysicalFrame,1160,820),actual=actualPhysical(editor);
 BOOL correct=editor&&samePhysical(expected,actual);
 fprintf(stdout,"FRAME source-snip saved=%s expected=%s actual=%s\n",NSStringFromRect(self.savedPhysicalFrame).UTF8String,NSStringFromRect(expected).UTF8String,NSStringFromRect(actual).UTF8String);fflush(stdout);
 [self check:"actual-snip-uses-exact-saved-pre-detach-cascade-cap-clamp-fit" passed:correct];if(!correct){[self finish];return;}
 [self.main makeKeyAndOrderFront:nil];[NSApp activateIgnoringOtherApps:YES];[self.main makeFirstResponder:self.view];
 [self command:@"__ottoAppSnip.geometryPopout=await __OTTO_NATIVE__.invoke('open_popout',{route:'settings/appearance',title:'Owned saved-frame journey'});if(!/^popout-[0-9]+$/.test(__ottoAppSnip.geometryPopout))throw Error('actual popout label absent');" name:"actual-saved-frame-journey-opens-real-popout-from-detached-main" then:^{
  [self.view evaluateJavaScript:@"__ottoAppSnip.geometryPopout" completionHandler:^(id value,NSError *error){@autoreleasepool{
   if(error||![value isKindOfClass:NSString.class]){[self check:"actual-saved-frame-popout-identity" passed:NO];[self finish];return;}self.geometryPopout=value;[self popoutFrame];
  }}];
 }];
}
-(void)popoutFrame{
 NSWindow *popout=snipObjects[self.geometryPopout].window;WKWebView *view=snipObjects[self.geometryPopout].view;
 if(!popout||!view){if(++self.attempts<100){[self later:^{[self popoutFrame];}];return;}[self check:"actual-saved-frame-popout-owned-native-objects" passed:NO];[self finish];return;}
 [self check:"actual-saved-frame-popout-owned-native-objects" passed:popout!=self.main&&view!=self.view&&view.window==popout];
 NSRect expected=sourceCascade(self.savedPhysicalFrame,1100,760),actual=actualPhysical(popout);
 BOOL correct=samePhysical(expected,actual);
 fprintf(stdout,"FRAME source-popout saved=%s expected=%s actual=%s\n",NSStringFromRect(self.savedPhysicalFrame).UTF8String,NSStringFromRect(expected).UTF8String,NSStringFromRect(actual).UTF8String);fflush(stdout);
 [self check:"actual-popout-uses-exact-saved-pre-detach-cascade-cap-clamp-fit" passed:correct];if(!correct){[self finish];return;}
 // Source close interception must return the real detached pane, leaving main
 // alive. This exercises the same delegate chain preserved by approved closes.
 [self.main performClose:nil];
 [self check:"actual-detached-main-close-synchronously-preserves-owned-main" passed:self.main.visible];
 [self command:@"for(let i=0;i<100;i++){const p=await __OTTO_NATIVE__.invoke('pane_state');if(p?.mode==='attached')return;await new Promise(r=>setTimeout(r,50))}throw Error('close did not return real pane');" name:"actual-detached-main-close-guard-returns-pane-through-production-lifecycle" then:^{[self returnedFrame];}];
}
-(void)returnedFrame{
 [self check:"actual-close-guard-return-retains-same-child-and-releases-companion" passed:self.paneChild&&self.paneChild.window==self.main&&(!self.paneCompanion||!self.paneCompanion.visible)];
 [self check:"actual-close-guard-return-restores-exact-original-main-frame" passed:samePhysical(savedPhysical(self.main),self.savedPhysicalFrame)];
 self.attempts=0;[self later:^{[self waitCompanionReleased];}];
}
-(void)waitCompanionReleased{
 BOOL released=self.paneCompanion==nil;
 if(!released&&++self.attempts<100){[self later:^{[self waitCompanionReleased];}];return;}
 [self check:"actual-close-guard-return-releases-companion-native-object" passed:released];if(!released){[self finish];return;}
 [self command:@"await __OTTO_NATIVE__.invoke('pane_close');" name:"actual-saved-frame-journey-closes-real-pane-after-return" then:^{
  [self check:"actual-saved-frame-journey-pane-native-child-removed" passed:!self.paneChild||self.paneChild.superview==nil];
  [snipObjects[self.geometryPopout].window performClose:nil];
  [self run:@"document.querySelector('[data-act=close]').click();void 0" view:snipObjects[@"w3"].view then:^{[self later:^{[self savedAuxiliariesClosed];}];}];
 }];
}
-(void)savedAuxiliariesClosed{
 BOOL released=!snipObjects[@"w3"].window&&!snipObjects[@"w3"].view&&!snipObjects[self.geometryPopout].window&&!snipObjects[self.geometryPopout].view;
 if(!released&&++self.attempts<100){[self later:^{[self savedAuxiliariesClosed];}];return;}
 [self check:"actual-saved-frame-journey-approved-editor-and-popout-native-release" passed:released];if(!released){[self finish];return;}
 [self command:@"const labels=await __OTTO_NATIVE__.invoke('windows_registry');if(labels.length!==1||labels[0]!=='main'||labels.includes('w2')||labels.includes('w3'))throw Error('saved-frame close left stale registry');" name:"actual-saved-frame-journey-registry-exactly-main-after-approved-closes" then:^{[self cleanupRecord];}];
}
-(void)cleanupRecord{
 NSString *script=[NSString stringWithFormat:@"window.__ottoAppSnip.cleaned=false;(async()=>{const c=await __OTTO_NATIVE__.context();const r=await fetch(c.apiOrigin+'/api/v1/snips/%@',{method:'DELETE',headers:{Authorization:'Bearer '+localStorage.getItem('otto_token')}});__ottoAppSnip.cleaned=r.status===204})().catch(e=>__ottoAppSnip.error=String(e));void 0",self.snipID];
 [self run:script view:self.view then:^{[self expect:@"__ottoAppSnip.cleaned===true&&typeof __OTTO_NATIVE__==='object'" view:self.view name:"actual-app-main-survives-and-owned-Snip-record-deletes-through-API" then:^{[self complete];}];}];
}
@end
void otto_desktop_snips_created(const char *label,void *window,void *view){@autoreleasepool{
 if(!NSThread.isMainThread||!label||!window||!view)return;if(!snipObjects)snipObjects=[NSMutableDictionary dictionary];OttoAppSnipObjects *objects=[OttoAppSnipObjects new];objects.window=(__bridge NSWindow*)window;objects.view=(__bridge WKWebView*)view;snipObjects[[NSString stringWithUTF8String:label]]=objects;
 NSString *script=@"window.__ottoAppSnipFirst=typeof __OTTO_NATIVE__==='object';window.__ottoAppSnipFirstRoute=window.__OTTO_ROUTE__;window.__ottoAppSnipRequests=[];__OTTO_NATIVE__.context().then(c=>window.__ottoAppSnipContext=c);const snipFetch=window.fetch;window.fetch=function(input,init){return snipFetch.call(this,input,init).then(response=>{try{const url=typeof input==='string'?input:input.url;__ottoAppSnipRequests.push({path:new URL(url,location.href).pathname,method:init?.method??input?.method??'GET',status:response.status})}catch{}return response})};";
 [objects.view.configuration.userContentController addUserScript:[[WKUserScript alloc]initWithSource:script injectionTime:WKUserScriptInjectionTimeAtDocumentStart forMainFrameOnly:YES]];
}}
void otto_desktop_snips_role_created(const char *label,void *window,void *view){@autoreleasepool{
 if(!NSThread.isMainThread||!label||!window||!view)return;
 if(!snipObjects)snipObjects=[NSMutableDictionary dictionary];OttoAppSnipObjects *objects=[OttoAppSnipObjects new];objects.window=(__bridge NSWindow*)window;objects.view=(__bridge WKWebView*)view;snipObjects[[NSString stringWithUTF8String:label]]=objects;
}}
void otto_desktop_snips_begin(void *window,void *view){@autoreleasepool{
 snipObservation=[OttoAppSnipObservation new];snipObservation.main=(__bridge NSWindow*)window;snipObservation.view=(__bridge WKWebView*)view;__weak OttoAppSnipObservation *weak=snipObservation;
 dispatch_after(dispatch_time(DISPATCH_TIME_NOW,45*NSEC_PER_SEC),dispatch_get_main_queue(),^{@autoreleasepool{OttoAppSnipObservation *live=weak;if(live&&!live.finished){[live check:"actual-app-snip-owned-watchdog" passed:NO];[live finish];}}});[snipObservation start];
}}
