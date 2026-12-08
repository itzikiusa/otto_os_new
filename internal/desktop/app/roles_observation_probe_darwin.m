//go:build darwin && cgo && otto_desktop_probe && otto_desktop_roles_probe
#import <Cocoa/Cocoa.h>
#import <WebKit/WebKit.h>
#import <stdio.h>
extern void otto_desktop_role_check(const char*,int);
extern void otto_desktop_roles_finish(void);
extern int ottoDesktopRoleShowTray(void);
#ifdef OTTO_DESKTOP_BAR_PROBE
static void ottoDesktopAppBarBegin(NSWindow*,WKWebView*);
#ifdef OTTO_DESKTOP_SNIPS_PROBE
extern void otto_desktop_snips_begin(void*,void*);
extern void otto_desktop_snips_role_created(const char*,void*,void*);
#endif
#endif

@interface OttoAppRoleObjects:NSObject
@property(weak)NSWindow *window;
@property(weak)WKWebView *view;
@property(copy)NSString *role;
@end
@implementation OttoAppRoleObjects @end
static NSMutableDictionary<NSString*,OttoAppRoleObjects*> *roleObjects;
@interface OttoAppRoleObservation:NSObject
@property(strong)NSWindow *main;
@property(strong)WKWebView *view;
@property NSUInteger attempts;
@property BOOL finished;
-(void)start;
@end
static OttoAppRoleObservation *roleObservation;
@implementation OttoAppRoleObservation
-(void)later:(void(^)(void))block{@autoreleasepool{dispatch_after(dispatch_time(DISPATCH_TIME_NOW,100*NSEC_PER_MSEC),dispatch_get_main_queue(),^{@autoreleasepool{block();}});}}
-(void)finish{@autoreleasepool{if(self.finished)return;self.finished=YES;otto_desktop_roles_finish();}}
-(void)check:(const char*)name passed:(BOOL)passed{@autoreleasepool{otto_desktop_role_check(name,passed);}}
-(void)expect:(NSString*)script view:(WKWebView*)view name:(const char*)name then:(void(^)(void))next{@autoreleasepool{
 if(!view){[self check:name passed:NO];[self finish];return;}
 [view evaluateJavaScript:script completionHandler:^(id value,NSError *error){@autoreleasepool{
  if(!error&&[value boolValue]){[self check:name passed:YES];self.attempts=0;next();return;}
  if(++self.attempts>100){fprintf(stderr,"app role assertion %s: %s\n",name,error.localizedDescription.UTF8String?:"condition false");fflush(stderr);[self check:name passed:NO];[self finish];return;}
  [self later:^{@autoreleasepool{[self expect:script view:view name:name then:next];}}];
 }}];
}}
-(void)start{@autoreleasepool{
 // Real private root account was created by the retained base observation.
 // Sign in through its actual endpoint; no bearer or successful auth provider
 // is manufactured. The token stays only in this private fixture's local store.
 NSString *script=@"window.__ottoRoles={done:false,login:false};(async()=>{const p=window.__ottoRoles;const c=await __OTTO_NATIVE__.context();const response=await fetch(c.apiOrigin+'/api/v1/auth/login',{method:'POST',headers:{'Content-Type':'application/json'},body:JSON.stringify({username:'root',password:'Otto native isolated probe password 2026!'})});if(!response.ok)throw Error('real role-fixture login failed');const login=await response.json();if(typeof login.token!=='string'||!login.token)throw Error('real role-fixture bearer absent');localStorage.setItem('otto_token',login.token);p.login=true;const calls=[['popout','open_popout',{route:'home',title:'Actual app popout'}],['hosted','open_host_room_window',{origin:c.apiOrigin,credential:{room_id:'native_fixture',member_id:'native_member',token:'native_fixture_token_0123456789'}}],['guest','open_room_window',{url:c.apiOrigin+'/#/room/native_fixture/0123456789abcdef'}],['trayInfo','tray_info',{}],['trayStatus','tray_set_status',{running:2,needsYou:1}],['trayHide','tray_popover_hide',{}],['openIn','open_in_otto',{route:'settings/appearance'}]];for(const [key,command,args] of calls){try{const value=await __OTTO_NATIVE__.invoke(command,args);p[key]=key==='trayInfo'?value.has_tray===true:key==='popout'?value==='popout-1':key==='hosted'?value==='host-room-1':key==='guest'?value==='room-1':true}catch{p[key]=false}}})().catch(()=>window.__ottoRoles.failed=true).finally(()=>window.__ottoRoles.done=true);void 0";
 [self.view evaluateJavaScript:script completionHandler:^(id value,NSError *error){@autoreleasepool{
  if(error){[self check:"actual-app-role-driver-started" passed:NO];[self finish];return;}[self pollCommands];
 }}];
}}
-(void)pollCommands{@autoreleasepool{
 [self.view evaluateJavaScript:@"window.__ottoRoles?.done?window.__ottoRoles:null" completionHandler:^(id result,NSError *error){@autoreleasepool{
  if(![result isKindOfClass:NSDictionary.class]){if(++self.attempts>200){[self check:"actual-app-role-commands-complete-before-watchdog" passed:NO];[self finish];return;}[self later:^{@autoreleasepool{[self pollCommands];}}];return;}
  NSDictionary *values=result;
  [self check:"actual-app-role-fixture-signs-in-to-owned-daemon" passed:[values[@"login"]boolValue]];
  NSArray *keys=@[@"popout",@"hosted",@"guest",@"trayInfo",@"trayStatus",@"trayHide",@"openIn"];
  NSArray *names=@[@"actual-app-registers-real-open-popout",@"actual-app-registers-real-open-host-room",@"actual-app-registers-real-open-room",@"actual-app-registers-real-tray-info",@"actual-app-registers-real-tray-status",@"actual-app-registers-real-tray-hide",@"actual-app-registers-real-open-in-otto"];
  BOOL all=[values[@"login"]boolValue];for(NSUInteger i=0;i<keys.count;i++){BOOL passed=[values[keys[i]]boolValue];[self check:[names[i]UTF8String]passed:passed];all&=passed;}
  if(!all){[self finish];return;}self.attempts=0;[self localViews];
 }}];
}}
-(void)localViews{@autoreleasepool{
 OttoAppRoleObjects *popout=roleObjects[@"popout-1"],*hosted=roleObjects[@"host-room-1"],*tray=roleObjects[@"otto-tray"],*guest=roleObjects[@"room-1"];
 BOOL objects=popout.window&&popout.view&&hosted.window&&hosted.view&&tray.window&&tray.view&&guest.window&&guest.view;
 [self check:"actual-app-role-commands-create-owned-native-objects" passed:objects];if(!objects){[self finish];return;}
 [self check:"actual-app-local-role-controllers-and-shared-local-store" passed:popout.view.configuration.userContentController!=self.view.configuration.userContentController&&hosted.view.configuration.userContentController!=popout.view.configuration.userContentController&&tray.view.configuration.userContentController!=hosted.view.configuration.userContentController&&popout.view.configuration.websiteDataStore==self.view.configuration.websiteDataStore&&hosted.view.configuration.websiteDataStore==self.view.configuration.websiteDataStore&&tray.view.configuration.websiteDataStore==self.view.configuration.websiteDataStore];
 [self check:"actual-app-guest-role-has-no-local-storage-or-script-configuration" passed:!guest.view.configuration.websiteDataStore.persistent&&guest.view.configuration.userContentController.userScripts.count==0&&[guest.view.configuration urlSchemeHandlerForURLScheme:@"wails"]==nil];
 [self expect:@"window.__ottoRoleFirst===true&&window.__ottoRoleContext?.label==='popout-1'&&window.__ottoRoleContext?.owner===null&&/^http:\\/\\/127\\.0\\.0\\.1:[0-9]+$/.test(window.__ottoRoleContext?.apiOrigin)&&window.__OTTO_POPOUT__?.title==='Actual app popout'&&!!localStorage.getItem('otto_token')&&document.getElementById('app')?.childElementCount>0" view:popout.view name:"actual-built-spa-popout-first-context-title-and-shared-signin-store" then:^{@autoreleasepool{
  [self hostedContext];
 }}];
}}
-(void)hostedContext{@autoreleasepool{
 WKWebView *hosted=roleObjects[@"host-room-1"].view;
 [self expect:@"window.__ottoRoleFirst===true&&window.__ottoRoleContext?.label==='host-room-1'&&document.getElementById('app')?.childElementCount>0" view:hosted name:"actual-built-spa-hosted-first-document-native-context" then:^{@autoreleasepool{
  [hosted evaluateJavaScript:@"window.__ottoRoleHostChecked=false;__OTTO_NATIVE__.invoke('get_host_room_context').then(c=>window.__ottoRoleHostChecked=c.origin===window.__ottoRoleContext.apiOrigin&&c.credential.room_id==='native_fixture'&&c.credential.member_id==='native_member'&&c.credential.token==='native_fixture_token_0123456789');void 0" completionHandler:^(id value,NSError *error){@autoreleasepool{
   [self expect:@"window.__ottoRoleHostChecked===true" view:hosted name:"actual-app-registers-real-host-room-context-command" then:^{@autoreleasepool{
    BOOL secretFree=![hosted.URL.absoluteString containsString:@"native_fixture_token"];
    for(WKUserScript *script in hosted.configuration.userContentController.userScripts)if([script.source containsString:@"native_fixture_token"])secretFree=NO;
    [self check:"actual-app-hosted-credentials-absent-native-url-and-user-scripts" passed:secretFree];
    [self registry];
   }}];
  }}];
 }}];
}}
-(void)registry{@autoreleasepool{
 [self.view evaluateJavaScript:@"window.__ottoRolesRegistry=false;__OTTO_NATIVE__.invoke('windows_registry').then(v=>window.__ottoRolesRegistry=v.length===1&&v[0]==='main');window.__ottoRoleMenu=[];__OTTO_NATIVE__.listen('otto://menu',id=>window.__ottoRoleMenu.push(id));void 0" completionHandler:^(id value,NSError *error){@autoreleasepool{
  [self expect:@"window.__ottoRolesRegistry===true" view:self.view name:"actual-app-ordinary-registry-excludes-local-and-guest-roles" then:^{@autoreleasepool{[self focusedMenu];}}];
 }}];
}}
-(BOOL)settingsMenu{@autoreleasepool{
 for(NSMenuItem *top in NSApp.mainMenu.itemArray){NSMenuItem *settings=[top.submenu itemWithTitle:@"Settings…"];if(settings){[top.submenu performActionForItemAtIndex:[top.submenu indexOfItem:settings]];return YES;}}
 return NO;
}}
-(void)focusedMenu{@autoreleasepool{
 OttoAppRoleObjects *popout=roleObjects[@"popout-1"];
 [popout.window makeKeyAndOrderFront:nil];[NSApp activateIgnoringOtherApps:YES];[popout.window makeFirstResponder:popout.view];
 [self check:"actual-app-settings-menu-item-dispatched-on-focused-popout" passed:[self settingsMenu]];
 [self expect:@"window.__ottoRoleMenu.includes('settings')" view:popout.view name:"actual-app-ordinary-menu-targets-focused-popout-native-lease" then:^{@autoreleasepool{
  [self expect:@"window.__ottoRoleMenu.length===0" view:self.view name:"actual-app-focused-popout-menu-does-not-broadcast-to-main" then:^{@autoreleasepool{[self tray];}}];
 }}];
}}
-(void)tray{@autoreleasepool{
 WKWebView *tray=roleObjects[@"otto-tray"].view;
 // The real hidden tray was created at startup before this fixture signed in.
 // Reload its actual built SPA to prove the shared persisted sign-in and a
 // fresh native document generation; no fixture HTML replaces it.
 [tray evaluateJavaScript:@"window.__ottoRoleDocument" completionHandler:^(id before,NSError *error){@autoreleasepool{
  if(![before isKindOfClass:NSString.class]){[self check:"actual-app-tray-pre-reload-document-marker" passed:NO];[self finish];return;}
  NSData *json=[NSJSONSerialization dataWithJSONObject:before options:NSJSONWritingFragmentsAllowed error:nil];NSString *literal=[[NSString alloc]initWithData:json encoding:NSUTF8StringEncoding];
  NSString *condition=[NSString stringWithFormat:@"typeof window.__ottoRoleDocument==='string'&&window.__ottoRoleDocument!==%@&&window.__ottoRoleFirst===true&&window.__ottoRoleContext?.label==='otto-tray'&&!!localStorage.getItem('otto_token')&&document.getElementById('app')?.childElementCount>0",literal];
  [tray reload];
 [self expect:condition view:tray name:"actual-built-spa-tray-reload-preserves-native-context-and-signin" then:^{@autoreleasepool{
  [self check:"actual-app-native-tray-show-action" passed:ottoDesktopRoleShowTray()!=0];
  [self expect:@"window.__ottoRoleShown===1&&document.hasFocus()" view:tray name:"actual-app-tray-shown-event-reaches-fresh-native-panel-generation" then:^{@autoreleasepool{
   [tray evaluateJavaScript:@"window.__ottoRoleHidden=false;__OTTO_NATIVE__.invoke('tray_popover_hide').then(()=>window.__ottoRoleHidden=true);void 0" completionHandler:^(id value,NSError *error){@autoreleasepool{
    [self expect:@"window.__ottoRoleHidden===true" view:tray name:"actual-built-spa-tray-invokes-real-hide-after-reload" then:^{@autoreleasepool{[self cleanup];}}];
   }}];
  }}];
 }}];
 }}];
}}
-(void)cleanup{@autoreleasepool{
 [self check:"actual-app-tray-native-panel-hidden" passed:!roleObjects[@"otto-tray"].window.visible];
 [roleObjects[@"host-room-1"].window performClose:nil];
 [roleObjects[@"room-1"].window performClose:nil];
 OttoAppRoleObjects *popout=roleObjects[@"popout-1"];
 [popout.window makeKeyAndOrderFront:nil];[NSApp activateIgnoringOtherApps:YES];[popout.window makeFirstResponder:popout.view];
 NSMenu *file=[NSApp.mainMenu itemWithTitle:@"File"].submenu;NSMenuItem *close=[file itemWithTitle:@"Close Window"];
 [self check:"actual-app-source-close-window-menu-present-for-popout" passed:close!=nil];
 if(close)[file performActionForItemAtIndex:[file indexOfItem:close]];
 [self later:^{@autoreleasepool{[self closedViews];}}];
}}
-(void)closedViews{@autoreleasepool{
 BOOL released=!roleObjects[@"host-room-1"].view&&!roleObjects[@"host-room-1"].window&&!roleObjects[@"room-1"].view&&!roleObjects[@"room-1"].window&&!roleObjects[@"popout-1"].view&&!roleObjects[@"popout-1"].window;
 if(!released&&++self.attempts<100){[self later:^{@autoreleasepool{[self closedViews];}}];return;}
 [self check:"actual-app-role-close-path-releases-hosted-guest-and-popout-objects" passed:released];
 [self check:"actual-app-main-survives-role-close-with-tray-hidden" passed:self.main.visible&&!roleObjects[@"otto-tray"].window.visible];
#ifdef OTTO_DESKTOP_BAR_PROBE
 self.finished=YES;ottoDesktopAppBarBegin(self.main,self.view);
#else
 [self finish];
#endif
}}
@end

