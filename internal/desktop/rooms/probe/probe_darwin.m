//go:build darwin && cgo && otto_native_rooms_probe
#import <Cocoa/Cocoa.h>
#import <WebKit/WebKit.h>
#import <stdio.h>
extern void ottoRoomsProbeReport(char*,int);
extern int ottoRoomsProbeClose(char*);
static void check(NSString *name,BOOL passed){ottoRoomsProbeReport((char*)name.UTF8String,passed);}

@interface OttoRoomWeakObjects:NSObject
@property(weak)NSWindow *window;
@property(weak)WKWebView *view;
@end
@implementation OttoRoomWeakObjects @end
@interface OttoRoomCommandProbe:NSObject
@property(strong)NSWindow *primary;
@property(strong)WKWebView *primaryView;
@property(strong)NSMutableDictionary<NSString*,NSWindow*> *windows;
@property(strong)NSMutableDictionary<NSString*,WKWebView*> *views;
@property(strong)NSMutableArray<OttoRoomWeakObjects*> *closed;
@property(copy)NSString *origin;
@property NSUInteger attempts;
@property BOOL finished;
-(void)start;
@end
static OttoRoomCommandProbe *probe;
@implementation OttoRoomCommandProbe
-(void)later:(void(^)(void))block{@autoreleasepool{dispatch_after(dispatch_time(DISPATCH_TIME_NOW,100*NSEC_PER_MSEC),dispatch_get_main_queue(),^{@autoreleasepool{block();}});}}
-(void)finish{@autoreleasepool{if(self.finished)return;self.finished=YES;ottoRoomsProbeReport("complete",1);}}
-(void)expect:(NSString*)script view:(WKWebView*)view name:(NSString*)name then:(void(^)(void))next{@autoreleasepool{
 if(!view){check(name,NO);[self finish];return;}
 [view evaluateJavaScript:script completionHandler:^(id value,NSError *error){@autoreleasepool{
  if(!error&&[value boolValue]){check(name,YES);self.attempts=0;next();return;}
  if(++self.attempts>100){fprintf(stderr,"room command assertion %s: %s\n",name.UTF8String,error.localizedDescription.UTF8String?:"condition false");fflush(stderr);check(name,NO);
   if([name isEqual:@"hosted-context-rechecks-actual-native-fragment"]){
    fprintf(stderr,"hosted live native URL=%s\n",view.URL.absoluteString.UTF8String?:"nil");fflush(stderr);
    [view evaluateJavaScript:@"JSON.stringify({hash:location.hash,denied:window.wrongRouteDenied,callError:window.wrongRouteError??null,bridge:typeof window.__OTTO_NATIVE__})" completionHandler:^(id diagnostic,NSError *diagnosticError){@autoreleasepool{fprintf(stderr,"hosted live route diagnostic=%s error=%s\n",[diagnostic description].UTF8String?:"nil",diagnosticError.localizedDescription.UTF8String?:"none");fflush(stderr);[self finish];}}];return;
   }
   [self finish];return;}
  [self later:^{@autoreleasepool{[self expect:script view:view name:name then:next];}}];
 }}];
}}
-(void)run:(NSString*)script view:(WKWebView*)view then:(void(^)(void))next{@autoreleasepool{
 [view evaluateJavaScript:script completionHandler:^(id value,NSError *error){@autoreleasepool{
  if(error){fprintf(stderr,"room command driver JS: %s\n",error.localizedDescription.UTF8String);fflush(stderr);check(@"room-command-driver-evaluation",NO);[self finish];return;}
  next();
 }}];
}}
-(void)start{@autoreleasepool{
 [self expect:@"window.roomFirstScriptBridge===true&&window.roomNativeContext?.label==='main'" view:self.primaryView name:@"room-command-main-first-script-native-context" then:^{@autoreleasepool{
  NSData *json=[NSJSONSerialization dataWithJSONObject:@[self.origin] options:0 error:nil];
  NSString *array=[[NSString alloc]initWithData:json encoding:NSUTF8StringEncoding];
  NSString *script=[NSString stringWithFormat:@"window.fixtureOrigin=(%@)[0];window.step1=false;window.stepError=null;(async()=>{let denied=false;try{await __OTTO_NATIVE__.invoke('get_host_room_context')}catch(e){denied=true}if(!denied)throw Error('main received hosted context');const label=await __OTTO_NATIVE__.invoke('open_host_room_window',{origin:fixtureOrigin,credential:{room_id:'owned_room',member_id:'member_1',token:'fixture_original_0123456789'}});window.step1=label==='host-room-1';})().catch(e=>window.stepError=String(e));void 0",array];
  [self run:script view:self.primaryView then:^{@autoreleasepool{
   [self expect:@"window.step1===true&&!window.stepError" view:self.primaryView name:@"real-native-open-host-room-command-and-main-context-denial" then:^{@autoreleasepool{[self hostedReady];}}];
  }}];
 }}];
}}
-(void)hostedReady{@autoreleasepool{
 WKWebView *view=self.views[@"host-room-1"];
 check(@"hosted-command-created-real-distinct-native-objects",view&&view!=self.primaryView&&self.windows[@"host-room-1"]!=self.primary);
 if(!view){[self finish];return;}
 check(@"hosted-command-distinct-controller-shared-credentials",view.configuration.userContentController!=self.primaryView.configuration.userContentController&&view.configuration.websiteDataStore==self.primaryView.configuration.websiteDataStore);
 BOOL secretFree=![view.URL.absoluteString containsString:@"fixture_original"];
 for(WKUserScript *script in view.configuration.userContentController.userScripts){if([script.source containsString:@"fixture_original"]||[script.source containsString:@"member_1"])secretFree=NO;}
 check(@"hosted-credential-not-in-native-url-or-initialization-scripts",secretFree);
 [self expect:@"window.roomFirstScriptBridge===true&&window.roomNativeContext?.label==='host-room-1'&&window.roomNativeContext?.owner===null&&window.roomCredential?.origin!==undefined&&window.roomCredential?.credential.room_id==='owned_room'&&window.roomCredential?.credential.member_id==='member_1'&&window.roomCredential?.credential.token==='fixture_original_0123456789'&&!window.roomContextError" view:view name:@"hosted-first-document-real-native-context-and-credential" then:^{@autoreleasepool{[self duplicateOpen];}}];
}}
-(void)duplicateOpen{@autoreleasepool{
 [self run:@"window.step2=false;(async()=>{const labels=await Promise.all([1,2].map(n=>__OTTO_NATIVE__.invoke('open_host_room_window',{origin:fixtureOrigin,credential:{room_id:'owned_room',member_id:'replacement_'+n,token:'fixture_replacement_0123456789'}})));window.step2=labels.every(x=>x==='host-room-1');})().catch(e=>window.stepError=String(e));void 0" view:self.primaryView then:^{@autoreleasepool{
  [self expect:@"window.step2===true&&!window.stepError" view:self.primaryView name:@"real-concurrent-duplicate-hosted-open-reuses-existing-label" then:^{@autoreleasepool{
   check(@"real-concurrent-duplicate-hosted-open-keeps-single-native-view",self.views.count==1);
   [self run:@"window.originalRetained=false;__OTTO_NATIVE__.invoke('get_host_room_context').then(c=>window.originalRetained=c.credential.token==='fixture_original_0123456789'&&c.credential.member_id==='member_1').catch(e=>window.stepError=String(e));void 0" view:self.views[@"host-room-1"] then:^{@autoreleasepool{
    [self expect:@"window.originalRetained===true" view:self.views[@"host-room-1"] name:@"native-duplicate-open-preserves-original-credential" then:^{@autoreleasepool{[self wrongRoute];}}];
   }}];
  }}];
 }}];
}}
-(void)wrongRoute{@autoreleasepool{
 WKWebView *view=self.views[@"host-room-1"];
 // A normal hash navigation is actually blocked in this hosted view. Preserve
 // that positive source policy observation independently of context lookup.
 [self run:@"location.hash='/room-host/different_room';void 0" view:view then:^{@autoreleasepool{
  [self later:^{@autoreleasepool{
   BOOL blocked=[view.URL.fragment isEqual:@"/room-host/owned_room"];
   check(@"hosted-native-navigation-policy-blocks-wrong-fragment",blocked);
   if(!blocked){[self finish];return;}
   // History changes do not make a navigation request. The actual native URL
   // must nevertheless change before the sensitive command is challenged.
   [self run:@"history.replaceState(null,'','#/room-host/different_room');void 0" view:view then:^{@autoreleasepool{
    [self expect:@"location.hash==='#/room-host/different_room'" view:view name:@"hosted-history-mutation-js-url-precondition" then:^{@autoreleasepool{
     BOOL changed=[view.URL.fragment isEqual:@"/room-host/different_room"];
     check(@"hosted-history-mutation-actual-native-url-precondition",changed);
     if(!changed){[self finish];return;}
     [self wrongRouteContext];
    }}];
   }}];
  }}];
 }}];
}}
-(void)wrongRouteContext{@autoreleasepool{
 WKWebView *view=self.views[@"host-room-1"];
   [self run:@"window.wrongRouteDenied=false;__OTTO_NATIVE__.invoke('get_host_room_context').then(()=>window.wrongRouteDenied=false).catch(e=>{window.wrongRouteDenied=true;window.wrongRouteError=String(e)});void 0" view:view then:^{@autoreleasepool{
    [self expect:@"location.hash==='#/room-host/different_room'&&window.wrongRouteDenied===true" view:view name:@"hosted-context-rechecks-actual-native-fragment" then:^{@autoreleasepool{
     [self run:@"history.replaceState(null,'','#/room-host/owned_room');void 0" view:view then:^{@autoreleasepool{
      [self later:^{@autoreleasepool{
       [self run:@"window.restoredContext=false;__OTTO_NATIVE__.invoke('get_host_room_context').then(c=>window.restoredContext=c.credential.token==='fixture_original_0123456789');window.hostedOpenDenied=false;__OTTO_NATIVE__.invoke('open_host_room_window',{origin:window.roomCredential.origin,credential:{room_id:'other',member_id:'member',token:'fixture_0123456789012345'}}).catch(()=>window.hostedOpenDenied=true);void 0" view:view then:^{@autoreleasepool{
        [self expect:@"window.restoredContext===true&&window.hostedOpenDenied===true" view:view name:@"restored-native-route-context-and-hosted-caller-role-denial" then:^{@autoreleasepool{[self destroyAndReopen];}}];
       }}];
      }}];
     }}];
    }}];
   }}];
}}
-(void)closeRole:(NSString*)label{@autoreleasepool{
 OttoRoomWeakObjects *objects=[OttoRoomWeakObjects new];objects.window=self.windows[label];objects.view=self.views[label];[self.closed addObject:objects];
 check([@"real-room-command-close-" stringByAppendingString:label],ottoRoomsProbeClose((char*)label.UTF8String)!=0);
 [self.windows removeObjectForKey:label];[self.views removeObjectForKey:label];
}}
-(void)destroyAndReopen{@autoreleasepool{
 [self closeRole:@"host-room-1"];
 [self later:^{@autoreleasepool{
  [self run:@"window.step3=false;(async()=>{const label=await __OTTO_NATIVE__.invoke('open_host_room_window',{origin:fixtureOrigin,credential:{room_id:'owned_room',member_id:'member_2',token:'fixture_second_0123456789'}});window.step3=label==='host-room-2';})().catch(e=>window.stepError=String(e));void 0" view:self.primaryView then:^{@autoreleasepool{
   [self expect:@"window.step3===true&&!window.stepError" view:self.primaryView name:@"actual-destruction-clears-dedup-context-consumes-native-label" then:^{@autoreleasepool{
    [self expect:@"window.roomNativeContext?.label==='host-room-2'&&window.roomCredential?.credential.member_id==='member_2'&&window.roomCredential?.credential.token==='fixture_second_0123456789'" view:self.views[@"host-room-2"] name:@"recreated-host-room-receives-only-new-native-owned-context" then:^{@autoreleasepool{[self invitation];}}];
   }}];
  }}];
 }}];
}}
-(void)invitation{@autoreleasepool{
 [self run:@"window.step4=false;(async()=>{let denied=false;try{await __OTTO_NATIVE__.invoke('open_room_window',{url:'https://example.com/#/room/id/short'})}catch(e){denied=!String(e).includes('example.com')}if(!denied)throw Error('invalid invite or secret error');const label=await __OTTO_NATIVE__.invoke('open_room_window',{url:fixtureOrigin+'/#/room/owned_room/0123456789abcdef'});window.step4=label==='room-1';})().catch(e=>window.stepError=String(e));void 0" view:self.primaryView then:^{@autoreleasepool{
  [self expect:@"window.step4===true&&!window.stepError" view:self.primaryView name:@"real-open-invitation-command-validates-and-creates" then:^{@autoreleasepool{
   WKWebView *remote=self.views[@"room-1"];
   check(@"room-command-invitation-native-configuration-is-unprivileged",remote&&remote.configuration.userContentController.userScripts.count==0&&!remote.configuration.websiteDataStore.persistent&&[remote.configuration urlSchemeHandlerForURLScheme:@"wails"]==nil);
   [self expect:@"document.body?.textContent.includes('Unprivileged room fixture')&&typeof window.__OTTO_NATIVE__==='undefined'&&typeof window.webkit?.messageHandlers?.otto==='undefined'" view:remote name:@"room-command-real-invitation-has-no-native-bridge" then:^{@autoreleasepool{[self cleanup];}}];
  }}];
 }}];
}}
-(void)cleanup{@autoreleasepool{
 [self closeRole:@"host-room-2"];[self closeRole:@"room-1"];
 [self later:^{@autoreleasepool{
  BOOL released=YES;for(OttoRoomWeakObjects *item in self.closed){if(item.view||item.window)released=NO;}
  check(@"room-command-all-closed-native-objects-released",released);
  [self expect:@"window.roomNativeContext?.label==='main'&&typeof window.__OTTO_NATIVE__==='object'" view:self.primaryView name:@"main-native-bridge-survives-room-provider-lifecycle" then:^{@autoreleasepool{[self finish];}}];
 }}];
}}
@end
void otto_rooms_probe_created(const char *label,void *window,void *view){@autoreleasepool{
 NSString *name=[NSString stringWithUTF8String:label];probe.windows[name]=(__bridge NSWindow*)window;probe.views[name]=(__bridge WKWebView*)view;
}}
void otto_rooms_probe_start(void *window,void *view,const char *origin){@autoreleasepool{
 probe=[OttoRoomCommandProbe new];probe.primary=(__bridge NSWindow*)window;probe.primaryView=(__bridge WKWebView*)view;probe.origin=[NSString stringWithUTF8String:origin];probe.windows=[NSMutableDictionary dictionary];probe.views=[NSMutableDictionary dictionary];probe.closed=[NSMutableArray array];
 [probe later:^{@autoreleasepool{[probe start];}}];
}}
