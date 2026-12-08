//go:build darwin && cgo && otto_desktop_probe

#import <Cocoa/Cocoa.h>
#import <WebKit/WebKit.h>
#import <stdio.h>
extern void ottoDesktopProbeFailure(void);
#ifdef OTTO_DESKTOP_SNIPS_PROBE
extern void otto_desktop_snips_created(const char*,void*,void*);
#endif
#ifdef OTTO_DESKTOP_ROLES_PROBE
extern void otto_desktop_roles_begin(void*,void*);
#endif

@interface OttoDesktopObservation:NSObject
@property(strong) NSWindow *window;
@property(strong) WKWebView *view;
@property(copy) NSString *output;
@property NSInteger attempts;
@property NSInteger failures;
@property BOOL finished;
@property BOOL running;
@property(strong) NSMutableDictionary<NSString*,WKWebView*> *secondaries;
@property(strong) NSMutableDictionary<NSString*,NSWindow*> *secondaryWindows;
@property NSInteger windowAttempts;
@property(strong) NSDictionary *expectedRegistry;
@property NSInteger lifecycleAttempts;
@property NSInteger lifecycleStage;
@property(strong) NSDictionary *expectedQuitFrame;
@property(weak) WKWebView *closedPrimaryView;
@property(weak) NSWindow *closedPrimaryWindow;
-(void)poll;
@end
static OttoDesktopObservation *observation;
@implementation OttoDesktopObservation
-(void)check:(const char*)name passed:(BOOL)passed {@autoreleasepool{
 printf("%s %s\n",passed?"PASS":"FAIL",name);fflush(stdout);if(!passed){self.failures++;ottoDesktopProbeFailure();}
}}
-(void)finish {@autoreleasepool{
 if(self.finished)return;self.finished=YES;
 printf("RESULT desktop-observation failures=%ld\n",(long)self.failures);fflush(stdout);
 // The actual production Wails delegate receives close and runs production
 // provider cleanup; the app owner subsequently cancels and joins its daemon.
#ifdef OTTO_DESKTOP_ROLES_PROBE
 for(NSMenuItem *top in NSApp.mainMenu.itemArray){NSMenuItem *quit=[top.submenu itemWithTitle:@"Quit Otto"];if(quit){[top.submenu performActionForItemAtIndex:[top.submenu indexOfItem:quit]];return;}}
#endif
 
#ifdef OTTO_DESKTOP_WINDOWS_PROBE
 if(self.secondaryWindows.count){for(NSMenuItem *top in NSApp.mainMenu.itemArray){NSMenuItem *quit=[top.submenu itemWithTitle:@"Quit Otto"];if(quit){[top.submenu performActionForItemAtIndex:[top.submenu indexOfItem:quit]];return;}}}
#endif
 [self.window performClose:nil];
}}
-(void)network {@autoreleasepool{
 NSString *script=@"(async()=>{const p=window.__ottoDesktopObservation;try{const c=await window.__OTTO_NATIVE__.context();p.context=c.label==='main'&&c.owner===null&&/^http:\\/\\/127\\.0\\.0\\.1:[0-9]+$/.test(c.apiOrigin);const registry=await window.__OTTO_NATIVE__.invoke('windows_registry');p.registry=registry.length===1&&registry[0]==='main';const health=await fetch(c.apiOrigin+'/api/v1/health');p.http=health.ok&&(await health.json()).ok===true;const meta=await fetch(c.apiOrigin+'/api/v1/meta');p.meta=meta.ok&&(await meta.json()).needs_onboarding===true;const root=await fetch(c.apiOrigin+'/api/v1/onboarding/root',{method:'POST',headers:{'Content-Type':'application/json'},body:JSON.stringify({password:'Otto native isolated probe password 2026!',display_name:'Native isolated probe'})});if(!root.ok)throw Error('real root onboarding rejected');const login=await root.json();p.account=typeof login.token==='string'&&login.token.length>0;if(!p.account)throw Error('real root token missing');p.ws=await new Promise(resolve=>{const ws=new WebSocket(c.apiOrigin.replace(/^http/,'ws')+'/ws/events',['otto-bearer',login.token]);let finished=false;const done=v=>{if(finished)return;finished=true;clearTimeout(timer);ws.close();resolve(v)};const timer=setTimeout(()=>done(false),8000);ws.onopen=()=>ws.send(JSON.stringify({type:'subscribe',topics:[]}));ws.onmessage=e=>{try{const ack=JSON.parse(e.data);done(ack.type==='subscribe_ack'&&typeof ack.boot_id==='string')}catch{done(false)}};ws.onerror=()=>done(false);ws.onclose=()=>done(false)});}catch{p.failed=true}finally{p.done=true}})();void 0";
 [self.view evaluateJavaScript:script completionHandler:^(id value,NSError *error){@autoreleasepool{if(error){[self check:"actual-spa-network-script-started" passed:NO];[self finish];}else [self poll];}}];
}}
-(void)snapshot {@autoreleasepool{
 [self check:"native-channel-present-at-first-page-script" passed:YES];
 [self check:"actual-built-spa-onboarding-rendered" passed:YES];
 WKSnapshotConfiguration *config=[WKSnapshotConfiguration new];config.afterScreenUpdates=YES;
 [self.view takeSnapshotWithConfiguration:config completionHandler:^(NSImage *image,NSError *error){@autoreleasepool{
  BOOL saved=NO;
  if(image&&!error){NSBitmapImageRep *bitmap=[NSBitmapImageRep imageRepWithData:image.TIFFRepresentation];NSData *png=[bitmap representationUsingType:NSBitmapImageFileTypePNG properties:@{}];saved=[png writeToFile:self.output atomically:YES];}
  [self check:"host-wk-snapshot-saved-without-screen-capture" passed:saved];
  [self network];
 }}];
}}