void otto_desktop_roles_created(const char *label,const char *role,void *window,void *view){@autoreleasepool{
 if(!NSThread.isMainThread||!label||!role||!window||!view)return;
 if(!roleObjects)roleObjects=[NSMutableDictionary dictionary];
 OttoAppRoleObjects *objects=[OttoAppRoleObjects new];objects.window=(__bridge NSWindow*)window;objects.view=(__bridge WKWebView*)view;objects.role=[NSString stringWithUTF8String:role];roleObjects[[NSString stringWithUTF8String:label]]=objects;
#ifdef OTTO_DESKTOP_SNIPS_PROBE
 otto_desktop_snips_role_created(label,window,view);
#endif
 if([objects.role isEqual:@"invitation"])return;
 // Public identity metadata only; never put hosted credentials in userScripts.
 NSString *script=@"window.__ottoRoleDocument=String(Date.now())+':'+String(Math.random());window.__ottoRoleFirst=typeof window.__OTTO_NATIVE__==='object';window.__ottoRoleMenu=[];window.__ottoRoleShown=0;window.__OTTO_NATIVE__?.listen('otto://menu',id=>window.__ottoRoleMenu.push(id));window.__OTTO_NATIVE__?.listen('otto://tray-shown',()=>window.__ottoRoleShown++);window.__OTTO_NATIVE__?.context().then(c=>window.__ottoRoleContext={label:c.label,owner:c.owner,apiOrigin:c.apiOrigin});";
 [objects.view.configuration.userContentController addUserScript:[[WKUserScript alloc]initWithSource:script injectionTime:WKUserScriptInjectionTimeAtDocumentStart forMainFrameOnly:YES]];
#ifdef OTTO_DESKTOP_BAR_PROBE
 if([objects.role isEqual:@"bar"]){NSString *events=@"window.__ottoBarShown=[];window.__ottoBarHidden=0;window.__ottoBarVoice=[];__OTTO_NATIVE__.listen('otto://bar-shown',p=>__ottoBarShown.push(p));__OTTO_NATIVE__.listen('otto://bar-hidden',()=>__ottoBarHidden++);__OTTO_NATIVE__.listen('otto://assistant-voice',p=>__ottoBarVoice.push(p.pressed));";[objects.view.configuration.userContentController addUserScript:[[WKUserScript alloc]initWithSource:events injectionTime:WKUserScriptInjectionTimeAtDocumentStart forMainFrameOnly:YES]];}
#endif
}}
void otto_desktop_roles_begin(void *window,void *view){@autoreleasepool{
 roleObservation=[OttoAppRoleObservation new];roleObservation.main=(__bridge NSWindow*)window;roleObservation.view=(__bridge WKWebView*)view;
 __weak OttoAppRoleObservation *weak=roleObservation;
 dispatch_after(dispatch_time(DISPATCH_TIME_NOW,60*NSEC_PER_SEC),dispatch_get_main_queue(),^{@autoreleasepool{OttoAppRoleObservation *live=weak;if(live&&!live.finished){[live check:"actual-app-role-owned-watchdog" passed:NO];[live finish];}}});
 [roleObservation start];
}}

