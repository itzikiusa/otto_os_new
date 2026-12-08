//go:build darwin && cgo && otto_native_browser_probe
#import <Cocoa/Cocoa.h>
#import <WebKit/WebKit.h>
#import <objc/message.h>
#import <objc/runtime.h>
#include <stdio.h>
#include <stdlib.h>
extern void ottoBrowserProbeReport(char*,int);
extern int ottoBrowserProbeObserve(char*,char*,char*);
extern int ottoBrowserProbeAction(int);
static BOOL check(NSString *name,BOOL passed){ottoBrowserProbeReport((char*)name.UTF8String,passed);return passed;}
static NSString *json(id value){NSData *data=[NSJSONSerialization dataWithJSONObject:value options:NSJSONWritingFragmentsAllowed error:nil];return [[NSString alloc]initWithData:data encoding:NSUTF8StringEncoding];}
// Test-owned WK parameter shape. No file is selected or read.
@interface OttoBrowserPickerParameters:NSObject
@end
@implementation OttoBrowserPickerParameters
-(BOOL)allowsMultipleSelection{return YES;}
-(BOOL)allowsDirectories{return YES;}
@end
@interface OttoBrowserWeak:NSObject
@property(weak) NSWindow *window;
@property(weak) WKWebView *view;
@end
@implementation OttoBrowserWeak @end
@interface OttoBrowserProbe:NSObject
@property(strong) NSWindow *primary;
@property(strong) WKWebView *primaryView;
@property(copy) NSString *base;
@property(strong) NSMutableDictionary<NSString*,OttoBrowserWeak*> *locals;
@property(strong) NSMutableDictionary<NSString*,OttoBrowserWeak*> *tabs;
@property NSUInteger attempts;
@property BOOL finished;
@property NSRect inspectorFrame;
-(void)start;
@end
static OttoBrowserProbe *probe;
@implementation OttoBrowserProbe
-(void)later:(void(^)(void))next{dispatch_after(dispatch_time(DISPATCH_TIME_NOW,70*NSEC_PER_MSEC),dispatch_get_main_queue(),^{@autoreleasepool{next();}});}
-(void)finish{if(self.finished)return;self.finished=YES;ottoBrowserProbeReport("complete",1);}
-(void)expect:(NSString*)script view:(WKWebView*)view name:(NSString*)name then:(void(^)(void))next{
 if(!view){check(name,NO);[self finish];return;}
 [view evaluateJavaScript:script completionHandler:^(id value,NSError *error){@autoreleasepool{
  if(!error&&[value boolValue]){check(name,YES);self.attempts=0;next();return;}
  if(++self.attempts>100){fprintf(stderr,"browser assertion %s: %s URL=%s\n",name.UTF8String,error.localizedDescription.UTF8String?:"condition false",view.URL.absoluteString.UTF8String?:"nil");[view evaluateJavaScript:@"window.browserError||'no client error'" completionHandler:^(id detail,NSError *ignored){@autoreleasepool{fprintf(stderr,"browser client: %s\n",[detail description].UTF8String?:"nil");check(name,NO);[self finish];}}];return;}
  [self later:^{[self expect:script view:view name:name then:next];}];
 }}];
}
-(void)expectNative:(BOOL(^)(void))predicate name:(NSString*)name then:(void(^)(void))next{
 BOOL passed=NO;@autoreleasepool{passed=predicate();}
 if(passed){check(name,YES);self.attempts=0;next();return;}
 if(++self.attempts>100){check(name,NO);self.attempts=0;next();return;}
 [self later:^{[self expectNative:predicate name:name then:next];}];
}
-(void)run:(NSString*)body view:(WKWebView*)view name:(NSString*)name then:(void(^)(void))next{
 NSString *script=[NSString stringWithFormat:@"window.browserStep=0;window.browserError=null;(async()=>{%@;window.browserStep=1})().catch(e=>{window.browserError=String(e);window.browserStep=-1});void 0",body];
 [view evaluateJavaScript:script completionHandler:^(id ignored,NSError *error){@autoreleasepool{
  if(error){fprintf(stderr,"browser driver %s: %s\n",name.UTF8String,error.localizedDescription.UTF8String);check(name,NO);[self finish];return;}
  [self expect:@"window.browserStep===1" view:view name:name then:next];
 }}];
}
-(void)invoke:(NSString*)command arguments:(NSDictionary*)arguments view:(WKWebView*)view name:(NSString*)name then:(void(^)(void))next{
 [self run:[NSString stringWithFormat:@"await __OTTO_NATIVE__.invoke(%@,%@)",json(command),json(arguments)] view:view name:name then:next];
}
-(void)open:(NSString*)identifier path:(NSString*)path view:(WKWebView*)view name:(NSString*)name then:(void(^)(void))next{
 NSString *body=[NSString stringWithFormat:@"await __OTTO_NATIVE__.invoke('browser_open',{id:%@,url:%@,x:50.8,y:70.2,width:320,height:210});for(let i=0;i<100;i++){if(await __OTTO_NATIVE__.invoke('browser_eval',{id:%@,js:%@})==='true')break;await new Promise(r=>setTimeout(r,30))};if(await __OTTO_NATIVE__.invoke('browser_eval',{id:%@,js:%@})!=='true')throw Error('remote page did not load')",json(identifier),json([self.base stringByAppendingString:path]),json(identifier),json([NSString stringWithFormat:@"window.remoteLoaded===true&&window.remotePath===%@",json(path)]),json(identifier),json([NSString stringWithFormat:@"window.remoteLoaded===true&&window.remotePath===%@",json(path)])];
 [self run:body view:view name:name then:next];
}
-(BOOL)observe:(NSString*)identifier caller:(NSString*)caller name:(NSString*)name{return ottoBrowserProbeObserve((char*)caller.UTF8String,(char*)identifier.UTF8String,(char*)name.UTF8String)!=0;}
-(void)start{
 [self expect:@"window.browserReady===true&&browserFirstBridge&&browserContext.label==='main'" view:self.primaryView name:@"browser-main-real-document-start-context" then:^{
  if(!check(@"browser-second-real-native-window-created",ottoBrowserProbeAction(0)!=0&&self.locals[@"w2"].window!=nil)){[self finish];return;}
  [self expect:@"window.browserReady===true&&browserFirstBridge&&browserContext.label==='w2'" view:self.locals[@"w2"].view name:@"browser-secondary-real-document-start-context" then:^{
   [self open:@"a" path:@"/one" view:self.primaryView name:@"browser-open-real-framing-denied-http-page" then:^{[self first];}];
  }];
 }];
}
-(void)first{
 if(!check(@"browser-borrowed-tab-actual-object-observed",[self observe:@"a" caller:@"main" name:@"a"])){[self finish];return;}
 @autoreleasepool{
  WKWebView *view=self.tabs[@"a"].view;NSView *parent=self.primary.contentView;
  check(@"browser-real-distinct-wk-child-in-current-window",view&&view!=self.primaryView&&view.window==self.primary&&view.superview==parent);
  NSRect expected=NSMakeRect(50,parent.isFlipped?70:parent.frame.size.height-70-210,320,210);
  check(@"browser-source-logical-integer-top-left-geometry",NSEqualRects(view.frame,expected));
  check(@"browser-fresh-empty-ucc-persistent-store-no-wails-scheme",view.configuration.userContentController!=self.primaryView.configuration.userContentController&&view.configuration.userContentController.userScripts.count==0&&view.configuration.websiteDataStore.persistent&&[view.configuration urlSchemeHandlerForURLScheme:@"wails"]==nil);
 }
 NSString *body=@"for(const [js,want] of [['1','1'],[\"'string'\",'\"string\"'],['({a:1})','{\"a\":1}'],['null','null'],['undefined',''],[\"throw new Error('source ignored NSError')\",'']]){const got=await __OTTO_NATIVE__.invoke('browser_eval',{id:'a',js});if(got!==want)throw Error(js+': '+JSON.stringify(got))};if(await __OTTO_NATIVE__.invoke('browser_eval',{id:'a',js:'typeof __OTTO_NATIVE__'})!=='\"undefined\"')throw Error('remote bridge present');if(!(await __OTTO_NATIVE__.invoke('browser_eval',{id:'a',js:'document.cookie'})).includes('otto_browser_private_fixture=persistent'))throw Error('source persistent cookie absent')";
 [self sourceCallbacks:^{
 [self run:body view:self.primaryView name:@"browser-source-eval-json-null-undefined-error-and-remote-no-bridge" then:^{
  check(@"browser-canceled-borrowed-observation-skips-callback",ottoBrowserProbeAction(3)!=0);
  [self navigate];
 }];
 }];
}
-(void)sourceCallbacks:(void(^)(void))next{
 id<WKUIDelegate> delegate=self.tabs[@"a"].view.UIDelegate;
 SEL permission=@selector(webView:requestMediaCapturePermissionForOrigin:initiatedByFrame:type:decisionHandler:);
 BOOL hasPermission=[delegate respondsToSelector:permission];
 check(@"browser-source-media-permission-delegate-present-without-capture",hasPermission);
 if(hasPermission){
  __block BOOL called=NO,granted=NO;
  [delegate webView:self.tabs[@"a"].view requestMediaCapturePermissionForOrigin:nil initiatedByFrame:nil type:WKMediaCaptureTypeCameraAndMicrophone decisionHandler:^(WKPermissionDecision decision){called=YES;granted=decision==WKPermissionDecisionGrant;}];
  check(@"browser-source-default-media-decision-grants-callback-only-no-TCC",called&&granted);
 }
 SEL picker=@selector(webView:runOpenPanelWithParameters:initiatedByFrame:completionHandler:);
 BOOL hasPicker=[delegate respondsToSelector:picker];check(@"browser-source-native-upload-picker-delegate-present",hasPicker);
 if(!hasPicker){next();return;}
 // A timer cancels this fixture's modal panel without selecting a file. Its
 // owned process uses a private HOME/CFFIXED_USER_HOME and empty TMPDIR.
 __block BOOL flags=NO,callback=NO,canceled=NO;
 dispatch_after(dispatch_time(DISPATCH_TIME_NOW,500*NSEC_PER_MSEC),dispatch_get_main_queue(),^{@autoreleasepool{
  NSWindow *modal=NSApp.modalWindow;
  if([modal isKindOfClass:NSOpenPanel.class]){NSOpenPanel *panel=(NSOpenPanel*)modal;flags=panel.canChooseFiles&&panel.canChooseDirectories&&panel.allowsMultipleSelection;[panel cancel:nil];}
  else [NSApp abortModal];
 }});
 OttoBrowserPickerParameters *parameters=[OttoBrowserPickerParameters new];
 [delegate webView:self.tabs[@"a"].view runOpenPanelWithParameters:(WKOpenPanelParameters*)parameters initiatedByFrame:nil completionHandler:^(NSArray<NSURL*> *urls){callback=YES;canceled=urls==nil;}];
 check(@"browser-source-private-canceled-native-upload-picker-flags-and-null-result",flags&&callback&&canceled);next();
}
-(void)navigate{
 [self invoke:@"browser_navigate" arguments:@{@"id":@"a",@"url":[self.base stringByAppendingString:@"/two"]} view:self.primaryView name:@"browser-navigate-real-command" then:^{
  [self expect:[NSString stringWithFormat:@"browserURL.some(e=>e[0]==='a'&&e[1]===%@)",json([self.base stringByAppendingString:@"/two"])] view:self.primaryView name:@"browser-navigation-policy-tuple-delivered-to-captured-owner" then:^{
   [self expect:@"browserURL.length===0" view:self.locals[@"w2"].view name:@"browser-url-event-not-broadcast-to-other-window" then:^{
    [self run:[NSString stringWithFormat:@"await __OTTO_NATIVE__.invoke('browser_eval',{id:'a',js:%@})",json([NSString stringWithFormat:@"window.open('%@/popup','_blank');void 0",self.base])] view:self.primaryView name:@"browser-real-popup-request-evaluated" then:^{
     [self expect:[NSString stringWithFormat:@"browserNewTab.includes(%@)",json([self.base stringByAppendingString:@"/popup"])] view:self.primaryView name:@"browser-window-open-emits-real-owner-new-tab-request" then:^{[self denied];}];
    }];
   }];
  }];
 }];
}
-(void)denied{
 NSString *body=@"for(const op of ['browser_navigate','browser_bounds','browser_show','browser_hide','browser_reload','browser_close','browser_devtools']){await __OTTO_NATIVE__.invoke(op,{id:'missing',url:'javascript:bad',x:0,y:0,width:0,height:0})};let denied=false;try{await __OTTO_NATIVE__.invoke('browser_open',{id:'forbidden',url:'file:///etc/passwd',x:0,y:0,width:1,height:1})}catch(e){denied=String(e).includes(\"unsupported url scheme 'file:'\")};if(!denied)throw Error('file open allowed');let invalid=false;try{await __OTTO_NATIVE__.invoke('browser_open',{id:'.invalid',url:'about:blank',x:0,y:0,width:1,height:1})}catch(e){invalid=String(e).includes('Window labels must only include')};if(!invalid)throw Error('invalid source label allowed');let missing=false;try{await __OTTO_NATIVE__.invoke('browser_eval',{id:'missing',js:'1'})}catch(e){missing=String(e).includes('no live webview for tab missing')};if(!missing)throw Error('missing eval succeeded');await __OTTO_NATIVE__.invoke('browser_eval',{id:'a',js:\"location.href='file:///etc/passwd';void 0\"})";
 [self run:body view:self.primaryView name:@"browser-source-invalid-url-label-missing-order-and-noop-commands" then:^{
  [self later:^{
   @autoreleasepool{check(@"browser-page-driven-file-navigation-does-not-change-actual-url",[self.tabs[@"a"].view.URL.scheme isEqual:@"http"]);}
   [self reload];
  }];
 }];
}
-(void)reload{
 [self run:@"window.beforeBrowserReload=await __OTTO_NATIVE__.invoke('browser_eval',{id:'a',js:'window.remoteDocument'});await __OTTO_NATIVE__.invoke('browser_reload',{id:'a'});for(let i=0;i<100;i++){const now=await __OTTO_NATIVE__.invoke('browser_eval',{id:'a',js:'window.remoteDocument'});if(now&&now!==beforeBrowserReload){window.browserReloaded=true;break};await new Promise(r=>setTimeout(r,30))};if(!window.browserReloaded)throw Error('browser reload did not replace document')" view:self.primaryView name:@"browser-reload-real-web-document" then:^{
  check(@"browser-reload-preserves-native-wk-identity",[self observe:@"a" caller:@"main" name:@"a-reloaded"]&&self.tabs[@"a"].view==self.tabs[@"a-reloaded"].view);
  [self invoke:@"browser_bounds" arguments:@{@"id":@"a",@"x":@(-4.9),@"y":@12.9,@"width":@0,@"height":@(-2)} view:self.primaryView name:@"browser-bounds-source-minimum-real-effect" then:^{
   @autoreleasepool{WKWebView *v=self.tabs[@"a"].view;NSView *p=v.superview;check(@"browser-bounds-unclamped-origin-min1-and-flippedness",NSEqualRects(v.frame,NSMakeRect(-4,p.isFlipped?12:p.frame.size.height-12-1,1,1)));}
   [self reused];
  }];
 }];
}
-(void)reused{
 [self open:@"a" path:@"/three" view:self.locals[@"w2"].view name:@"browser-global-id-reopened-from-different-local-caller" then:^{
  check(@"browser-global-id-reuse-keeps-original-real-window-and-view",[self observe:@"a" caller:@"w2" name:@"a-reused"]&&self.tabs[@"a"].view==self.tabs[@"a-reused"].view&&self.tabs[@"a-reused"].window==self.primary);
  [self expect:[NSString stringWithFormat:@"browserURL.some(e=>e[0]==='a'&&e[1]===%@)",json([self.base stringByAppendingString:@"/three"])] view:self.primaryView name:@"browser-global-id-reuse-keeps-original-event-owner" then:^{
   [self expect:@"!browserURL.some(e=>e[0]==='a')&&browserNewTab.length===0" view:self.locals[@"w2"].view name:@"browser-global-id-reuse-does-not-retarget-events" then:^{
    [self open:@"b" path:@"/b" view:self.locals[@"w2"].view name:@"browser-secondary-creates-own-real-child" then:^{
     check(@"browser-secondary-tab-distinct-physical-owner",[self observe:@"b" caller:@"w2" name:@"b"]&&self.tabs[@"b"].window==self.locals[@"w2"].window&&self.tabs[@"a"].view!=self.tabs[@"b"].view);
     [self visibility];
    }];
   }];
  }];
 }];
}
-(void)visibility{
 [self invoke:@"browser_hide_all" arguments:@{} view:self.primaryView name:@"browser-hide-all-real-main-scope" then:^{
  check(@"browser-hide-all-affects-only-current-physical-window",self.tabs[@"a"].view.hidden&&!self.tabs[@"b"].view.hidden);
  [self invoke:@"browser_show" arguments:@{@"id":@"a"} view:self.primaryView name:@"browser-show-real-effect" then:^{
   [self invoke:@"browser_hide" arguments:@{@"id":@"a"} view:self.locals[@"w2"].view name:@"browser-global-id-hide-real-effect" then:^{
    check(@"browser-hide-existing-global-id-can-target-original-window",self.tabs[@"a"].view.hidden&&!self.tabs[@"b"].view.hidden);
    [self invoke:@"browser_show" arguments:@{@"id":@"a"} view:self.primaryView name:@"browser-show-restores-real-child" then:^{[self inspector];}];
   }];
  }];
 }];
}
-(id)inspectorTool{WKWebView *view=self.tabs[@"b"].view;SEL selector=NSSelectorFromString(@"_inspector");if(![view respondsToSelector:selector])return nil;return ((id(*)(id,SEL))objc_msgSend)(view,selector);}
-(void)inspector{
 self.inspectorFrame=self.tabs[@"b"].view.frame;
 [self invoke:@"browser_devtools" arguments:@{@"id":@"b"} view:self.locals[@"w2"].view name:@"browser-real-detached-inspector-open-command" then:^{
  [self expectNative:^BOOL{
   id inspector=[self inspectorTool];SEL visible=NSSelectorFromString(@"isVisible"),frontend=NSSelectorFromString(@"inspectorWebView");
   BOOL shown=inspector&&[inspector respondsToSelector:visible]&&((BOOL(*)(id,SEL))objc_msgSend)(inspector,visible);
   WKWebView *inspectorView=inspector&&[inspector respondsToSelector:frontend]?((id(*)(id,SEL))objc_msgSend)(inspector,frontend):nil;
   BOOL detached=inspectorView.window&&inspectorView.window!=self.tabs[@"b"].view.window;
   BOOL sameFrame=NSEqualRects(self.tabs[@"b"].view.frame,self.inspectorFrame);
   if(self.attempts==0||self.attempts==100)fprintf(stderr,"browser inspector open: class=%s visible=%d frontendSelector=%d frontendWindow=%p tabWindow=%p sameFrame=%d\n",inspector?object_getClassName(inspector):"nil",shown,[inspector respondsToSelector:frontend],(__bridge void*)inspectorView.window,(__bridge void*)self.tabs[@"b"].view.window,sameFrame);
   return shown&&detached&&sameFrame;
  } name:@"browser-inspector-visible-detached-without-changing-child-frame" then:^{
   [self invoke:@"browser_devtools" arguments:@{@"id":@"b"} view:self.locals[@"w2"].view name:@"browser-real-inspector-close-toggle-command" then:^{
    [self expectNative:^BOOL{
     id tool=[self inspectorTool];SEL visible=NSSelectorFromString(@"isVisible");
     BOOL closed=tool&&[tool respondsToSelector:visible]&&!((BOOL(*)(id,SEL))objc_msgSend)(tool,visible);
     BOOL sameFrame=NSEqualRects(self.tabs[@"b"].view.frame,self.inspectorFrame);
     if(self.attempts==0||self.attempts==100)fprintf(stderr,"browser inspector close: closed=%d sameFrame=%d\n",closed,sameFrame);
     return closed&&sameFrame;
    } name:@"browser-inspector-toggle-closes-native-inspector" then:^{[self closeTabs];}];
   }];
  }];
 }];
}
-(void)closeTabs{
 [self invoke:@"browser_close_all" arguments:@{} view:self.primaryView name:@"browser-close-all-real-main-window-scope" then:^{
  [self later:^{@autoreleasepool{check(@"browser-close-all-releases-main-tab-preserves-other-window",self.tabs[@"a"].view==nil&&self.tabs[@"b"].view!=nil);}
   [self open:@"d" path:@"/d" view:self.primaryView name:@"browser-new-tab-after-close-all-real-creation" then:^{
    check(@"browser-direct-close-tab-observed-before-close",[self observe:@"d" caller:@"main" name:@"d"]);
    [self invoke:@"browser_close" arguments:@{@"id":@"d"} view:self.locals[@"w2"].view name:@"browser-close-existing-global-tab-from-another-window" then:^{
     [self later:^{@autoreleasepool{check(@"browser-close-releases-global-tab-real-native-object",self.tabs[@"d"].view==nil);}
      [self open:@"e" path:@"/owner-before-reload" view:self.primaryView name:@"browser-existing-remote-tab-before-local-owner-reload" then:^{
       check(@"browser-pre-reload-remote-object-observed",[self observe:@"e" caller:@"main" name:@"e"]);[self hostReload];
      }];
     }];
    }];
   }];
  }];
 }];
}
-(void)hostReload{
 [self.primaryView evaluateJavaScript:@"location.reload();void 0" completionHandler:^(id value,NSError *error){@autoreleasepool{
  if(error){check(@"browser-host-reload-dispatch",NO);[self finish];return;}
  [self later:^{[self expect:@"window.browserReady===true&&browserContext.label==='main'" view:self.primaryView name:@"browser-local-owner-reload-restores-real-native-context" then:^{
   check(@"browser-stale-owner-generation-denied-at-native-boundary",ottoBrowserProbeAction(2)!=0);
   [self invoke:@"browser_navigate" arguments:@{@"id":@"e",@"url":[self.base stringByAppendingString:@"/owner-after-reload"]} view:self.primaryView name:@"browser-existing-tab-navigation-after-local-owner-reload" then:^{
    [self expect:[NSString stringWithFormat:@"browserURL.some(e=>e[0]==='e'&&e[1]===%@)",json([self.base stringByAppendingString:@"/owner-after-reload"])] view:self.primaryView name:@"browser-captured-owner-event-resolves-fresh-live-generation" then:^{
     check(@"browser-local-owner-reload-preserves-existing-remote-wk",[self observe:@"e" caller:@"main" name:@"e-reloaded"]&&self.tabs[@"e"].view==self.tabs[@"e-reloaded"].view);
     [self open:@"c" path:@"/c" view:self.primaryView name:@"browser-fresh-owner-generation-still-creates-real-remote-tab" then:^{
      check(@"browser-fresh-generation-child-native-observation",[self observe:@"c" caller:@"main" name:@"c"]);[self finishCleanup];
     }];
    }];
   }];
  }];}];
 }}];
}
-(void)finishCleanup{
 check(@"browser-parent-window-close-real-request",ottoBrowserProbeAction(1)!=0);
 [self later:^{
  @autoreleasepool{check(@"browser-parent-close-revokes-and-releases-real-remote-child",self.tabs[@"b"].view==nil&&self.locals[@"w2"].window==nil&&self.locals[@"w2"].view==nil);}
  check(@"browser-backend-explicit-real-cleanup",ottoBrowserProbeAction(4)!=0);
  [self later:^{
   @autoreleasepool{check(@"browser-backend-close-releases-remaining-remote-child",self.tabs[@"c"].view==nil&&self.tabs[@"e"].view==nil);}
   check(@"browser-closed-backend-rejects-future-borrowed-observations",ottoBrowserProbeAction(5)!=0);
   [self expect:@"browserReady&&typeof __OTTO_NATIVE__==='object'" view:self.primaryView name:@"browser-cleanup-preserves-local-wails-bridge" then:^{[self finish];}];
  }];
 }];
}
@end
void otto_browser_probe_created(const char *label,void *window,void *view){@autoreleasepool{if(!probe)return;OttoBrowserWeak *entry=[OttoBrowserWeak new];entry.window=(__bridge NSWindow*)window;entry.view=(__bridge WKWebView*)view;probe.locals[[NSString stringWithUTF8String:label]]=entry;}}
void otto_browser_probe_observe(const char *name,void *window,void *view){@autoreleasepool{OttoBrowserWeak *entry=[OttoBrowserWeak new];entry.window=(__bridge NSWindow*)window;entry.view=(__bridge WKWebView*)view;probe.tabs[[NSString stringWithUTF8String:name]]=entry;}}
void otto_browser_probe_start(void *window,void *view,const char *base){@autoreleasepool{probe=[OttoBrowserProbe new];probe.primary=(__bridge NSWindow*)window;probe.primaryView=(__bridge WKWebView*)view;probe.base=[NSString stringWithUTF8String:base];probe.locals=[NSMutableDictionary dictionary];probe.tabs=[NSMutableDictionary dictionary];[probe later:^{[probe start];}];}}