#ifdef OTTO_DESKTOP_WINDOWS_PROBE
-(void)windowPoll {@autoreleasepool{
 WKWebView *secondary=self.secondaries[@"w2"];NSWindow *window=self.secondaryWindows[@"w2"];
 if(!secondary||!window){if(++self.windowAttempts>100){[self check:"new-window-creates-actual-secondary-native-objects" passed:NO];[self finish];return;}dispatch_after(dispatch_time(DISPATCH_TIME_NOW,50*NSEC_PER_MSEC),dispatch_get_main_queue(),^{@autoreleasepool{[self windowPoll];}});return;}
 [self check:"new-window-creates-actual-secondary-native-objects" passed:window!=self.window&&secondary!=self.view&&secondary.window==window];
 [self check:"secondary-native-controller-distinct" passed:secondary.configuration.userContentController!=self.view.configuration.userContentController];
 [self check:"secondary-shares-source-credential-store" passed:secondary.configuration.websiteDataStore==self.view.configuration.websiteDataStore];
 [self secondaryReady];
}}
-(void)diagnoseSecondary {@autoreleasepool{
 WKWebView *secondary=self.secondaries[@"w2"];
 [secondary evaluateJavaScript:@"({native:typeof window.__OTTO_NATIVE__,first:window.__ottoSecondaryBridgeAtStart===true,ready:document.readyState,dom:document.body?.children.length??0,url:location.origin+location.pathname,storedContext:typeof window.__ottoSecondaryContext})" completionHandler:^(id value,NSError *error){@autoreleasepool{
  fprintf(stderr,"secondary boundary diagnostic: %s; error: %s\n",[[value description]UTF8String],error?error.localizedDescription.UTF8String:"none");fflush(stderr);
  WKSnapshotConfiguration *snapshot=[WKSnapshotConfiguration new];snapshot.afterScreenUpdates=YES;
  [secondary takeSnapshotWithConfiguration:snapshot completionHandler:^(NSImage *image,NSError *error){@autoreleasepool{
   if(image&&!error){NSBitmapImageRep *bitmap=[NSBitmapImageRep imageRepWithData:image.TIFFRepresentation];NSData *png=[bitmap representationUsingType:NSBitmapImageFileTypePNG properties:@{}];[png writeToFile:[self.output stringByAppendingString:@"-secondary-failure.png"] atomically:YES];}
   [self finish];
  }}];
 }}];
}}
-(void)secondaryReady {@autoreleasepool{
 WKWebView *secondary=self.secondaries[@"w2"];
 [secondary evaluateJavaScript:@"({context:window.__ottoSecondaryContext,first:window.__ottoSecondaryBridgeAtStart===true,external:typeof window.webkit?.messageHandlers?.external,dom:document.body?.children.length??0})" completionHandler:^(id value,NSError *error){@autoreleasepool{
  NSDictionary *context=[value isKindOfClass:NSDictionary.class]?value[@"context"]:nil;
  if(![context isKindOfClass:NSDictionary.class]||[value[@"dom"]integerValue]==0){if(++self.windowAttempts>200){[self check:"secondary-actual-spa-context-ready" passed:NO];[self diagnoseSecondary];return;}dispatch_after(dispatch_time(DISPATCH_TIME_NOW,50*NSEC_PER_MSEC),dispatch_get_main_queue(),^{@autoreleasepool{[self secondaryReady];}});return;}
  [self check:"secondary-actual-spa-context-ready" passed:[context[@"label"]isEqual:@"w2"]&&context[@"owner"]==NSNull.null&&[value[@"dom"]integerValue]>0];
  [self check:"secondary-native-bridge-present-at-first-script" passed:[value[@"first"]boolValue]];
  [self check:"secondary-has-no-primary-wails-external-identity" passed:[value[@"external"]isEqual:@"undefined"]];
#ifdef OTTO_DESKTOP_LIFECYCLE_PROBE
  [self lifecycleStart];
#else
  [self finish];
#endif
 }}];
}}

