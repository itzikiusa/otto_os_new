//go:build darwin && cgo
#import <Cocoa/Cocoa.h>
#import <WebKit/WebKit.h>
#import <objc/message.h>
#include <stdint.h>
#include <stdlib.h>
#include <string.h>
#include <math.h>
#include <limits.h>
extern int ottoBrowserAllowed(uint64_t);
extern int ottoBrowserNewWindowAllowed(uint64_t,char*);
extern int ottoBrowserValidLabel(char*);
extern int ottoBrowserEvent(uint64_t,char*,char*,char*,int);
extern void ottoBrowserEval(uint64_t,uint64_t,char*,char*);
extern char *ottoBrowserObserve(uint64_t,uint64_t,void*,void*);
extern void ottoBrowserReleased(uint64_t);

static char *answer(id result,NSString *error){
 NSDictionary *envelope=error?@{@"error":error}:@{@"result":result?:NSNull.null};
 NSData *raw=[NSJSONSerialization dataWithJSONObject:envelope options:0 error:nil];
 return strdup([[NSString alloc]initWithData:raw encoding:NSUTF8StringEncoding].UTF8String);
}
@interface OttoBrowserTab:NSObject<WKNavigationDelegate,WKUIDelegate>
@property uint64_t owner;
@property(copy) NSString *identifier;
@property(copy) NSString *host;
@property(weak) NSWindow *window;
@property(strong) WKWebView *view;
@property(strong) id closedObserver;
@property(strong) NSMutableSet<NSNumber*> *evals;
-(void)destroy;
@end
@interface OttoBrowserState:NSObject
@property(strong) NSMutableDictionary<NSString*,OttoBrowserTab*> *tabs;
@end
@implementation OttoBrowserState
-(instancetype)init{if((self=[super init]))_tabs=[NSMutableDictionary dictionary];return self;}
@end
static NSMutableDictionary<NSNumber*,OttoBrowserState*> *owners;
static NSUUID *ottoBrowserDataStoreIdentifier(void){
 // Deterministic UUID isolating in-app browser tabs from Otto's host WKWebsiteDataStore on macOS 14+.
 static NSUUID *storeID;
 static dispatch_once_t onceToken;
 dispatch_once(&onceToken,^{storeID=[[NSUUID alloc]initWithUUIDString:@"6F4B8D7E-3C2A-4D91-9A6B-7E2F1B4C8D90"];});
 return storeID;
}
@implementation OttoBrowserTab
-(void)destroy{
 uint64_t owner=self.owner;self.owner=0;
 if(self.closedObserver){[NSNotificationCenter.defaultCenter removeObserver:self.closedObserver];self.closedObserver=nil;}
 self.view.navigationDelegate=nil;self.view.UIDelegate=nil;
 [self.view stopLoading];
 if([self.view respondsToSelector:NSSelectorFromString(@"_inspector")]){
  id inspector=((id(*)(id,SEL))objc_msgSend)(self.view,NSSelectorFromString(@"_inspector"));
  if([inspector respondsToSelector:@selector(close)])((void(*)(id,SEL))objc_msgSend)(inspector,@selector(close));
 }
 [self.view removeFromSuperview];self.view=nil;self.window=nil;
 for(NSNumber *ticket in self.evals){ottoBrowserEval(owner,ticket.unsignedLongLongValue,"","eval callback never fired");}
 [self.evals removeAllObjects];
}
-(void)webView:(WKWebView*)view decidePolicyForNavigationAction:(WKNavigationAction*)action decisionHandler:(void(^)(WKNavigationActionPolicy))handler{
 @autoreleasepool{
  if(!self.owner||!ottoBrowserAllowed(self.owner)){handler(WKNavigationActionPolicyCancel);return;}
  // Wry0.57 cancels download actions without a configured download handler
  // before invoking the application's URL callback. Response policy is Allow.
  if([action respondsToSelector:@selector(shouldPerformDownload)]&&action.shouldPerformDownload){handler(WKNavigationActionPolicyCancel);return;}
  NSString *url=action.request.URL.absoluteString;
  if(!action.targetFrame){
   // WebKit sends new-window actions through policy before its UI delegate.
   // Reporting an opener URL here can make the host reload the opener.
   BOOL allowed=url&&ottoBrowserNewWindowAllowed(self.owner,(char*)url.UTF8String);
   handler(allowed?WKNavigationActionPolicyAllow:WKNavigationActionPolicyCancel);
   return;
  }
  BOOL allowed=url&&ottoBrowserEvent(self.owner,(char*)self.host.UTF8String,(char*)self.identifier.UTF8String,(char*)url.UTF8String,0);
  handler(allowed?WKNavigationActionPolicyAllow:WKNavigationActionPolicyCancel);
 }
}
-(WKWebView*)webView:(WKWebView*)view createWebViewWithConfiguration:(WKWebViewConfiguration*)config forNavigationAction:(WKNavigationAction*)action windowFeatures:(WKWindowFeatures*)features{
 @autoreleasepool{
  NSString *url=action.request.URL.absoluteString;
  if(self.owner&&url)ottoBrowserEvent(self.owner,(char*)self.host.UTF8String,(char*)self.identifier.UTF8String,(char*)url.UTF8String,1);
  return nil;
 }
}
-(void)webView:(WKWebView*)view requestMediaCapturePermissionForOrigin:(WKSecurityOrigin*)origin initiatedByFrame:(WKFrameInfo*)frame type:(WKMediaCaptureType)type decisionHandler:(void(^)(WKPermissionDecision))handler{
 @autoreleasepool{
  // Exact Wry0.57 default with no app permission handler. This is only the
  // WebKit decision; macOS capture permission/entitlements remain OS-owned.
  handler(self.owner&&ottoBrowserAllowed(self.owner)?WKPermissionDecisionGrant:WKPermissionDecisionDeny);
 }
}
-(void)webView:(WKWebView*)view runOpenPanelWithParameters:(WKOpenPanelParameters*)parameters initiatedByFrame:(WKFrameInfo*)frame completionHandler:(void(^)(NSArray<NSURL*>*))handler{
 @autoreleasepool{
  if(!self.owner||!ottoBrowserAllowed(self.owner)){handler(nil);return;}
  // Retain the delegate through the source nested modal loop; teardown may
  // revoke/remove its registry entry while the picker is still displayed.
  OttoBrowserTab *live=self;
  NSOpenPanel *panel=[NSOpenPanel openPanel];panel.canChooseFiles=YES;
  panel.allowsMultipleSelection=parameters.allowsMultipleSelection;
  panel.canChooseDirectories=parameters.allowsDirectories;
  NSModalResponse response=[panel runModal];
  handler(live.owner&&response==NSModalResponseOK?panel.URLs:nil);
 }
}
@end
static int32_t rustI32(double value){if(isnan(value))return 0;if(value>=INT32_MAX)return INT32_MAX;if(value<=INT32_MIN)return INT32_MIN;return (int32_t)value;}
static uint32_t rustU32(double value){if(isnan(value)||value<=0)return 0;if(value>=UINT32_MAX)return UINT32_MAX;return (uint32_t)value;}
static NSRect childRect(NSView *parent,NSDictionary *rect,BOOL initial){
 // Source Wry converts logical position/size to integer coordinates, then
 // translates from window-top-left using the actual parent flippedness.
 double x=rustI32([rect[@"x"]doubleValue]),y=rustI32([rect[@"y"]doubleValue]);
 double w=MAX(1,[rect[@"width"]doubleValue]),h=MAX(1,[rect[@"height"]doubleValue]);
 double width=initial?rustU32(w):rustI32(w),height=initial?rustU32(h):rustI32(h);
 return NSMakeRect(x,parent.isFlipped?y:parent.frame.size.height-y-height,width,height);
}
static void removeTab(OttoBrowserState *state,OttoBrowserTab *tab){
 if(!tab)return;[tab destroy];if(state.tabs[tab.identifier]==tab)[state.tabs removeObjectForKey:tab.identifier];
}
static char *perform(uint64_t owner,uint64_t ticket,NSWindow *window,WKWebView *local,NSString *host,NSString *op,NSDictionary *args){
 if(!NSThread.isMainThread)return answer(nil,@"native browser operation requires AppKit main queue");
 if(!ottoBrowserAllowed(owner))return answer(nil,@"native browser owner is closed");
 if(!window||!local||local.window!=window)return answer(nil,@"native browser current window lease is unavailable");
 if(!owners)owners=[NSMutableDictionary dictionary];
 OttoBrowserState *state=owners[@(owner)];if(!state){state=[OttoBrowserState new];owners[@(owner)]=state;}
 NSString *identifier=args[@"id"]?:@"";OttoBrowserTab *tab=state.tabs[identifier];
 // C logical expressions have type int; boxing them directly produces JSON
 // 0/1 instead of the protocol boolean required by Backend.Has.
 if([op isEqual:@"has"])return answer(tab.view!=nil&&tab.window!=nil?@YES:@NO,nil);
 if([op isEqual:@"clear-data"]){
  if(@available(macOS 14.0,*)){
   WKWebsiteDataStore *tabStore=[WKWebsiteDataStore dataStoreForIdentifier:ottoBrowserDataStoreIdentifier()];
   NSSet<NSString*> *allTypes=[WKWebsiteDataStore allWebsiteDataTypes];
   [tabStore removeDataOfTypes:allTypes modifiedSince:[NSDate distantPast] completionHandler:^{}];
   return answer(nil,nil);
  }
  return answer(nil,@"clearing browser data requires macOS 14 or newer so Otto's own web store stays isolated");
 }
 if([op isEqual:@"hide-all"]||[op isEqual:@"close-all"]){
  for(OttoBrowserTab *candidate in state.tabs.allValues){if(candidate.view.window==window){if([op isEqual:@"hide-all"])candidate.view.hidden=YES;else removeTab(state,candidate);}}
  return answer(nil,nil);
 }
 if([op isEqual:@"open"]){
  NSURL *url=[NSURL URLWithString:args[@"url"]];if(!url)return answer(nil,@"native browser URL conversion failed");
  if(!tab){
   if(!ottoBrowserValidLabel((char*)identifier.UTF8String))return answer(nil,@"Window labels must only include alphanumeric characters, `-`, `/`, `:` and `_`.");
   NSView *parent=window.contentView;if(!parent)return answer(nil,@"native browser parent view is unavailable");
   WKWebViewConfiguration *configuration=[WKWebViewConfiguration new];
   configuration.userContentController=[WKUserContentController new];
   if(@available(macOS 14.0,*)){
    configuration.websiteDataStore=[WKWebsiteDataStore dataStoreForIdentifier:ottoBrowserDataStoreIdentifier()];
   }else{
    configuration.websiteDataStore=local.configuration.websiteDataStore;
   }
   configuration.preferences.javaScriptCanOpenWindowsAutomatically=YES;
   [configuration.preferences setValue:@YES forKey:@"developerExtrasEnabled"];
   tab=[OttoBrowserTab new];tab.owner=owner;tab.identifier=identifier;tab.host=host;tab.window=window;tab.evals=[NSMutableSet set];
   tab.view=[[WKWebView alloc]initWithFrame:childRect(parent,args[@"rect"],YES) configuration:configuration];
   tab.view.navigationDelegate=tab;tab.view.UIDelegate=tab;
   [parent addSubview:tab.view];state.tabs[identifier]=tab;
   __weak OttoBrowserTab *weakTab=tab;__weak OttoBrowserState *weakState=state;
   tab.closedObserver=[NSNotificationCenter.defaultCenter addObserverForName:NSWindowWillCloseNotification object:window queue:nil usingBlock:^(NSNotification *note){@autoreleasepool{removeTab(weakState,weakTab);}}];
  }else{tab.view.frame=childRect(tab.view.superview,args[@"rect"],NO);}
  [tab.view loadRequest:[NSURLRequest requestWithURL:url]];tab.view.hidden=NO;return answer(nil,nil);
 }
 if(!tab.view){if([op isEqual:@"eval"]||[op isEqual:@"observe"])return answer(nil,[NSString stringWithFormat:@"no live webview for tab %@",identifier]);return answer(nil,nil);}
 if([op isEqual:@"bounds"]){tab.view.frame=childRect(tab.view.superview,args[@"rect"],NO);return answer(nil,nil);}
 if([op isEqual:@"navigate"]){NSURL *url=[NSURL URLWithString:args[@"url"]];if(!url)return answer(nil,@"native browser URL conversion failed");[tab.view loadRequest:[NSURLRequest requestWithURL:url]];return answer(nil,nil);}
 if([op isEqual:@"show"]||[op isEqual:@"hide"]){tab.view.hidden=[op isEqual:@"hide"];return answer(nil,nil);}
 if([op isEqual:@"close"]){removeTab(state,tab);return answer(nil,nil);}
 if([op isEqual:@"reload"]){[tab.view evaluateJavaScript:@"location.reload()" completionHandler:nil];return answer(nil,nil);}
 if([op isEqual:@"observe"]){char *failure=ottoBrowserObserve(owner,ticket,(__bridge void*)tab.view.window,(__bridge void*)tab.view);if(failure){NSString *message=[NSString stringWithUTF8String:failure];free(failure);return answer(nil,message);}return answer(nil,nil);}
 if([op isEqual:@"eval"]){
  [tab.evals addObject:@(ticket)];__weak OttoBrowserTab *weakTab=tab;
  [tab.view evaluateJavaScript:args[@"js"] completionHandler:^(id value,NSError *ignored){@autoreleasepool{
   OttoBrowserTab *current=weakTab;if(!current.owner||![current.evals containsObject:@(ticket)])return;
   [current.evals removeObject:@(ticket)];NSString *result=@"";NSString *failure=nil;
   // Exact Wry0.57 macOS callback: NSError ignored; nil is empty; NSNull
   // serializes to null and all other results use JSON FragmentsAllowed.
   if(value){NSError *error=nil;NSData *raw=[NSJSONSerialization dataWithJSONObject:value options:NSJSONWritingFragmentsAllowed error:&error];if(raw)result=[[NSString alloc]initWithData:raw encoding:NSUTF8StringEncoding];else failure=error.localizedDescription?:@"native browser eval serialization failed";}
   ottoBrowserEval(owner,ticket,(char*)result.UTF8String,(char*)failure.UTF8String);
  }}];return answer(nil,nil);
 }
 if([op isEqual:@"devtools"]){
  SEL selector=NSSelectorFromString(@"_inspector");if(![tab.view respondsToSelector:selector])return answer(nil,@"native WebKit inspector is unavailable");
  id inspector=((id(*)(id,SEL))objc_msgSend)(tab.view,selector);SEL visible=NSSelectorFromString(@"isVisible"),show=NSSelectorFromString(@"show"),detach=NSSelectorFromString(@"detach"),close=NSSelectorFromString(@"close");
  if(!inspector||![inspector respondsToSelector:visible]||![inspector respondsToSelector:show]||![inspector respondsToSelector:detach]||![inspector respondsToSelector:close])return answer(nil,@"native WebKit inspector selectors are unavailable");
  // Actual probe4 demonstrated WebKit platformDetach expanding this child
  // to its parent's width (WebInspectorUIProxyMac.mm:817-828). The source
  // command promises detached inspection without changing the SPA's panel.
  // Preserve that owned rectangle across the native inspector operation.
  NSRect panelFrame=tab.view.frame;
  @try{
   if(((BOOL(*)(id,SEL))objc_msgSend)(inspector,visible))((void(*)(id,SEL))objc_msgSend)(inspector,close);else{((void(*)(id,SEL))objc_msgSend)(inspector,show);((void(*)(id,SEL))objc_msgSend)(inspector,detach);}
  }@finally{tab.view.frame=panelFrame;}
  return answer(nil,nil);
 }
 return answer(nil,@"unknown native browser operation");
}
char *otto_browser_execute(uint64_t owner,uint64_t ticket,void *window,void *view,const char *host,const char *operation,const char *arguments){
 @autoreleasepool{
  NSString *op=[NSString stringWithUTF8String:operation];
  if([op isEqual:@"release"]){
   // No borrowed pointer is captured. Backend shutdown first revokes the Go
   // owner; native cleanup then zeros delegates before Go removes the token.
   void(^cleanup)(void)=^{@autoreleasepool{OttoBrowserState *state=owners[@(owner)];for(OttoBrowserTab *tab in state.tabs.allValues)removeTab(state,tab);[owners removeObjectForKey:@(owner)];ottoBrowserReleased(owner);}};
   if(NSThread.isMainThread)cleanup();else dispatch_async(dispatch_get_main_queue(),cleanup);
   return answer(nil,nil);
  }
  @try{
   NSData *data=[[NSString stringWithUTF8String:arguments]dataUsingEncoding:NSUTF8StringEncoding];NSDictionary *args=[NSJSONSerialization JSONObjectWithData:data options:0 error:nil];
   return perform(owner,ticket,(__bridge NSWindow*)window,(__bridge WKWebView*)view,[NSString stringWithUTF8String:host],op,args);
  }@catch(NSException *exception){return answer(nil,exception.reason?:@"native browser operation raised an exception");}
 }
}
