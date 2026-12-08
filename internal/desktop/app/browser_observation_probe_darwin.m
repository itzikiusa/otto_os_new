//go:build darwin && cgo && otto_desktop_probe && otto_desktop_roles_probe && otto_desktop_bar_probe && otto_desktop_snips_probe && otto_desktop_browser_probe
#import <Cocoa/Cocoa.h>
#import <WebKit/WebKit.h>
#include <stdio.h>
#include <stdlib.h>
extern void otto_desktop_role_check(const char*,int);
extern void otto_desktop_roles_finish(void);
#ifdef OTTO_DESKTOP_TELEMETRY_PROBE
extern void otto_desktop_telemetry_begin(void);
#endif
extern char *ottoDesktopBrowserURL(void);
extern char *ottoDesktopBrowserWorkspaceRoot(void);
extern int ottoDesktopBrowserObserve(char*,char*,char*);
static NSString *encoded(id value){NSData *data=[NSJSONSerialization dataWithJSONObject:value options:NSJSONWritingFragmentsAllowed error:nil];return [[NSString alloc]initWithData:data encoding:NSUTF8StringEncoding];}
@interface OttoAppBrowserWeak:NSObject
@property(weak) NSWindow *window;
@property(weak) WKWebView *view;
@end
@implementation OttoAppBrowserWeak @end
@interface OttoAppBrowserObservation:NSObject
@property(strong) NSWindow *main;
@property(strong) WKWebView *view;
@property(copy) NSString *base;
@property(copy) NSString *root;
@property(copy) NSString *tabID;
@property(copy) NSString *initialTabID;
@property(strong) NSMutableDictionary<NSString*,OttoAppBrowserWeak*> *objects;
@property NSUInteger attempts;
@property BOOL finished;
@property BOOL completed;
-(void)start;
@end
static OttoAppBrowserObservation *browserObservation;
@implementation OttoAppBrowserObservation
-(void)later:(void(^)(void))next{dispatch_after(dispatch_time(DISPATCH_TIME_NOW,100*NSEC_PER_MSEC),dispatch_get_main_queue(),^{@autoreleasepool{next();}});}
-(void)check:(const char*)name passed:(BOOL)passed{otto_desktop_role_check(name,passed?1:0);}
-(void)finish{if(self.finished)return;self.finished=YES;otto_desktop_roles_finish();}
-(void)expect:(NSString*)script name:(const char*)name then:(void(^)(void))next{
 [self.view evaluateJavaScript:script completionHandler:^(id value,NSError *error){@autoreleasepool{
  if(!error&&[value boolValue]){[self check:name passed:YES];self.attempts=0;next();return;}
  if(++self.attempts>100){fprintf(stderr,"actual app browser assertion %s: %s URL=%s\n",name,error.localizedDescription.UTF8String?:"condition false",self.view.URL.absoluteString.UTF8String?:"nil");[self.view evaluateJavaScript:@"JSON.stringify({error:window.__ottoAppBrowser?.error,body:document.body?.innerText.slice(0,500),seed:sessionStorage.getItem('otto_native_browser_probe_seed')})" completionHandler:^(id diagnostic,NSError *ignored){@autoreleasepool{fprintf(stderr,"actual app browser diagnostic: %s\n",[diagnostic description].UTF8String?:"nil");[self check:name passed:NO];[self finish];}}];return;}
  [self later:^{[self expect:script name:name then:next];}];
 }}];
}
-(void)run:(NSString*)body name:(const char*)name then:(void(^)(void))next{
 NSString *script=[NSString stringWithFormat:@"window.__ottoAppBrowser??={};__ottoAppBrowser.done=false;__ottoAppBrowser.error=null;(async()=>{await(async()=>{%@})();__ottoAppBrowser.done=true})().catch(e=>{__ottoAppBrowser.error=String(e)});void 0",body];
 [self.view evaluateJavaScript:script completionHandler:^(id value,NSError *error){@autoreleasepool{
  if(error){fprintf(stderr,"actual app browser driver: %s\n",error.localizedDescription.UTF8String);[self check:name passed:NO];[self finish];return;}
  [self expect:@"window.__ottoAppBrowser?.done===true" name:name then:next];
 }}];
}
-(void)invoke:(NSString*)command args:(NSDictionary*)args name:(const char*)name then:(void(^)(void))next{[self run:[NSString stringWithFormat:@"await __OTTO_NATIVE__.invoke(%@,%@)",encoded(command),encoded(args)] name:name then:next];}
-(BOOL)observe:(NSString*)identifier name:(NSString*)name{return ottoDesktopBrowserObserve("main",(char*)identifier.UTF8String,(char*)name.UTF8String)!=0;}
-(void)start{
 NSString *body=[NSString stringWithFormat:@"const c=await __OTTO_NATIVE__.context(),headers={Authorization:'Bearer '+localStorage.getItem('otto_token'),'Content-Type':'application/json'};const wr=await fetch(c.apiOrigin+'/api/v1/workspaces',{method:'POST',headers,body:JSON.stringify({name:'Owned native browser app fixture',root_path:%@})});if(!wr.ok)throw Error('workspace HTTP '+wr.status);const ws=await wr.json();if(!ws.id)throw Error('workspace id absent');const tr=await fetch(c.apiOrigin+'/api/v1/workspaces/'+ws.id+'/browser/tabs',{method:'POST',headers,body:JSON.stringify({url:%@})});if(!tr.ok)throw Error('browser create HTTP '+tr.status);const tab=await tr.json();const pr=await fetch(c.apiOrigin+'/api/v1/browser/tabs/'+tab.id,{method:'PATCH',headers,body:JSON.stringify({mode:'live'})});if(!pr.ok||(await pr.json()).mode!=='live')throw Error('browser live PATCH failed');sessionStorage.setItem('otto_native_browser_probe_seed',JSON.stringify({workspace:ws.id,id:tab.id,base:%@}));",encoded(self.root),encoded([self.base stringByAppendingString:@"/first"]),encoded(self.base)];
 [self run:body name:"actual-app-real-browser-workspace-and-live-tab-created-through-mounted-API" then:^{
  [self.view evaluateJavaScript:@"location.hash='#/browser';location.reload();void 0" completionHandler:^(id value,NSError *error){@autoreleasepool{if(error){[self check:"actual-app-browser-reload-driver" passed:NO];[self finish];return;}[self later:^{[self rendered];}];}}];
 }];
}
-(void)rendered{
 [self expect:@"location.hash==='#/browser'&&!!document.querySelector('.browser .live-host')&&!!document.querySelector('.browser input[aria-label=Address]')&&!document.querySelector('.browser iframe')&&!!sessionStorage.getItem('otto_native_browser_probe_seed')" name:"actual-built-SPA-BrowserView-native-live-host-without-iframe" then:^{
  [self.view evaluateJavaScript:@"JSON.parse(sessionStorage.getItem('otto_native_browser_probe_seed')).id" completionHandler:^(id value,NSError *error){@autoreleasepool{
   if(error||![value isKindOfClass:NSString.class]){[self check:"actual-app-browser-real-record-identity" passed:NO];[self finish];return;}self.tabID=value;
   NSString *body=[NSString stringWithFormat:@"for(let i=0;i<100;i++){try{if(await __OTTO_NATIVE__.invoke('browser_eval',{id:%@,js:'window.ownedAppBrowser===true'})==='true')return}catch(e){__ottoAppBrowser.lastEvalError=String(e)};await new Promise(r=>setTimeout(r,40))};throw Error('actual BrowserView remote WK did not load')",encoded(self.tabID)];
   [self run:body name:"actual-built-SPA-BrowserView-opens-real-XFrameDENY-native-page" then:^{[self nativePage];}];
  }}];
 }];
}
-(void)nativePage{
 BOOL observed=[self observe:self.tabID name:@"ui"];
 [self check:"actual-app-BrowserView-command-caller-resolves-real-owned-WK-child" passed:observed&&self.objects[@"ui"].view&&self.objects[@"ui"].view!=self.view&&self.objects[@"ui"].window==self.main];
 if(!observed){[self finish];return;}
 WKWebView *remote=self.objects[@"ui"].view;
 [self check:"actual-app-BrowserView-remote-config-has-no-local-UCC-or-asset-scheme" passed:remote.configuration.userContentController!=self.view.configuration.userContentController&&remote.configuration.userContentController.userScripts.count==0&&[remote.configuration urlSchemeHandlerForURLScheme:@"wails"]==nil];
 [self run:[NSString stringWithFormat:@"if(await __OTTO_NATIVE__.invoke('browser_eval',{id:%@,js:'typeof __OTTO_NATIVE__'})!=='\"undefined\"')throw Error('remote Otto bridge present');await __OTTO_NATIVE__.invoke('browser_eval',{id:%@,js:\"document.querySelector('#next').click();void 0\"})",encoded(self.tabID),encoded(self.tabID)] name:"actual-app-registers-browser-eval-and-real-page-navigation" then:^{
  [self expect:[NSString stringWithFormat:@"document.querySelector('.browser input[aria-label=Address]')?.value===%@",encoded([self.base stringByAppendingString:@"/second"])] name:"actual-built-SPA-native-url-event-updates-BrowserView-address" then:^{[self popup];}];
 }];
}
// Exercise the actual remote new-window policy -> native event -> source UI/API path.
// Source keeps four MRU live children: switching hides the old view until its real Close.
-(void)popup{
 self.initialTabID=self.tabID;
 [self observe:self.initialTabID name:@"original"];
 [self invoke:@"browser_eval" args:@{@"id":self.initialTabID,@"js":@"document.querySelector('#popup').click();void 0"} name:"actual-app-real-remote-window-open-enters-native-new-tab-policy" then:^{
  [self expect:[NSString stringWithFormat:@"document.querySelector('.browser input[aria-label=Address]')?.value===%@&&document.querySelectorAll('.browser .tab').length===2&&!!document.querySelector('.browser .tab.active')",encoded([self.base stringByAppendingString:@"/popup"])] name:"actual-built-SPA-native-new-tab-event-selects-second-live-tab" then:^{
   NSString *body=[NSString stringWithFormat:@"const c=await __OTTO_NATIVE__.context(),seed=JSON.parse(sessionStorage.getItem('otto_native_browser_probe_seed'));const r=await fetch(c.apiOrigin+'/api/v1/workspaces/'+seed.workspace+'/browser/tabs',{headers:{Authorization:'Bearer '+localStorage.getItem('otto_token')}});if(!r.ok)throw Error('popup list HTTP '+r.status);const tabs=await r.json(),popup=tabs.find(t=>t.id!==%@&&t.url===%@&&t.mode==='live');if(!popup||!tabs.some(t=>t.id===%@))throw Error('source new-tab listener did not persist two real live records');__ottoAppBrowser.popupID=popup.id",encoded(self.initialTabID),encoded([self.base stringByAppendingString:@"/popup"]),encoded(self.initialTabID)];
   [self run:body name:"actual-built-SPA-new-tab-event-persists-real-live-API-record" then:^{
    [self.view evaluateJavaScript:@"__ottoAppBrowser.popupID" completionHandler:^(id value,NSError *error){@autoreleasepool{
     if(error||![value isKindOfClass:NSString.class]||[value isEqual:self.initialTabID]){[self check:"actual-app-popup-real-record-identity" passed:NO];[self finish];return;}self.tabID=value;
     NSString *loaded=[NSString stringWithFormat:@"for(let i=0;i<100;i++){try{if(await __OTTO_NATIVE__.invoke('browser_eval',{id:%@,js:\"window.ownedAppBrowser===true&&window.ownedAppPath==='/popup'\"})==='true')return}catch(e){__ottoAppBrowser.lastEvalError=String(e)};await new Promise(r=>setTimeout(r,40))};throw Error('source popup native WK did not load')",encoded(self.tabID)];
     [self run:loaded name:"actual-built-SPA-popup-opens-real-owned-remote-page" then:^{[self popupLoaded];}];
    }}];
   }];
  }];
 }];
}
-(void)popupLoaded{
 BOOL observed=[self observe:self.tabID name:@"popup"];
 [self check:"actual-app-popup-distinct-real-native-WK-owned-by-main" passed:observed&&self.objects[@"popup"].view&&self.objects[@"popup"].view!=self.objects[@"original"].view&&self.objects[@"popup"].window==self.main&&!self.objects[@"popup"].view.hidden];
 [self check:"actual-app-popup-switch-preserves-hidden-source-MRU-original" passed:self.objects[@"original"].view&&self.objects[@"original"].view.hidden];
 if(!observed){[self finish];return;}
 [self.view evaluateJavaScript:@"document.querySelector('.browser .tab:not(.active) .close').click();void 0" completionHandler:^(id value,NSError *error){@autoreleasepool{
  if(error){[self check:"actual-app-popup-background-close-DOM-driver" passed:NO];[self finish];return;}
  [self expect:[NSString stringWithFormat:@"document.querySelectorAll('.browser .tab').length===1&&!!document.querySelector('.browser .tab.active')&&document.querySelector('.browser input[aria-label=Address]')?.value===%@",encoded([self.base stringByAppendingString:@"/popup"])] name:"actual-built-SPA-background-close-retains-active-popup" then:^{
   NSString *body=[NSString stringWithFormat:@"const c=await __OTTO_NATIVE__.context(),seed=JSON.parse(sessionStorage.getItem('otto_native_browser_probe_seed'));const r=await fetch(c.apiOrigin+'/api/v1/workspaces/'+seed.workspace+'/browser/tabs',{headers:{Authorization:'Bearer '+localStorage.getItem('otto_token')}});if(!r.ok)throw Error('background close list HTTP '+r.status);const tabs=await r.json();if(tabs.some(t=>t.id===%@)||!tabs.some(t=>t.id===%@&&t.mode==='live'))throw Error('source background Close did not remove only original record')",encoded(self.initialTabID),encoded(self.tabID)];
   [self run:body name:"actual-built-SPA-background-close-removes-only-original-API-record" then:^{
    [self later:^{[self check:"actual-built-SPA-background-close-releases-original-native-WK" passed:self.objects[@"original"].view==nil];[self check:"actual-app-popup-active-native-WK-survives-background-close" passed:[self observe:self.tabID name:@"ui"]&&self.objects[@"ui"].view==self.objects[@"popup"].view&&self.objects[@"ui"].window==self.main];[self snapshot];}];
   }];
  }];
 }}];
}
-(void)snapshot{
 WKSnapshotConfiguration *configuration=[WKSnapshotConfiguration new];configuration.afterScreenUpdates=YES;
 [self.view takeSnapshotWithConfiguration:configuration completionHandler:^(NSImage *image,NSError *error){@autoreleasepool{
  NSString *output=[NSString stringWithUTF8String:getenv("OTTO_DESKTOP_PROBE_SNAPSHOT")?:""];BOOL saved=NO;
  if(image&&!error&&output.isAbsolutePath){NSData *png=[[NSBitmapImageRep imageRepWithData:image.TIFFRepresentation]representationUsingType:NSBitmapImageFileTypePNG properties:@{}];saved=[png writeToFile:[output stringByAppendingString:@"-browser-host.png"]atomically:YES];}
  [self check:"actual-built-SPA-BrowserView-host-WK-snapshot" passed:saved];
  [self observe:self.tabID name:@"ui"];
  [self.objects[@"ui"].view takeSnapshotWithConfiguration:configuration completionHandler:^(NSImage *remote,NSError *remoteError){@autoreleasepool{
   BOOL remoteSaved=NO;if(remote&&!remoteError&&output.isAbsolutePath){NSData *png=[[NSBitmapImageRep imageRepWithData:remote.TIFFRepresentation]representationUsingType:NSBitmapImageFileTypePNG properties:@{}];remoteSaved=[png writeToFile:[output stringByAppendingString:@"-browser-remote.png"]atomically:YES];}
   [self check:"actual-app-XFrameDENY-remote-native-WK-snapshot" passed:remoteSaved];[self commands];
  }}];
 }}];
}
-(void)commands{
 [self invoke:@"browser_open" args:@{@"id":@"app_browser_aux",@"url":[self.base stringByAppendingString:@"/aux"],@"x":@12,@"y":@22,@"width":@140,@"height":@100} name:"actual-app-registers-browser-open-real-auxiliary-child" then:^{
  [self check:"actual-app-browser-open-creates-distinct-real-global-tab" passed:[self observe:@"app_browser_aux" name:@"aux"]&&self.objects[@"aux"].view&&self.objects[@"aux"].view!=self.objects[@"ui"].view];
  [self invoke:@"browser_bounds" args:@{@"id":@"app_browser_aux",@"x":@18,@"y":@28,@"width":@170,@"height":@110} name:"actual-app-registers-browser-bounds" then:^{
   [self observe:@"app_browser_aux" name:@"aux"];
   [self check:"actual-app-browser-bounds-reaches-real-child-size" passed:self.objects[@"aux"].view.frame.size.width==170&&self.objects[@"aux"].view.frame.size.height==110];
   [self invoke:@"browser_hide" args:@{@"id":@"app_browser_aux"} name:"actual-app-registers-browser-hide" then:^{
    [self observe:@"app_browser_aux" name:@"aux"];[self check:"actual-app-browser-hide-reaches-real-child" passed:self.objects[@"aux"].view.hidden];
    [self invoke:@"browser_show" args:@{@"id":@"app_browser_aux"} name:"actual-app-registers-browser-show" then:^{
     [self observe:@"app_browser_aux" name:@"aux"];[self check:"actual-app-browser-show-reaches-real-child" passed:!self.objects[@"aux"].view.hidden];[self bulk];
    }];
   }];
  }];
 }];
}
-(void)bulk{
 [self invoke:@"browser_hide_all" args:@{} name:"actual-app-registers-browser-hide-all" then:^{
  [self observe:@"app_browser_aux" name:@"aux"];[self check:"actual-app-browser-hide-all-reaches-owned-real-auxiliary" passed:self.objects[@"aux"].view.hidden];
  [self invoke:@"browser_show" args:@{@"id":self.tabID} name:"actual-app-browser-show-restores-real-UI-tab" then:^{
   [self invoke:@"browser_navigate" args:@{@"id":@"app_browser_aux",@"url":[self.base stringByAppendingString:@"/direct"]} name:"actual-app-registers-browser-navigate" then:^{
    [self invoke:@"browser_reload" args:@{@"id":@"app_browser_aux"} name:"actual-app-registers-browser-reload" then:^{
     [self invoke:@"browser_devtools" args:@{@"id":@"app_browser_aux"} name:"actual-app-registers-browser-devtools" then:^{
      [self invoke:@"browser_close" args:@{@"id":@"app_browser_aux"} name:"actual-app-registers-browser-close" then:^{
       [self later:^{[self check:"actual-app-browser-close-releases-real-auxiliary-WK" passed:self.objects[@"aux"].view==nil];[self closeAll];}];
      }];
     }];
    }];
   }];
  }];
 }];
}
-(void)closeAll{
 [self invoke:@"browser_close_all" args:@{} name:"actual-app-registers-browser-close-all" then:^{
  [self later:^{
   [self check:"actual-app-browser-close-all-releases-real-UI-WK-child" passed:self.objects[@"ui"].view==nil];
   NSString *script=[NSString stringWithFormat:@"const el=document.querySelector('.browser input[aria-label=Address]');el.value=%@;el.dispatchEvent(new Event('input',{bubbles:true}));el.dispatchEvent(new KeyboardEvent('keydown',{key:'Enter',bubbles:true,cancelable:true}));void 0",encoded([self.base stringByAppendingString:@"/from-real-address"])];
   [self.view evaluateJavaScript:script completionHandler:^(id value,NSError *error){@autoreleasepool{if(error){[self check:"actual-app-browser-address-driver" passed:NO];[self finish];return;}
    NSString *body=[NSString stringWithFormat:@"for(let i=0;i<100;i++){try{if(await __OTTO_NATIVE__.invoke('browser_eval',{id:%@,js:'window.ownedAppPath'})===%@)return}catch(e){__ottoAppBrowser.lastEvalError=String(e)};await new Promise(r=>setTimeout(r,40))};throw Error('source address Enter did not recreate native tab')",encoded(self.tabID),encoded(encoded(@"/from-real-address"))];
    [self run:body name:"actual-built-SPA-address-entry-persists-and-recreates-native-tab" then:^{
     [self check:"actual-app-browser-recreated-UI-WK-observed" passed:[self observe:self.tabID name:@"recreated"]];[self closeUI];
    }];
   }}];
  }];
 }];
}
-(void)closeUI{
 [self.view evaluateJavaScript:@"document.querySelector('.browser .tab.active .close').click();void 0" completionHandler:^(id value,NSError *error){@autoreleasepool{
  if(error){[self check:"actual-app-browser-close-tab-DOM-driver" passed:NO];[self finish];return;}
  [self expect:@"!document.querySelector('.browser .tab.active')" name:"actual-built-SPA-close-tab-updates-real-BrowserView" then:^{
   [self later:^{
    [self check:"actual-built-SPA-close-tab-releases-native-WK" passed:self.objects[@"recreated"].view==nil];
    // Use list (the source API has no required GET-by-id route).
    NSString *list=[NSString stringWithFormat:@"const c=await __OTTO_NATIVE__.context(),seed=JSON.parse(sessionStorage.getItem('otto_native_browser_probe_seed'));const r=await fetch(c.apiOrigin+'/api/v1/workspaces/'+seed.workspace+'/browser/tabs',{headers:{Authorization:'Bearer '+localStorage.getItem('otto_token')}});if(!r.ok||(await r.json()).some(t=>t.id===%@))throw Error('real closed tab still persisted')",encoded(self.tabID)];
    [self run:list name:"actual-built-SPA-close-tab-deletes-real-mounted-browser-record" then:^{[self shutdownChild];}];
   }];
  }];
 }}];
}
-(void)shutdownChild{
 [self invoke:@"browser_open" args:@{@"id":@"app_browser_shutdown",@"url":[self.base stringByAppendingString:@"/shutdown"],@"x":@12,@"y":@22,@"width":@140,@"height":@100} name:"actual-app-browser-live-child-before-owned-shutdown" then:^{
  [self check:"actual-app-browser-shutdown-child-borrowed-live-object" passed:[self observe:@"app_browser_shutdown" name:@"shutdown"]&&self.objects[@"shutdown"].view!=nil];self.completed=YES;
#ifdef OTTO_DESKTOP_TELEMETRY_PROBE
  // All browser assertions completed; the independent telemetry watchdog owns
  // the next phase while this actual remote WK child remains alive.
  self.finished=YES;otto_desktop_telemetry_begin();
#else
  [self finish];
#endif
 }];
}
@end
void otto_desktop_browser_observe(const char *name,void *window,void *view){@autoreleasepool{
 if(!NSThread.isMainThread||!browserObservation)return;OttoAppBrowserWeak *objects=[OttoAppBrowserWeak new];objects.window=(__bridge NSWindow*)window;objects.view=(__bridge WKWebView*)view;browserObservation.objects[[NSString stringWithUTF8String:name]]=objects;
}}
void otto_desktop_browser_begin(void *window,void *view){@autoreleasepool{
 browserObservation=[OttoAppBrowserObservation new];browserObservation.main=(__bridge NSWindow*)window;browserObservation.view=(__bridge WKWebView*)view;browserObservation.objects=[NSMutableDictionary dictionary];char *base=ottoDesktopBrowserURL(),*root=ottoDesktopBrowserWorkspaceRoot();browserObservation.base=[NSString stringWithUTF8String:base];browserObservation.root=[NSString stringWithUTF8String:root];free(base);free(root);
 __weak OttoAppBrowserObservation *weak=browserObservation;dispatch_after(dispatch_time(DISPATCH_TIME_NOW,45*NSEC_PER_SEC),dispatch_get_main_queue(),^{@autoreleasepool{OttoAppBrowserObservation *live=weak;if(live&&!live.finished){[live check:"actual-app-browser-owned-watchdog" passed:NO];[live finish];}}});[browserObservation start];
}}
int otto_desktop_browser_after_run(void){@autoreleasepool{if(!browserObservation.completed)return 0;otto_desktop_role_check("actual-app-owned-shutdown-releases-browser-native-WK",browserObservation.objects[@"shutdown"].view==nil);return 1;}}