#ifdef OTTO_DESKTOP_RESTORE_PROBE
-(BOOL)matchesPersisted:(NSString*)label window:(NSWindow*)window {
 NSDictionary *expected=nil;for(NSDictionary *candidate in self.expectedRegistry[@"windows"]){if([candidate[@"label"]isEqual:label]){expected=candidate;break;}}
 if(!expected||!window)return NO;
 NSRect actual=window.frame;double scale=window.backingScaleFactor,top=NSScreen.screens.count?NSMaxY(NSScreen.screens[0].frame):0;
 return fabs(actual.origin.x*scale-[expected[@"x"]doubleValue])<=2&&fabs((top-NSMaxY(actual))*scale-[expected[@"y"]doubleValue])<=2&&fabs(actual.size.width*scale-[expected[@"w"]doubleValue])<=2&&fabs(actual.size.height*scale-[expected[@"h"]doubleValue])<=2&&((window.styleMask&NSWindowStyleMaskFullScreen)!=0)==[expected[@"fullscreen"]boolValue];
}
-(void)restorePoll {@autoreleasepool{
 if(self.finished)return;
 if(++self.windowAttempts>400){[self check:"actual-relaunch-restores-real-spa-window-set-before-timeout" passed:NO];[self finish];return;}
 WKWebView *secondary=self.secondaries[@"w2"];NSWindow *window=self.secondaryWindows[@"w2"];
 if(!secondary||!window){dispatch_after(dispatch_time(DISPATCH_TIME_NOW,50*NSEC_PER_MSEC),dispatch_get_main_queue(),^{@autoreleasepool{[self restorePoll];}});return;}
 [self.view evaluateJavaScript:@"({context:window.__ottoPrimaryContext,login:document.body?.innerText.includes('Sign in to your development environment'),http:window.__ottoRestoreHTTP,registry:window.__ottoRestoreRegistry})" completionHandler:^(id primary,NSError *error){@autoreleasepool{
  [secondary evaluateJavaScript:@"({context:window.__ottoSecondaryContext,first:window.__ottoSecondaryBridgeAtStart,login:document.body?.innerText.includes('Sign in to your development environment')})" completionHandler:^(id second,NSError *secondError){@autoreleasepool{
   NSDictionary *firstContext=[primary isKindOfClass:NSDictionary.class]?primary[@"context"]:nil,*secondContext=[second isKindOfClass:NSDictionary.class]?second[@"context"]:nil;
   if(![firstContext isKindOfClass:NSDictionary.class]||![secondContext isKindOfClass:NSDictionary.class]||![primary[@"login"]boolValue]||![second[@"login"]boolValue]||![primary[@"http"]boolValue]||![primary[@"registry"]isKindOfClass:NSArray.class]){dispatch_after(dispatch_time(DISPATCH_TIME_NOW,50*NSEC_PER_MSEC),dispatch_get_main_queue(),^{@autoreleasepool{[self restorePoll];}});return;}
   [self check:"relaunch-restores-main-and-secondary-physical-frames" passed:[self matchesPersisted:@"main" window:self.window]&&[self matchesPersisted:@"w2" window:window]];
   [self check:"relaunch-recreates-actual-secondary-native-window" passed:window!=self.window&&secondary!=self.view&&secondary.window==window];
   [self check:"relaunch-main-and-secondary-real-login-rendered" passed:[primary[@"login"]boolValue]&&[second[@"login"]boolValue]];
   [self check:"relaunch-preserves-separate-native-contexts" passed:[firstContext[@"label"]isEqual:@"main"]&&[secondContext[@"label"]isEqual:@"w2"]&&firstContext[@"owner"]==NSNull.null&&secondContext[@"owner"]==NSNull.null];
   [self check:"relaunch-secondary-first-script-bridge" passed:[second[@"first"]boolValue]];
   NSArray *registry=primary[@"registry"];
   [self check:"relaunch-registry-matches-restored-native-objects" passed:registry.count==2&&[registry containsObject:@"main"]&&[registry containsObject:@"w2"]];
   [self check:"relaunch-keeps-real-root-account-and-new-owned-api" passed:[primary[@"http"]boolValue]&&[firstContext[@"apiOrigin"]isEqual:secondContext[@"apiOrigin"]]];
   [self.view takeSnapshotWithConfiguration:[WKSnapshotConfiguration new] completionHandler:^(NSImage *image,NSError *snapshotError){@autoreleasepool{
    BOOL saved=NO;if(image&&!snapshotError){NSBitmapImageRep *bitmap=[NSBitmapImageRep imageRepWithData:image.TIFFRepresentation];saved=[[bitmap representationUsingType:NSBitmapImageFileTypePNG properties:@{}]writeToFile:self.output atomically:YES];}
    [self check:"relaunch-real-login-wk-snapshot-saved" passed:saved];[self finish];
   }}];
  }}];
 }}];
}}
#endif

