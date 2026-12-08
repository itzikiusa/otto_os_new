//go:build darwin && cgo && otto_native_roles_probe
#import <Cocoa/Cocoa.h>
#import <WebKit/WebKit.h>
#import <stdio.h>
extern void ottoWindowsRolesProbeReport(char*,int);
extern int ottoWindowsRolesProbeCreate(void);
extern int ottoWindowsRolesProbeAction(char*,char*,char*);
extern int ottoWindowsRolesProbeInventory(void);
extern int ottoWindowsRolesProbeDownloadRequests(void);
extern void ottoWindowsRolesProbeDownloadMode(void);
static void check(NSString *name,BOOL passed){ottoWindowsRolesProbeReport((char*)name.UTF8String,passed);}

// The recorder invokes the installed production navigation delegate unchanged;
// it only observes actual WebKit decision callbacks for the controlled requests.
@interface OttoRoleNavigationRecorder:NSObject<WKNavigationDelegate>
@property(strong)id<WKNavigationDelegate> original;
@property NSUInteger actionDenials;
@property NSUInteger responseDenials;
@end
@implementation OttoRoleNavigationRecorder
-(BOOL)respondsToSelector:(SEL)selector{return [super respondsToSelector:selector]||[self.original respondsToSelector:selector];}
-(id)forwardingTargetForSelector:(SEL)selector{return [self.original respondsToSelector:selector]?self.original:[super forwardingTargetForSelector:selector];}
-(void)webView:(WKWebView*)view decidePolicyForNavigationAction:(WKNavigationAction*)action decisionHandler:(void(^)(WKNavigationActionPolicy))decision{@autoreleasepool{
 [self.original webView:view decidePolicyForNavigationAction:action decisionHandler:^(WKNavigationActionPolicy policy){@autoreleasepool{if(policy==WKNavigationActionPolicyCancel)self.actionDenials++;decision(policy);}}];
}}
-(void)webView:(WKWebView*)view decidePolicyForNavigationResponse:(WKNavigationResponse*)response decisionHandler:(void(^)(WKNavigationResponsePolicy))decision{@autoreleasepool{
 [self.original webView:view decidePolicyForNavigationResponse:response decisionHandler:^(WKNavigationResponsePolicy policy){@autoreleasepool{if(policy==WKNavigationResponsePolicyCancel)self.responseDenials++;decision(policy);}}];
}}
@end
@interface OttoRoleWeakObjects:NSObject
@property(weak)NSWindow *window;
@property(weak)WKWebView *view;
@end
@implementation OttoRoleWeakObjects @end
@interface OttoRoleObservation:NSObject
@property(strong)NSWindow *primary;
@property(strong)WKWebView *primaryView;
@property(strong)NSMutableDictionary<NSString*,NSWindow*> *windows;
@property(strong)NSMutableDictionary<NSString*,WKWebView*> *views;
@property(strong)NSMutableDictionary<NSString*,OttoRoleNavigationRecorder*> *recorders;
@property(strong)NSMutableArray<OttoRoleWeakObjects*> *closed;
@property(copy)NSString *invitationURL;
@property NSUInteger attempts;
@property BOOL finished;
-(void)start;
@end
static OttoRoleObservation *observation;
@implementation OttoRoleObservation
-(void)later:(void(^)(void))block{@autoreleasepool{dispatch_after(dispatch_time(DISPATCH_TIME_NOW,100*NSEC_PER_MSEC),dispatch_get_main_queue(),^{@autoreleasepool{block();}});}}
-(void)finish{@autoreleasepool{if(self.finished)return;self.finished=YES;ottoWindowsRolesProbeReport("complete",1);}}
-(void)expect:(NSString*)script view:(WKWebView*)view name:(NSString*)name then:(void(^)(void))next{@autoreleasepool{
 [view evaluateJavaScript:script completionHandler:^(id value,NSError *error){@autoreleasepool{
  if(!error&&[value boolValue]){check(name,YES);self.attempts=0;next();return;}
  if(++self.attempts>100){check(name,NO);[self finish];return;}
  [self later:^{@autoreleasepool{[self expect:script view:view name:name then:next];}}];
 }}];
}}
-(void)start{@autoreleasepool{
 if(!ottoWindowsRolesProbeCreate()){check(@"actual-role-native-creation",NO);[self finish];return;}
 check(@"actual-role-native-creation",self.windows.count==4&&self.views.count==4);
 check(@"actual-role-inventory-keeps-host-room-and-popout-only",ottoWindowsRolesProbeInventory()!=0);
 WKWebView *popout=self.views[@"popout-1"],*hosted=self.views[@"host-room-1"],*remote=self.views[@"room-1"],*tray=self.views[@"otto-tray"];
 check(@"role-actual-objects-distinct",popout!=hosted&&hosted!=remote&&remote!=tray&&popout.window!=hosted.window&&hosted.window!=remote.window&&remote.window!=tray.window);
 check(@"role-local-controllers-distinct",popout.configuration.userContentController!=hosted.configuration.userContentController&&hosted.configuration.userContentController!=tray.configuration.userContentController&&tray.configuration.userContentController!=self.primaryView.configuration.userContentController);
 check(@"role-local-shared-credential-store",popout.configuration.websiteDataStore==self.primaryView.configuration.websiteDataStore&&hosted.configuration.websiteDataStore==self.primaryView.configuration.websiteDataStore&&tray.configuration.websiteDataStore==self.primaryView.configuration.websiteDataStore);
 check(@"invitation-fresh-nonpersistent-data-store",!remote.configuration.websiteDataStore.persistent&&remote.configuration.websiteDataStore!=self.primaryView.configuration.websiteDataStore);
 check(@"invitation-no-owned-asset-scheme",[remote.configuration urlSchemeHandlerForURLScheme:@"wails"]==nil);
 check(@"invitation-no-native-userscripts",remote.configuration.userContentController.userScripts.count==0);
 NSWindow *panel=self.windows[@"otto-tray"];
 check(@"tray-actual-nonactivating-panel",[panel isKindOfClass:NSPanel.class]&&(panel.styleMask&NSWindowStyleMaskNonactivatingPanel)&&panel.canBecomeKeyWindow&&!panel.canBecomeMainWindow);
 check(@"tray-panel-hidden-until-shown",!panel.visible&&llround(panel.contentView.bounds.size.width)==360&&llround(panel.contentView.bounds.size.height)==520);
 check(@"tray-panel-native-level-and-spaces",panel.level==NSStatusWindowLevel&&(panel.collectionBehavior&NSWindowCollectionBehaviorCanJoinAllSpaces)&&(panel.collectionBehavior&NSWindowCollectionBehaviorFullScreenAuxiliary));
 [self expect:@"window.__roleFirst===true&&window.__roleContext?.label==='popout-1'&&window.__OTTO_POPOUT__?.title==='Owned role fixture'&&typeof window.webkit?.messageHandlers?.external==='undefined'" view:popout name:@"popout-local-first-script-and-display-metadata" then:^{@autoreleasepool{
 [self expect:@"window.__roleFirst===true&&window.__roleContext?.label==='host-room-1'&&typeof window.webkit?.messageHandlers?.external==='undefined'" view:hosted name:@"hosted-room-local-first-script-and-native-identity" then:^{@autoreleasepool{
 [self expect:@"window.__roleFirst===true&&window.__roleContext?.label==='otto-tray'" view:tray name:@"tray-hidden-spa-native-context-ready" then:^{@autoreleasepool{
 [self expect:@"document.body?.textContent.includes('remote owned room')&&typeof window.__OTTO_NATIVE__==='undefined'&&typeof window.webkit?.messageHandlers?.otto==='undefined'&&typeof window.webkit?.messageHandlers?.external==='undefined'" view:remote name:@"invitation-real-remote-page-unprivileged" then:^{@autoreleasepool{[self navigation];}}];
 }}];}}];}}];
}}
-(void)navigation{@autoreleasepool{
 WKWebView *hosted=self.views[@"host-room-1"],*remote=self.views[@"room-1"];
 self.invitationURL=remote.URL.absoluteString;
 check(@"hosted-room-navigation-task",ottoWindowsRolesProbeAction("navigate","host-room-1",(char*)self.invitationURL.UTF8String)!=0);
 NSURLComponents *wrong=[NSURLComponents componentsWithURL:remote.URL resolvingAgainstBaseURL:NO];wrong.fragment=@"/room/other";
 check(@"invitation-navigation-task",ottoWindowsRolesProbeAction("navigate","room-1",(char*)wrong.string.UTF8String)!=0);
 [self later:^{@autoreleasepool{
  check(@"hosted-room-real-remote-navigation-denied",self.recorders[@"host-room-1"].actionDenials>0&&[hosted.URL.fragment isEqual:@"/room-host/room_1"]);
  fprintf(stderr,"role invitation action diagnostic: denied=%lu sameOriginal=%d otherRoom=%d\n",(unsigned long)self.recorders[@"room-1"].actionDenials,[remote.URL.absoluteString isEqual:self.invitationURL],[remote.URL.fragment isEqual:@"/room/other"]);fflush(stderr);
  // Source wry uses this same WebKit action policy. On this OS a fragment
  // may already be reflected in URL even when the action callback cancels it.
  // Keep that failed original observation explicit; do not invent a stronger
  // KVO/history guard and call it source parity.
  fprintf(stderr,"SOURCE_PARITY_OBSERVATION invitation-fragment-committed-despite-policy-cancel=%d\n",[remote.URL.fragment isEqual:@"/room/other"]&&self.recorders[@"room-1"].actionDenials>0);fflush(stderr);
  [self networkRoomDenial];
 }}];
}}
-(void)networkRoomDenial{@autoreleasepool{
 WKWebView *remote=self.views[@"room-1"];
 NSString *before=remote.URL.absoluteString;NSUInteger deniedBefore=self.recorders[@"room-1"].actionDenials;
 NSURLComponents *network=[NSURLComponents componentsWithURL:remote.URL resolvingAgainstBaseURL:NO];network.query=@"role-probe=1";network.fragment=@"/room/other";
 check(@"invitation-real-network-navigation-task",ottoWindowsRolesProbeAction("navigate","room-1",(char*)network.string.UTF8String)!=0);
 [self later:^{@autoreleasepool{
  check(@"invitation-real-network-other-room-navigation-denied",self.recorders[@"room-1"].actionDenials>deniedBefore&&[remote.URL.absoluteString isEqual:before]);
  NSURLComponents *clean=[NSURLComponents componentsWithURL:remote.URL resolvingAgainstBaseURL:NO];clean.fragment=@"/room/room_1";
  check(@"invitation-clean-room-navigation-task",ottoWindowsRolesProbeAction("navigate","room-1",(char*)clean.string.UTF8String)!=0);
  [self expect:@"location.hash==='#/room/room_1'&&typeof window.__OTTO_NATIVE__==='undefined'" view:remote name:@"invitation-real-clean-room-navigation-allowed" then:^{@autoreleasepool{[self popupAndDownload];}}];
 }}];
}}
-(void)popupAndDownload{@autoreleasepool{
 WKWebView *remote=self.views[@"room-1"];
 remote.configuration.preferences.javaScriptCanOpenWindowsAutomatically=YES;
 NSUInteger nativeWindows=NSApp.windows.count;
 [self expect:@"window.open(location.href)===null" view:remote name:@"invitation-native-popup-denied" then:^{@autoreleasepool{
  check(@"invitation-no-popup-native-window",NSApp.windows.count==nativeWindows);
  // A hash-only loadRequest can avoid HTTP entirely, even with new headers.
  // Make the controlled origin return an attachment on the next real reload.
  ottoWindowsRolesProbeDownloadMode();
  [remote reloadFromOrigin];
  [self later:^{@autoreleasepool{
   if(self.recorders[@"room-1"].responseDenials==0){[self waitDownload];return;}
   [self downloadFinished];
  }}];
 }}];
}}
-(void)waitDownload{@autoreleasepool{
 if(self.recorders[@"room-1"].responseDenials>0){self.attempts=0;[self downloadFinished];return;}
 if(++self.attempts>100){fprintf(stderr,"role invitation download diagnostic: requests=%d responseDenials=%lu actionDenials=%lu\n",ottoWindowsRolesProbeDownloadRequests(),(unsigned long)self.recorders[@"room-1"].responseDenials,(unsigned long)self.recorders[@"room-1"].actionDenials);fflush(stderr);check(@"invitation-real-download-response-denied",NO);[self finish];return;}
 [self later:^{@autoreleasepool{[self waitDownload];}}];
}}
-(void)downloadFinished{@autoreleasepool{
 check(@"invitation-real-download-response-denied",ottoWindowsRolesProbeDownloadRequests()>0&&self.recorders[@"room-1"].responseDenials>0);
 [self expect:@"document.body?.textContent.includes('remote owned room')&&typeof window.__OTTO_NATIVE__==='undefined'" view:self.views[@"room-1"] name:@"invitation-still-unprivileged-after-download-denial" then:^{@autoreleasepool{[self closeRoles];}}];
}}
-(void)closeRoles{@autoreleasepool{
 for(NSString *label in self.windows.allKeys){
  OttoRoleWeakObjects *weak=[OttoRoleWeakObjects new];weak.window=self.windows[label];weak.view=self.views[label];[self.closed addObject:weak];
  check([@"actual-role-close-" stringByAppendingString:label],ottoWindowsRolesProbeAction("close",(char*)label.UTF8String,"")!=0);
  // Release only fixture recorder ownership, restoring the real delegate.
  self.views[label].navigationDelegate=self.recorders[label].original;
  self.recorders[label].original=nil;
 }
 [self.recorders removeAllObjects];[self.windows removeAllObjects];[self.views removeAllObjects];
 [self later:^{@autoreleasepool{
  BOOL released=YES;for(OttoRoleWeakObjects *objects in self.closed){if(objects.window||objects.view)released=NO;}
  check(@"all-closed-role-native-objects-released",released);
  [self expect:@"window.__roleContext?.label==='main'&&typeof window.__OTTO_NATIVE__==='object'" view:self.primaryView name:@"wails-primary-assets-and-bridge-survive-role-cleanup" then:^{@autoreleasepool{[self finish];}}];
 }}];
}}
@end
void otto_windows_roles_probe_created(const char *label,const char *role,void *window,void *view){@autoreleasepool{
 NSString *name=[NSString stringWithUTF8String:label];WKWebView *web=(__bridge WKWebView*)view;
 observation.windows[name]=(__bridge NSWindow*)window;observation.views[name]=web;
 OttoRoleNavigationRecorder *recorder=[OttoRoleNavigationRecorder new];recorder.original=web.navigationDelegate;observation.recorders[name]=recorder;web.navigationDelegate=recorder;
}}
void otto_windows_roles_probe_start(void *window,void *view){@autoreleasepool{
 observation=[OttoRoleObservation new];observation.primary=(__bridge NSWindow*)window;observation.primaryView=(__bridge WKWebView*)view;observation.windows=[NSMutableDictionary dictionary];observation.views=[NSMutableDictionary dictionary];observation.recorders=[NSMutableDictionary dictionary];observation.closed=[NSMutableArray array];
 dispatch_after(dispatch_time(DISPATCH_TIME_NOW,200*NSEC_PER_MSEC),dispatch_get_main_queue(),^{@autoreleasepool{[observation start];}});
}}