#ifdef OTTO_DESKTOP_BAR_PROBE
extern int ottoDesktopBarObserve(int);
extern int ottoDesktopBarAsk(void);
extern int ottoDesktopBarVoice(int);
@interface OttoAppBarObservation:OttoAppRoleObservation
@property(weak)NSPanel *barPanel;
@property(weak)WKWebView *barView;
@property BOOL completedIntegration;
@property pid_t frontmost;
@end
static OttoAppBarObservation *barObservation;
@implementation OttoAppBarObservation
-(void)start{@autoreleasepool{
 NSString *script=@"window.__ottoAppBar={done:false};window.__ottoMainBarEvents=[];for(const n of ['otto://bar-shown','otto://bar-hidden','otto://assistant-voice'])__OTTO_NATIVE__.listen(n,()=>__ottoMainBarEvents.push(n));(async()=>{const p=__ottoAppBar;for(const [key,command,args] of [['show','bar_show',{}],['hide','bar_hide',{}],['toggle','bar_toggle',{}],['resize','bar_resize',{height:56}]]){try{const value=await __OTTO_NATIVE__.invoke(command,args);p[key]=key==='resize'?value.width>=360&&value.width<=720&&value.height>=40&&value.height<=560&&Number.isFinite(value.radius):true}catch{p[key]=false}}})().finally(()=>__ottoAppBar.done=true);void 0";
 [self.view evaluateJavaScript:script completionHandler:^(id value,NSError *error){@autoreleasepool{
  if(error){[self check:"actual-app-bar-command-driver-started" passed:NO];[self finish];return;}[self commands];
 }}];
}}
-(void)commands{@autoreleasepool{
 [self.view evaluateJavaScript:@"window.__ottoAppBar?.done?window.__ottoAppBar:null" completionHandler:^(id result,NSError *error){@autoreleasepool{
  if(![result isKindOfClass:NSDictionary.class]){if(++self.attempts>200){[self check:"actual-app-bar-command-owned-timeout" passed:NO];[self finish];return;}[self later:^{@autoreleasepool{[self commands];}}];return;}
  NSArray *keys=@[@"show",@"hide",@"toggle",@"resize"],*names=@[@"actual-app-registers-real-bar-show",@"actual-app-registers-real-bar-hide",@"actual-app-registers-real-bar-toggle",@"actual-app-registers-real-bar-resize"];
  BOOL all=YES;for(NSUInteger i=0;i<keys.count;i++){BOOL passed=[result[keys[i]]boolValue];[self check:[names[i]UTF8String]passed:passed];all&=passed;}
  if(!all){[self finish];return;}self.attempts=0;[self localBar];
 }}];
}}
-(void)localBar{@autoreleasepool{
 OttoAppRoleObjects *objects=roleObjects[@"otto-bar"];self.barPanel=(NSPanel*)objects.window;self.barView=objects.view;
 BOOL real=[self.barPanel isKindOfClass:NSPanel.class]&&[self.barView isKindOfClass:WKWebView.class]&&self.barView.window==self.barPanel;
 [self check:"actual-app-bar-commands-use-owned-real-native-panel" passed:real];if(!real){[self finish];return;}
 [self check:"actual-app-bar-distinct-controller-shares-real-credential-store" passed:self.barView.configuration.userContentController!=self.view.configuration.userContentController&&self.barView.configuration.websiteDataStore==self.view.configuration.websiteDataStore];
 [self expect:@"__ottoRoleFirst===true&&__ottoRoleContext?.label==='otto-bar'&&__ottoRoleContext?.owner===null&&/^http:\\/\\/127\\.0\\.0\\.1:[0-9]+$/.test(__ottoRoleContext?.apiOrigin)&&location.hash==='#/bar'&&!!localStorage.getItem('otto_token')&&!!document.querySelector('[data-testid=\"floating-bar\"]')" view:self.barView name:"actual-built-SPA-bar-first-context-source-route-and-real-signed-in-store" then:^{@autoreleasepool{
  if(!ottoDesktopBarObserve(0)){[self check:"actual-app-bar-borrowed-native-provider-observation" passed:NO];[self finish];return;}
  [self reloadBar];
 }}];
}}
-(void)reloadBar{@autoreleasepool{
 WKWebView *view=self.barView;
 [view evaluateJavaScript:@"window.__ottoRoleDocument" completionHandler:^(id before,NSError *error){@autoreleasepool{
  if(![before isKindOfClass:NSString.class]){[self check:"actual-app-bar-records-document-before-reload" passed:NO];[self finish];return;}
  NSData *json=[NSJSONSerialization dataWithJSONObject:before options:NSJSONWritingFragmentsAllowed error:nil];NSString *literal=[[NSString alloc]initWithData:json encoding:NSUTF8StringEncoding];
  NSString *condition=[NSString stringWithFormat:@"__ottoRoleDocument!==%@&&__ottoRoleFirst===true&&__ottoRoleContext?.label==='otto-bar'&&!!localStorage.getItem('otto_token')&&!!document.querySelector('[data-testid=\\\"floating-bar\\\"]')&&__ottoBarShown.length===0",literal];
  [view reload];
  [self expect:condition view:view name:"actual-built-SPA-bar-new-document-shared-auth-and-native-context" then:^{@autoreleasepool{[self ask];}}];
 }}];
}}
-(void)ask{@autoreleasepool{
 self.frontmost=NSWorkspace.sharedWorkspace.frontmostApplication.processIdentifier;
 [self check:"actual-app-tray-show-before-native-Ask-action" passed:ottoDesktopRoleShowTray()!=0];
 if(!ottoDesktopBarAsk()){[self check:"actual-app-native-Ask-menu-dispatches-real-provider" passed:NO];[self finish];return;}
 [self check:"actual-app-native-Ask-menu-dispatches-real-provider" passed:YES];
 [self expect:@"__ottoBarShown.length===1&&__ottoBarHidden===1&&document.hasFocus()&&document.activeElement?.matches('input[role=combobox]')" view:self.barView name:"actual-built-SPA-Ask-focus-and-fresh-generation-shown-event" then:^{@autoreleasepool{
  if(!ottoDesktopBarObserve(1)){[self finish];return;}
  [self check:"actual-app-bar-show-hides-real-tray-panel" passed:!roleObjects[@"otto-tray"].window.visible];
  [self expect:@"__ottoMainBarEvents.length===0" view:self.view name:"actual-app-bar-events-are-not-broadcast-to-main" then:^{@autoreleasepool{[self resizeBar];}}];
 }}];
}}
-(void)resizeBar{@autoreleasepool{
 [self.barView evaluateJavaScript:@"window.__ottoBarResized=false;__OTTO_NATIVE__.invoke('bar_resize',{height:56,width:680,radius:28}).then(f=>window.__ottoBarResized=f.width===680&&f.height===56&&f.radius===28);void 0" completionHandler:^(id value,NSError *error){@autoreleasepool{
  [self expect:@"__ottoBarResized===true" view:self.barView name:"actual-built-SPA-bar-resize-returns-native-source-frame" then:^{@autoreleasepool{
   if(!ottoDesktopBarObserve(2)){[self finish];return;}
   [self.barView evaluateJavaScript:@"window.__ottoBarHiddenByCommand=false;__OTTO_NATIVE__.invoke('bar_hide').then(()=>__ottoBarHiddenByCommand=true);void 0" completionHandler:^(id result,NSError *failure){@autoreleasepool{
    [self expect:@"__ottoBarHiddenByCommand===true&&__ottoBarHidden===2" view:self.barView name:"actual-built-SPA-bar-hide-command-emits-source-hidden-event" then:^{@autoreleasepool{
     if(!ottoDesktopBarObserve(3)){[self finish];return;}[self toggleBar];
    }}];
   }}];
  }}];
 }}];
}}
-(void)toggleBar{@autoreleasepool{
 [self.barView evaluateJavaScript:@"window.__ottoBarToggled=false;__OTTO_NATIVE__.invoke('bar_toggle').then(()=>__ottoBarToggled=true);void 0" completionHandler:^(id value,NSError *error){@autoreleasepool{
  [self expect:@"__ottoBarToggled===true&&__ottoBarShown.length===2" view:self.barView name:"actual-built-SPA-bar-toggle-reopens-real-panel" then:^{@autoreleasepool{
   [self check:"actual-app-tray-show-hides-actual-bar" passed:ottoDesktopRoleShowTray()!=0&&!self.barPanel.visible];
   [self expect:@"__ottoBarHidden===3" view:self.barView name:"actual-app-tray-hide-bar-path-preserves-hidden-event" then:^{@autoreleasepool{[self voiceBar];}}];
  }}];
 }}];
}}
-(void)voiceBar{@autoreleasepool{
 [self check:"actual-app-native-voice-press-callback" passed:ottoDesktopBarVoice(1)!=0];
 [self expect:@"__ottoBarVoice.length===1&&__ottoBarVoice[0]===true&&__ottoBarShown.length===3" view:self.barView name:"actual-app-voice-press-shows-bar-and-targets-native-generation" then:^{@autoreleasepool{
  [self check:"actual-app-native-voice-release-callback" passed:ottoDesktopBarVoice(0)!=0];
  [self expect:@"__ottoBarVoice.length===2&&__ottoBarVoice[1]===false&&__ottoBarShown.length===3" view:self.barView name:"actual-app-voice-release-forwards-without-duplicate-show" then:^{@autoreleasepool{
   [self.barView evaluateJavaScript:@"window.__ottoBarFinalHidden=false;__OTTO_NATIVE__.invoke('bar_hide').then(()=>__ottoBarFinalHidden=true);void 0" completionHandler:^(id value,NSError *error){@autoreleasepool{
    [self expect:@"__ottoBarFinalHidden===true&&__ottoBarHidden===4" view:self.barView name:"actual-app-bar-final-source-hide-before-owned-shutdown" then:^{@autoreleasepool{
     if(!ottoDesktopBarObserve(3)){[self finish];return;}
     [self check:"actual-app-main-survives-bar-phase-with-tray-hidden" passed:self.main.visible&&!roleObjects[@"otto-tray"].window.visible];
     self.completedIntegration=YES;
#ifdef OTTO_DESKTOP_SNIPS_PROBE
     self.finished=YES;otto_desktop_snips_begin((__bridge void*)self.main,(__bridge void*)self.view);
#else
     [self finish];
#endif
    }}];
   }}];
  }}];
 }}];
}}
@end
static void ottoDesktopAppBarBegin(NSWindow *main,WKWebView *view){@autoreleasepool{
 barObservation=[OttoAppBarObservation new];barObservation.main=main;barObservation.view=view;
 __weak OttoAppBarObservation *weak=barObservation;
 dispatch_after(dispatch_time(DISPATCH_TIME_NOW,45*NSEC_PER_SEC),dispatch_get_main_queue(),^{@autoreleasepool{OttoAppBarObservation *live=weak;if(live&&!live.finished){[live check:"actual-app-bar-owned-watchdog" passed:NO];[live finish];}}});
 [barObservation start];
}}
int otto_desktop_bar_observe(int stage,void *window,void *view){@autoreleasepool{
 NSPanel *panel=(__bridge NSPanel*)window;WKWebView *web=(__bridge WKWebView*)view;
 if(!NSThread.isMainThread||panel!=barObservation.barPanel||web!=barObservation.barView||web.window!=panel)return 0;
 NSVisualEffectView *effect=nil;for(NSView *child in panel.contentView.subviews)if([child isKindOfClass:NSVisualEffectView.class]){effect=(NSVisualEffectView*)child;break;}
 BOOL passed=YES;
 if(stage==0){
  passed=[panel isKindOfClass:NSPanel.class]&&(panel.styleMask&NSWindowStyleMaskNonactivatingPanel)&&panel.canBecomeKeyWindow&&!panel.canBecomeMainWindow&&panel.level==NSStatusWindowLevel&&effect.material==NSVisualEffectMaterialHUDWindow&&effect.state==NSVisualEffectStateActive;
  [barObservation check:"actual-app-bar-real-nonactivating-HUD-panel-configuration" passed:passed];
 }else if(stage==1){
  NSResponder *responder=panel.firstResponder;BOOL wk=responder==web||([responder isKindOfClass:NSView.class]&&[(NSView*)responder isDescendantOf:web]);
  passed=panel.visible&&panel.keyWindow&&wk;
  [barObservation check:"actual-app-bar-native-key-and-WK-first-responder" passed:passed];
  BOOL unchanged=NSWorkspace.sharedWorkspace.frontmostApplication.processIdentifier==barObservation.frontmost;
  [barObservation check:"actual-app-bar-Ask-preserves-current-frontmost-process" passed:unchanged];passed&=unchanged;
 }else if(stage==2){
  NSSize size=panel.contentView.bounds.size;CGFloat radius=panel.contentView.layer.cornerRadius;
  // Real FloatingBar owns its automatic content resize. Do not disable its
  // ResizeObserver to manufacture a persistent externally forced height.
  passed=size.width>=360&&size.width<=720&&size.height>=40&&size.height<=560&&radius>=0&&radius<=size.height/2&&effect.material==NSVisualEffectMaterialHUDWindow;
  [barObservation check:"actual-app-SPA-controlled-bar-native-size-and-glass-stay-source-bounded" passed:passed];
 }else if(stage==3){passed=!panel.visible;[barObservation check:"actual-app-bar-hide-reaches-native-panel" passed:passed];
 }else return 0;
 return passed?1:0;
}}
int otto_desktop_bar_ask_menu(void *raw){@autoreleasepool{
 NSMenu *menu=(__bridge NSMenu*)raw;if(!NSThread.isMainThread||![menu isKindOfClass:NSMenu.class]||menu.numberOfItems!=7)return 0;
 NSMenuItem *ask=[menu itemAtIndex:1];if(![ask.representedObject isEqual:@"tray-ask"]||!ask.target||!ask.action)return 0;return [NSApp sendAction:ask.action to:ask.target from:ask]?1:0;
}}
int otto_desktop_bar_after_run(void){@autoreleasepool{
 if(!barObservation.completedIntegration)return 0;
 BOOL released=!barObservation.barPanel&&!barObservation.barView;
 otto_desktop_role_check("actual-app-owned-shutdown-releases-bar-native-panel-and-WK",released);return 1;
}}
#endif