#ifdef OTTO_DESKTOP_LIFECYCLE_PROBE
-(NSMenuItem*)fileItem:(NSString*)title{return [[NSApp.mainMenu itemWithTitle:@"File"].submenu itemWithTitle:title];}
-(void)clickFile:(NSString*)title{@autoreleasepool{NSMenu *file=[NSApp.mainMenu itemWithTitle:@"File"].submenu;NSMenuItem *item=[file itemWithTitle:title];if(item)[file performActionForItemAtIndex:[file indexOfItem:item]];}}
-(void)lifecycleLater{@autoreleasepool{dispatch_after(dispatch_time(DISPATCH_TIME_NOW,50*NSEC_PER_MSEC),dispatch_get_main_queue(),^{@autoreleasepool{[self lifecyclePoll];}});}}
-(NSDictionary*)physicalFrame:(NSWindow*)window label:(NSString*)label{
 NSRect rect=window.frame;double scale=window.backingScaleFactor,top=NSScreen.screens.count?NSMaxY(NSScreen.screens[0].frame):0;
 return @{@"label":label,@"x":@(llround(rect.origin.x*scale)),@"y":@(llround((top-NSMaxY(rect))*scale)),@"w":@(llround(rect.size.width*scale)),@"h":@(llround(rect.size.height*scale)),@"fullscreen":@((BOOL)((window.styleMask&NSWindowStyleMaskFullScreen)!=0))};
}
-(void)lifecycleStart {@autoreleasepool{
 NSEventModifierFlags mask=NSEventModifierFlagCommand|NSEventModifierFlagShift|NSEventModifierFlagControl|NSEventModifierFlagOption;
 NSMenuItem *create=[self fileItem:@"New Window"],*tab=[self fileItem:@"Close Tab"],*close=[self fileItem:@"Close Window"];
 [self check:"source-native-new-window-and-close-accelerators" passed:[create.keyEquivalent isEqual:@"n"]&&(create.keyEquivalentModifierMask&mask)==(NSEventModifierFlagCommand|NSEventModifierFlagShift)&&[tab.keyEquivalent isEqual:@"w"]&&(tab.keyEquivalentModifierMask&mask)==NSEventModifierFlagCommand&&[close.keyEquivalent isEqual:@"w"]&&(close.keyEquivalentModifierMask&mask)==(NSEventModifierFlagCommand|NSEventModifierFlagShift)];
 NSString *listen=@"window.__ottoFocusedMenus=[];window.__OTTO_NATIVE__.listen('otto://menu',id=>window.__ottoFocusedMenus.push(id));";
 [self.view evaluateJavaScript:listen completionHandler:^(id value,NSError *error){@autoreleasepool{[self.secondaries[@"w2"]evaluateJavaScript:listen completionHandler:^(id value,NSError *error){@autoreleasepool{
  [self.secondaryWindows[@"w2"]makeKeyAndOrderFront:nil];[NSApp activateIgnoringOtherApps:YES];[self.secondaryWindows[@"w2"]makeFirstResponder:self.secondaries[@"w2"]];[self clickFile:@"Close Tab"];self.lifecycleStage=1;[self lifecycleLater];
 }}];}}];
}}
-(void)lifecyclePoll {@autoreleasepool{
 if(self.finished)return;
 if(++self.lifecycleAttempts>500){[self check:"actual-window-lifecycle-completed-before-timeout" passed:NO];[self finish];return;}
 if(self.lifecycleStage==1){
  [self.view evaluateJavaScript:@"window.__ottoFocusedMenus" completionHandler:^(id main,NSError *error){@autoreleasepool{[self.secondaries[@"w2"]evaluateJavaScript:@"window.__ottoFocusedMenus" completionHandler:^(id second,NSError *error){@autoreleasepool{
   if(![second isKindOfClass:NSArray.class]||![second containsObject:@"close-tab"]){[self lifecycleLater];return;}
   [self check:"native-close-tab-targets-only-actual-focused-window" passed:[main isKindOfClass:NSArray.class]&&[main count]==0&&[second count]==1];
   [self clickFile:@"Close Window"];self.lifecycleStage=2;[self lifecycleLater];
  }}];}}];return;
 }
 if(self.lifecycleStage==2){
  if(self.secondaryWindows[@"w2"].visible){[self lifecycleLater];return;}
  [self check:"native-nonlast-close-keeps-primary-alive" passed:self.window.visible];
  [self.secondaries[@"w2"]evaluateJavaScript:@"window.__OTTO_NATIVE__._isClosed()&&typeof window.webkit?.messageHandlers?.otto==='undefined'" completionHandler:^(id closed,NSError *error){@autoreleasepool{
   [self check:"native-closed-secondary-revokes-document-and-channel" passed:!error&&[closed boolValue]];
   [self.view evaluateJavaScript:@"window.__OTTO_NATIVE__.invoke('windows_registry').then(v=>window.__ottoAfterCloseRegistry=v);void 0" completionHandler:^(id value,NSError *error){@autoreleasepool{self.lifecycleStage=3;[self lifecycleLater];}}];
  }}];return;
 }
 if(self.lifecycleStage==3){
  [self.view evaluateJavaScript:@"window.__ottoAfterCloseRegistry" completionHandler:^(id registry,NSError *error){@autoreleasepool{
   if(![registry isKindOfClass:NSArray.class]){[self lifecycleLater];return;}
   [self check:"registry-forgets-closed-native-window" passed:[registry count]==1&&[registry[0]isEqual:@"main"]];
   [self clickFile:@"New Window"];self.lifecycleStage=4;[self lifecycleLater];
  }}];return;
 }
 if(self.lifecycleStage==4){
  WKWebView *view=self.secondaries[@"w3"];NSWindow *window=self.secondaryWindows[@"w3"];
  if(!view||!window){[self lifecycleLater];return;}
  [view evaluateJavaScript:@"window.__ottoSecondaryContext?.label==='w3'&&document.body.children.length>0" completionHandler:^(id ready,NSError *error){@autoreleasepool{
   if(error||![ready boolValue]){[self lifecycleLater];return;}
   [self check:"new-window-never-reuses-closed-native-label" passed:window!=self.secondaryWindows[@"w2"]&&view!=self.secondaries[@"w2"]];
   self.expectedQuitFrame=[self physicalFrame:window label:@"w3"];
   [view evaluateJavaScript:@"(async()=>{try{await window.__OTTO_NATIVE__.invoke('pane_open',{route:'home',bounds:{x:400,y:80,width:450,height:500}});const state=await window.__OTTO_NATIVE__.invoke('pane_detach',{pane:'primary'});window.__ottoLifecyclePane=state.mode}catch{window.__ottoLifecyclePane='error'}})();void 0" completionHandler:^(id value,NSError *error){@autoreleasepool{self.lifecycleStage=5;[self lifecycleLater];}}];
  }}];return;
 }
 if(self.lifecycleStage==5){
  [self.secondaries[@"w3"]evaluateJavaScript:@"window.__ottoLifecyclePane" completionHandler:^(id mode,NSError *error){@autoreleasepool{
   if(!mode||mode==NSNull.null){[self lifecycleLater];return;}
   [self check:"production-secondary-real-pane-detaches-primary" passed:[mode isEqual:@"primary"]];
   [self.secondaryWindows[@"w3"]makeKeyAndOrderFront:nil];[self.secondaryWindows[@"w3"]makeFirstResponder:self.secondaries[@"w3"]];[self clickFile:@"Close Window"];self.lifecycleStage=6;[self lifecycleLater];
  }}];return;
 }
 if(self.lifecycleStage==6){
  [self.secondaries[@"w3"]evaluateJavaScript:@"window.__OTTO_NATIVE__.invoke('pane_state').then(v=>window.__ottoLifecycleReturned=v?.mode);void 0" completionHandler:^(id value,NSError *error){@autoreleasepool{
   [self.secondaries[@"w3"]evaluateJavaScript:@"window.__ottoLifecycleReturned" completionHandler:^(id mode,NSError *error){@autoreleasepool{
    if(![mode isEqual:@"attached"]){[self lifecycleLater];return;}
    [self check:"source-close-window-consults-pane-return-before-registry" passed:self.secondaryWindows[@"w3"].visible];
    [self.secondaries[@"w3"]evaluateJavaScript:@"window.__OTTO_NATIVE__.invoke('pane_detach',{pane:'primary'}).then(v=>window.__ottoLifecycleQuitPane=v.mode);void 0" completionHandler:^(id value,NSError *error){@autoreleasepool{self.lifecycleStage=7;[self lifecycleLater];}}];
   }}];
  }}];return;
 }
 if(self.lifecycleStage==7){
  [self.secondaries[@"w3"]evaluateJavaScript:@"window.__ottoLifecycleQuitPane" completionHandler:^(id mode,NSError *error){@autoreleasepool{
   if(![mode isEqual:@"primary"]){[self lifecycleLater];return;}
   NSData *data=[NSJSONSerialization dataWithJSONObject:self.expectedQuitFrame options:NSJSONWritingPrettyPrinted error:nil];
   [self check:"pane-quit-original-frame-oracle-saved" passed:[data writeToFile:[self.output stringByAppendingString:@".expected-quit.json"] atomically:YES]];
   [self.window makeKeyAndOrderFront:nil];[self.window makeFirstResponder:self.view];[self clickFile:@"Close Window"];self.lifecycleStage=8;[self lifecycleLater];
  }}];return;
 }
 if(self.lifecycleStage==8){
  if(self.window.visible){[self lifecycleLater];return;}
  [self check:"closing-primary-keeps-secondary-and-native-loop-alive" passed:self.secondaryWindows[@"w3"].visible];
  [self.view evaluateJavaScript:@"window.__OTTO_NATIVE__._isClosed()&&typeof window.webkit?.messageHandlers?.otto==='undefined'" completionHandler:^(id value,NSError *error){@autoreleasepool{
   [self check:"closed-primary-native-document-lease-revoked" passed:!error&&[value boolValue]];
   self.closedPrimaryView=self.view;self.closedPrimaryWindow=self.window;self.view=nil;self.window=nil;
   self.lifecycleStage=9;[self lifecycleLater];
  }}];return;
 }
 if(self.lifecycleStage==9){
  fprintf(stderr,"closed primary ownership diagnostic: viewAlive=%d windowAlive=%d releasedWhenClosed=%d viewAttached=%d\n",self.closedPrimaryView!=nil,self.closedPrimaryWindow!=nil,self.closedPrimaryWindow.releasedWhenClosed,self.closedPrimaryView.window!=nil);fprintf(stderr,"closed primary retain diagnostic: view=%ld window=%ld\n",self.closedPrimaryView?(long)CFGetRetainCount((__bridge CFTypeRef)self.closedPrimaryView):0,self.closedPrimaryWindow?(long)CFGetRetainCount((__bridge CFTypeRef)self.closedPrimaryWindow):0);fflush(stderr);
  [self check:"closed-primary-native-objects-released-while-app-survives" passed:self.closedPrimaryView==nil&&self.closedPrimaryWindow==nil];
  [self clickFile:@"New Window"];self.lifecycleStage=10;[self lifecycleLater];return;
 }
 if(self.lifecycleStage==10){
  WKWebView *view=self.secondaries[@"w4"];
  if(!view){[self lifecycleLater];return;}
  [view evaluateJavaScript:@"window.__ottoSecondaryContext?.label==='w4'&&document.body.innerText.includes('Sign in to your development environment')" completionHandler:^(id ready,NSError *error){@autoreleasepool{
   if(error||![ready boolValue]){[self lifecycleLater];return;}
   [self check:"real-spa-assets-and-bridge-survive-primary-close" passed:YES];[self finish];
  }}];return;
 }
}}
#endif
-(void)windowChecks {@autoreleasepool{
 NSMenu *file=[NSApp.mainMenu itemWithTitle:@"File"].submenu;
 NSMenuItem *create=[file itemWithTitle:@"New Window"];
 [self check:"source-file-menu-has-real-new-window-action" passed:create!=nil&&create.action!=NULL];
 if(!create){[self finish];return;}
 [file performActionForItemAtIndex:[file indexOfItem:create]];[self windowPoll];
}}
#endif
-(void)poll {@autoreleasepool{
 if(self.finished)return;
 if(++self.attempts>180){[self check:"actual-spa-observation-completed-before-timeout" passed:NO];[self finish];return;}
 [self.view evaluateJavaScript:@"(()=>{const p=window.__ottoDesktopObservation;return p?{first:p.first,onboarding:!!document.querySelector('h1')&&document.body.innerText.includes('Welcome to Otto')&&Array.from(document.querySelectorAll('button')).some(b=>b.textContent.trim()==='Get started'),done:!!p.done,context:!!p.context,registry:!!p.registry,http:!!p.http,meta:!!p.meta,account:!!p.account,ws:!!p.ws}:null})()" completionHandler:^(id value,NSError *error){@autoreleasepool{
  if([value isKindOfClass:NSDictionary.class]){
   NSDictionary *result=value;
   if([result[@"done"] boolValue]){
    [self check:"native-owned-primary-context" passed:[result[@"context"] boolValue]];
    [self check:"actual-primary-registry-native-bridge" passed:[result[@"registry"] boolValue]];
    [self check:"actual-wk-to-owned-daemon-health" passed:[result[@"http"] boolValue]];
    [self check:"actual-wk-to-owned-daemon-onboarding-meta" passed:[result[@"meta"] boolValue]];
    [self check:"actual-isolated-root-account-created" passed:[result[@"account"] boolValue]];
    [self check:"actual-authenticated-events-subscribe-ack" passed:[result[@"ws"] boolValue]];
    
#ifdef OTTO_DESKTOP_ROLES_PROBE
    otto_desktop_roles_begin((__bridge void*)self.window,(__bridge void*)self.view);
#elif defined(OTTO_DESKTOP_WINDOWS_PROBE)
    [self windowChecks];
#else
    [self finish];
#endif
    return;
   }
   if(!self.running&&[result[@"first"] boolValue]&&[result[@"onboarding"] boolValue]){self.running=YES;[self snapshot];return;}
  }
  dispatch_after(dispatch_time(DISPATCH_TIME_NOW,250*NSEC_PER_MSEC),dispatch_get_main_queue(),^{@autoreleasepool{[self poll];}});
 }}];
}}
@end
void otto_desktop_probe_start(void *window,void *view,const char *output){@autoreleasepool{
 if(!NSThread.isMainThread||!window||!view||!output){printf("FAIL native-desktop-observation-attachment\n");fflush(stdout);return;}
 observation=[OttoDesktopObservation new];observation.secondaries=[NSMutableDictionary dictionary];observation.secondaryWindows=[NSMutableDictionary dictionary];observation.window=(__bridge NSWindow*)window;observation.view=(__bridge WKWebView*)view;observation.output=[NSString stringWithUTF8String:output];
 // Added after the real bridge's document-start script, before initial load.
 // This captures presence at document start rather than after the UI loads.
 WKUserScript *first=[[WKUserScript alloc]initWithSource:@"window.__ottoDesktopObservation={first:typeof window.__OTTO_NATIVE__==='object'&&typeof window.__OTTO_NATIVE__.context==='function'};if(window.__OTTO_NATIVE__){window.__OTTO_NATIVE__.context().then(c=>window.__ottoPrimaryContext=c);}" injectionTime:WKUserScriptInjectionTimeAtDocumentStart forMainFrameOnly:YES];
 [observation.view.configuration.userContentController addUserScript:first];
#ifdef OTTO_DESKTOP_RESTORE_PROBE
 WKUserScript *restore=[[WKUserScript alloc]initWithSource:@"(async()=>{try{const c=await window.__OTTO_NATIVE__.context();const health=await fetch(c.apiOrigin+'/api/v1/health');const meta=await fetch(c.apiOrigin+'/api/v1/meta');window.__ottoRestoreHTTP=health.ok&&(await health.json()).ok===true&&meta.ok&&(await meta.json()).needs_onboarding===false;window.__ottoRestoreRegistry=await window.__OTTO_NATIVE__.invoke('windows_registry')}catch{window.__ottoRestoreHTTP=false}})();" injectionTime:WKUserScriptInjectionTimeAtDocumentStart forMainFrameOnly:YES];
 [observation.view.configuration.userContentController addUserScript:restore];
#endif

 __weak OttoDesktopObservation *weak=observation;
 dispatch_after(dispatch_time(DISPATCH_TIME_NOW,90*NSEC_PER_SEC),dispatch_get_main_queue(),^{@autoreleasepool{OttoDesktopObservation *strong=weak;if(strong&&!strong.finished){[strong check:"actual-desktop-observation-owned-watchdog" passed:NO];[strong finish];}}});
 dispatch_after(dispatch_time(DISPATCH_TIME_NOW,250*NSEC_PER_MSEC),dispatch_get_main_queue(),^{@autoreleasepool{
#ifdef OTTO_DESKTOP_RESTORE_PROBE
 [observation restorePoll];
#else
 [observation poll];
#endif
 }});
}}

void otto_desktop_probe_secondary(const char *label,void *window,void *view){@autoreleasepool{
 if(!observation||!NSThread.isMainThread)return;
#ifdef OTTO_DESKTOP_SNIPS_PROBE
 // This additive role/bar fixture never uses the old window/lifecycle maps.
 // Keep native editor observations weak so the observer cannot fake a leak.
 otto_desktop_snips_created(label,window,view);return;
#endif
 NSString *name=[NSString stringWithUTF8String:label];observation.secondaries[name]=(__bridge WKWebView*)view;observation.secondaryWindows[name]=(__bridge NSWindow*)window;
 WKUserScript *first=[[WKUserScript alloc]initWithSource:@"window.__ottoSecondaryBridgeAtStart=typeof window.__OTTO_NATIVE__==='object';if(window.__OTTO_NATIVE__){window.__OTTO_NATIVE__.context().then(context=>{window.__ottoSecondaryContext={label:context.label,owner:context.owner,apiOrigin:context.apiOrigin}},()=>{window.__ottoSecondaryContextError='rejected'});}" injectionTime:WKUserScriptInjectionTimeAtDocumentStart forMainFrameOnly:YES];
 [observation.secondaries[name].configuration.userContentController addUserScript:first];
}}

void otto_desktop_probe_registry(const char *raw){@autoreleasepool{
 if(!observation||!NSThread.isMainThread||!raw)return;
 NSData *data=[[NSString stringWithUTF8String:raw]dataUsingEncoding:NSUTF8StringEncoding];id value=[NSJSONSerialization JSONObjectWithData:data options:0 error:nil];if([value isKindOfClass:NSDictionary.class])observation.expectedRegistry=value;
}}

#ifdef OTTO_DESKTOP_ROLES_PROBE
void otto_desktop_role_check(const char *name,int passed){@autoreleasepool{[observation check:name passed:passed!=0];}}
void otto_desktop_roles_finish(void){@autoreleasepool{[observation finish];}}
#endif
