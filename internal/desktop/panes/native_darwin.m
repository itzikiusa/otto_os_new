//go:build darwin && cgo

#import <Cocoa/Cocoa.h>
#import <WebKit/WebKit.h>
#import "../nativebridge/ui_delegate_darwin.h"
#import "../nativebridge/delegate_darwin.h"
#include <stdint.h>
extern int ottoPanesAllowed(uintptr_t,uint64_t);
extern void ottoPanesComplete(uintptr_t,uint64_t,char *,char *);
extern int ottoPanesAttach(uintptr_t,char *,char *,char *,void *,void *);
extern int ottoPanesMoved(uintptr_t,char *,char *);
extern void ottoPanesDetach(uintptr_t,char *);
extern int ottoPanesWindowEvent(uintptr_t,char *,int);
extern void ottoPanesClosed(uintptr_t);

static NSString *json(id value){NSData *data=[NSJSONSerialization dataWithJSONObject:value?:NSNull.null options:NSJSONWritingFragmentsAllowed error:nil];return [[NSString alloc]initWithData:data encoding:NSUTF8StringEncoding];}
static NSString *companion(NSString *host){return [@"otto-pane-window-" stringByAppendingString:host];}
static double globalTop(void){return NSScreen.screens.count?NSMaxY(NSScreen.screens[0].frame):0;}
static NSRect logicalRect(NSRect value){return NSMakeRect(value.origin.x,globalTop()-NSMaxY(value),value.size.width,value.size.height);}
static NSRect frameFrom(NSDictionary *value){return NSMakeRect([value[@"x"]doubleValue],[value[@"y"]doubleValue],[value[@"width"]doubleValue],[value[@"height"]doubleValue]);}
static NSDictionary *frameJSON(NSRect frame){return @{@"x":@(frame.origin.x),@"y":@(frame.origin.y),@"width":@(frame.size.width),@"height":@(frame.size.height)};}
static BOOL fullscreen(NSWindow *window){return (window.styleMask&NSWindowStyleMaskFullScreen)!=0;}
static NSRect fit(NSRect frame){
 NSArray<NSScreen*> *screens=NSScreen.screens;if(!screens.count)return frame;
 BOOL visible=NO;for(NSScreen *screen in screens){NSRect r=logicalRect(screen.visibleFrame);if(NSMaxX(frame)>NSMinX(r)+40&&NSMinX(frame)<NSMaxX(r)-40&&NSMinY(frame)>=NSMinY(r)-20&&NSMinY(frame)<NSMaxY(r)-40){visible=YES;break;}}
 if(!visible){NSRect r=logicalRect(screens[0].visibleFrame);frame.origin=NSMakePoint(r.origin.x+MAX(0,r.size.width-frame.size.width)/2,r.origin.y+MAX(0,r.size.height-frame.size.height)/2);}
 NSRect best=logicalRect(screens[0].visibleFrame);double overlap=-1;
 for(NSScreen *screen in screens){NSRect r=logicalRect(screen.visibleFrame),intersection=NSIntersectionRect(frame,r);double area=intersection.size.width*intersection.size.height;if(area>=overlap){overlap=area;best=r;}}
 frame.size.width=MIN(frame.size.width,best.size.width);frame.size.height=MIN(frame.size.height,best.size.height);
 frame.origin.x=MAX(NSMinX(best),MIN(frame.origin.x,NSMaxX(best)-frame.size.width));frame.origin.y=MAX(NSMinY(best),MIN(frame.origin.y,NSMaxY(best)-frame.size.height));return frame;
}
static void fitWindow(NSWindow *window,NSRect logical){
 logical=fit(logical);NSRect outer=[window frameRectForContentRect:NSMakeRect(0,0,logical.size.width,logical.size.height)];outer.origin=NSMakePoint(logical.origin.x,globalTop()-logical.origin.y-outer.size.height);[window setFrame:outer display:YES];
}

@interface OttoPaneDelegate : NSObject<NSWindowDelegate,OttoNativeDelegateLayer>
@property(nonatomic,strong) id<NSWindowDelegate> original;
@property(nonatomic) uintptr_t owner;
@property(nonatomic,copy) NSString *label;
@property(nonatomic) BOOL destroying;
@end
@implementation OttoPaneDelegate
-(id<NSWindowDelegate>)ottoPreviousDelegate{return self.original;}
-(BOOL)ottoDelegateActive{@autoreleasepool{return self.owner!=0&&!self.destroying;}}
-(BOOL)respondsToSelector:(SEL)selector{@autoreleasepool{return [super respondsToSelector:selector]||[self.original respondsToSelector:selector];}}
-(id)forwardingTargetForSelector:(SEL)selector{return [self.original respondsToSelector:selector]?self.original:[super forwardingTargetForSelector:selector];}
-(void)windowDidResize:(NSNotification*)notification{@autoreleasepool{
 if([self.original respondsToSelector:_cmd])[self.original windowDidResize:notification];
 if(self.owner&&!self.destroying)ottoPanesWindowEvent(self.owner,(char*)self.label.UTF8String,1);
}}
-(void)windowDidEnterFullScreen:(NSNotification*)notification{@autoreleasepool{
 if([self.original respondsToSelector:_cmd])[self.original windowDidEnterFullScreen:notification];
 if(self.owner&&!self.destroying)ottoPanesWindowEvent(self.owner,(char*)self.label.UTF8String,1);
}}
-(void)windowDidExitFullScreen:(NSNotification*)notification{@autoreleasepool{
 if([self.original respondsToSelector:_cmd])[self.original windowDidExitFullScreen:notification];
 if(self.owner&&!self.destroying)ottoPanesWindowEvent(self.owner,(char*)self.label.UTF8String,1);
}}
-(BOOL)windowShouldClose:(NSWindow*)window{@autoreleasepool{
 if(self.owner&&!self.destroying&&ottoPanesWindowEvent(self.owner,(char*)self.label.UTF8String,0))return NO;
 return [self.original respondsToSelector:_cmd]?[self.original windowShouldClose:window]:YES;
}}
@end
@interface OttoPaneBinding:NSObject
@property(nonatomic,weak) NSWindow *window;
@property(nonatomic,weak) WKWebView *view;
@property(nonatomic,copy) NSString *origin;
@property(nonatomic,strong) OttoPaneDelegate *delegate;
@property(nonatomic,strong) NSArray *observations;
@end
@implementation OttoPaneBinding @end
@interface OttoPaneDocument:OttoSourceUIDelegate<WKNavigationDelegate,WKUIDelegate>
@property(nonatomic,strong) WKWebView *view;
@property(nonatomic,copy) NSString *origin;
@end
@implementation OttoPaneDocument
-(void)webView:(WKWebView*)view decidePolicyForNavigationAction:(WKNavigationAction*)action decisionHandler:(void(^)(WKNavigationActionPolicy))decision{@autoreleasepool{
 NSURLComponents *url=[NSURLComponents componentsWithURL:action.request.URL resolvingAgainstBaseURL:NO];
 NSString *origin=[NSString stringWithFormat:@"%@://%@",url.scheme,url.host];
 NSString *route=url.percentEncodedFragment?:@"";while([route hasPrefix:@"/"])route=[route substringFromIndex:1];NSString *module=[[route componentsSeparatedByCharactersInSet:[NSCharacterSet characterSetWithCharactersInString:@"/?"]]firstObject];
 BOOL allowed=[origin isEqual:self.origin]&&!url.port&&!url.user&&!url.password&&(!url.path.length||[url.path isEqual:@"/"]||[url.path isEqual:@"/index.html"])&&![module containsString:@"%"]&&![@[@"room",@"s",@"bar",@"tray"]containsObject:module];
 decision(allowed?WKNavigationActionPolicyAllow:WKNavigationActionPolicyCancel);
}}
-(WKWebView*)webView:(WKWebView*)view createWebViewWithConfiguration:(WKWebViewConfiguration*)configuration forNavigationAction:(WKNavigationAction*)action windowFeatures:(WKWindowFeatures*)features{return nil;}
@end
@interface OttoPaneOwner:NSObject
@property(nonatomic) uintptr_t owner;
@property(nonatomic,strong) NSMutableDictionary<NSString*,OttoPaneBinding*> *hosts;
@property(nonatomic,strong) NSMutableDictionary<NSString*,NSWindow*> *companions;
@property(nonatomic,strong) NSMutableDictionary<NSString*,OttoPaneDelegate*> *delegates;
@property(nonatomic,strong) NSMutableDictionary<NSString*,OttoPaneDocument*> *documents;
@end
@implementation OttoPaneOwner
-(instancetype)init{if((self=[super init])){_hosts=[NSMutableDictionary dictionary];_companions=[NSMutableDictionary dictionary];_delegates=[NSMutableDictionary dictionary];_documents=[NSMutableDictionary dictionary];}return self;}
-(NSWindow*)window:(NSString*)label{return self.hosts[label].window?:self.companions[label];}
-(void)unobserve:(OttoPaneBinding*)binding{@autoreleasepool{
 for(id observation in binding.observations)[NSNotificationCenter.defaultCenter removeObserver:observation];binding.observations=nil;
 binding.delegate.destroying=YES;binding.delegate.owner=0;
 if(binding.window.delegate==binding.delegate)binding.window.delegate=OttoLiveDelegate(binding.delegate.original);binding.delegate=nil;
}}
-(OttoPaneDelegate*)delegate:(NSWindow*)window label:(NSString*)label{
 OttoPaneDelegate *delegate=[OttoPaneDelegate new];delegate.owner=self.owner;delegate.label=label;delegate.original=OttoLiveDelegate(window.delegate);window.delegate=delegate;return delegate;
}
-(void)closeDocument:(NSString*)host{@autoreleasepool{
 OttoPaneDocument *document=self.documents[host];if(!document)return;
 ottoPanesDetach(self.owner,(char*)host.UTF8String);
 [document.view stopLoading];document.view.navigationDelegate=nil;document.view.UIDelegate=nil;[document.view removeFromSuperview];[self.documents removeObjectForKey:host];
}}
-(void)closeCompanion:(NSString*)host{@autoreleasepool{
 NSString *label=companion(host);NSWindow *window=self.companions[label];if(!window)return;
 self.delegates[label].destroying=YES;self.delegates[label].owner=0;window.delegate=nil;[window close];[self.companions removeObjectForKey:label];[self.delegates removeObjectForKey:label];
}}
@end
static NSMutableDictionary<NSNumber*,OttoPaneOwner*> *owners;

int otto_panes_bind(uintptr_t owner,const char *label,const char *origin,void *window,void *view){@autoreleasepool{
 if(!NSThread.isMainThread||!window||!view)return 0;
 NSWindow *ns=(__bridge NSWindow*)window;WKWebView *wk=(__bridge WKWebView*)view;
 if(![ns isKindOfClass:NSWindow.class]||![wk isKindOfClass:WKWebView.class]||wk.window!=ns)return 0;
 if(!owners)owners=[NSMutableDictionary dictionary];OttoPaneOwner *state=owners[@(owner)];if(!state){state=[OttoPaneOwner new];state.owner=owner;owners[@(owner)]=state;}
 NSString *name=[NSString stringWithUTF8String:label];if(state.hosts[name])return 0;
 OttoPaneBinding *binding=[OttoPaneBinding new];binding.window=ns;binding.view=wk;binding.origin=[NSString stringWithUTF8String:origin];binding.delegate=[state delegate:ns label:name];state.hosts[name]=binding;
 NSMutableArray *observations=[NSMutableArray array];
 __weak OttoPaneOwner *weakOwner=state;__weak OttoPaneBinding *weakBinding=binding;
 [observations addObject:[NSNotificationCenter.defaultCenter addObserverForName:NSWindowWillCloseNotification object:ns queue:nil usingBlock:^(NSNotification *notification){@autoreleasepool{OttoPaneOwner *strong=weakOwner;[strong unobserve:weakBinding];[strong closeDocument:name];[strong closeCompanion:name];[strong.hosts removeObjectForKey:name];ottoPanesWindowEvent(owner,(char*)name.UTF8String,2);}}]];
 binding.observations=observations;return 1;
}}

// Each command is queued with an unforgeable Go task token. AppKit objects are
// held only in this main-thread owner registry; there are no Go-pointer ivars.
void otto_panes_execute(uintptr_t owner,uint64_t call,const char *operation,const char *arguments){@autoreleasepool{
 NSString *op=[NSString stringWithUTF8String:operation],*raw=[NSString stringWithUTF8String:arguments];
 void(^execute)(void)=^{@autoreleasepool{
  if(!ottoPanesAllowed(owner,call)){ottoPanesComplete(owner,call,"null","native caller is not authorized");return;}
  OttoPaneOwner *state=owners[@(owner)];
  NSDictionary *args=[NSJSONSerialization JSONObjectWithData:[raw dataUsingEncoding:NSUTF8StringEncoding] options:NSJSONReadingFragmentsAllowed error:nil];
  if(![args isKindOfClass:NSDictionary.class])args=@{};
  NSString *label=args[@"label"],*host=args[@"host"];NSWindow *window=[state window:label];
  NSString *failure=nil;id result=NSNull.null;
  @try{
   if([op isEqual:@"close"]){
    for(NSString *name in state.documents.allKeys)[state closeDocument:name];
    for(NSString *name in state.hosts.allKeys){[state closeCompanion:name];[state unobserve:state.hosts[name]];}
    [owners removeObjectForKey:@(owner)];ottoPanesClosed(owner);
   }else if(!state){failure=@"Pane host is closed";}
   else if([op isEqual:@"focused-window"]){
    NSWindow *key=NSApp.isActive?NSApp.keyWindow:nil;
    for(NSString *name in state.companions){if(state.companions[name]==key){result=name;break;}}
    if(result==NSNull.null&&key){for(NSString *name in state.hosts){if(state.hosts[name].window!=key)continue;
     result=name;OttoPaneDocument *document=state.documents[name];NSResponder *responder=key.firstResponder;
     if(document&&document.view.window==key&&[responder isKindOfClass:NSView.class]&&[(NSView*)responder isDescendantOf:document.view])result=[@"otto-pane-" stringByAppendingString:name];
     break;
    }}
   }
   else if([op isEqual:@"create-child"]){
    OttoPaneBinding *binding=state.hosts[host];NSWindow *target=binding.window;WKWebView *primary=binding.view;
    if(!target||!primary){failure=@"Pane host is closed";}
    else if(state.documents[host]){failure=@"Pane child already exists";}
    else{
     // Copy the actual Wails asset scheme handler, data store and process pool;
     // never reuse the primary controller or its external message handler.
     WKWebViewConfiguration *config=[primary.configuration copy];config.userContentController=[WKUserContentController new];
     if(@available(macOS 14.0,*))config.preferences.inactiveSchedulingPolicy=WKInactiveSchedulingPolicyNone;
     NSString *init=[NSString stringWithFormat:@"window.__OTTO_NATIVE_PANE__={host:%@};window.__OTTO_WIN__=%@;",json(host),json(host)];
     [config.userContentController addUserScript:[[WKUserScript alloc]initWithSource:init injectionTime:WKUserScriptInjectionTimeAtDocumentStart forMainFrameOnly:YES]];
     OttoPaneDocument *document=[OttoPaneDocument new];document.origin=binding.origin;document.view=[[WKWebView alloc]initWithFrame:NSZeroRect configuration:config];document.view.navigationDelegate=document;document.view.UIDelegate=document;
     NSDictionary *bounds=args[@"bounds"];NSView *content=target.contentView;double y=content.isFlipped?[bounds[@"y"]doubleValue]:content.bounds.size.height-[bounds[@"y"]doubleValue]-[bounds[@"height"]doubleValue];
     document.view.frame=NSMakeRect([bounds[@"x"]doubleValue],y,[bounds[@"width"]doubleValue],[bounds[@"height"]doubleValue]);[content addSubview:document.view];state.documents[host]=document;
     if(!ottoPanesAttach(owner,(char*)host.UTF8String,(char*)[args[@"child"]UTF8String],(char*)binding.origin.UTF8String,(__bridge void*)target,(__bridge void*)document.view)){
      [state closeDocument:host];failure=@"Native pane bridge registration failed";
     }else{
      NSURL *url=[NSURL URLWithString:[NSString stringWithFormat:@"%@/index.html?embed=1#/%@",binding.origin,args[@"route"]]];
      [document.view loadRequest:[NSURLRequest requestWithURL:url]];
     }
    }
   }else if([op isEqual:@"layout"]){
    WKWebView *view=state.documents[host].view;NSView *content=view.window.contentView;if(!view||!content){failure=@"Pane document is closed";}
    else if([args[@"mode"]isEqual:@"attached"]){NSDictionary *bounds=args[@"bounds"];double y=content.isFlipped?[bounds[@"y"]doubleValue]:content.bounds.size.height-[bounds[@"y"]doubleValue]-[bounds[@"height"]doubleValue];view.autoresizingMask=NSViewNotSizable;view.frame=NSMakeRect([bounds[@"x"]doubleValue],y,[bounds[@"width"]doubleValue],[bounds[@"height"]doubleValue]);view.hidden=![args[@"visible"]boolValue];}
    else{view.frame=content.bounds;view.autoresizingMask=NSViewWidthSizable|NSViewHeightSizable;view.hidden=NO;}
   }else if([op isEqual:@"create-companion"]){
    NSString *name=companion(host);if(state.companions[name])failure=@"Pane companion already exists";
    else{NSWindow *created=[[NSWindow alloc]initWithContentRect:NSMakeRect(0,0,900,680) styleMask:NSWindowStyleMaskTitled|NSWindowStyleMaskClosable|NSWindowStyleMaskMiniaturizable|NSWindowStyleMaskResizable backing:NSBackingStoreBuffered defer:NO];created.releasedWhenClosed=NO;created.title=@"Otto — Side pane";created.contentMinSize=NSMakeSize(360,300);state.companions[name]=created;state.delegates[name]=[state delegate:created label:name];}
   }else if([op isEqual:@"reparent"]){
    WKWebView *view=state.documents[host].view;NSWindow *target=[state window:args[@"target"]];if(!view)failure=@"Pane document is closed";else if(!target)failure=@"Pane host is closed";
    else{NSView *previous=view.superview;[view removeFromSuperview];[target.contentView addSubview:view];if(!ottoPanesMoved(owner,(char*)host.UTF8String,(char*)[args[@"target"]UTF8String])){[view removeFromSuperview];[previous addSubview:view];failure=@"Native pane owner update failed";}}
   }else if([op isEqual:@"close-child"]){if(!state.documents[host])failure=@"Pane document is closed";else[state closeDocument:host];}
   else if([op isEqual:@"destroy-companion"]){[state closeCompanion:host];}
   else if([op isEqual:@"focus"]){
    WKWebView *view=state.hosts[label].view;if(!view){for(NSString *name in state.documents){if([label isEqual:[@"otto-pane-" stringByAppendingString:name]]){view=state.documents[name].view;break;}}}
    NSWindow *target=view.window;if(!target)failure=[label hasPrefix:@"otto-pane-"]?@"Pane document is closed":@"Pane host is closed";
    else{[target deminiaturize:nil];[target makeKeyAndOrderFront:nil];[NSApp activateIgnoringOtherApps:YES];[target makeFirstResponder:view];}
   }else if(!window&&[op isEqual:@"action"]&&[args[@"action"]isEqual:@"fullscreen-off"]){/* Source: missing companion is optional during return. */}
   else if(!window){failure=@"Pane host is closed";}
   else if([op isEqual:@"snapshot"]){NSRect position=logicalRect(window.frame);NSSize size=[window contentRectForFrameRect:window.frame].size;position.size=size;result=@{@"frame":frameJSON(position),@"scale":@(window.backingScaleFactor),@"fullscreen":@(fullscreen(window)),@"alwaysOnTop":@((BOOL)(window.level>NSNormalWindowLevel)),@"maximized":@(window.isZoomed)};}
   else if([op isEqual:@"prepare-primary"]){if(fullscreen(window))[window toggleFullScreen:nil];if(window.isZoomed)[window zoom:nil];window.contentMinSize=NSMakeSize(480,360);}
   else if([op isEqual:@"fit"]){fitWindow(window,frameFrom(args[@"frame"]));}
   else if([op isEqual:@"restore"]){NSDictionary *saved=args[@"snapshot"];if(fullscreen(window))[window toggleFullScreen:nil];if(window.isZoomed)[window zoom:nil];fitWindow(window,frameFrom(saved[@"frame"]));window.level=[saved[@"alwaysOnTop"]boolValue]?NSFloatingWindowLevel:NSNormalWindowLevel;window.contentMinSize=NSMakeSize(980,640);if([saved[@"maximized"]boolValue]&&!window.isZoomed)[window zoom:nil];if([saved[@"fullscreen"]boolValue]&&!fullscreen(window))[window toggleFullScreen:nil];}
   else if([op isEqual:@"show"]){[window orderFront:nil];}
   else if([op isEqual:@"monitors"]){NSMutableArray *values=[NSMutableArray array];NSUInteger index=0;for(NSScreen *screen in NSScreen.screens){[values addObject:@{@"id":@(index),@"name":screen.localizedName?:[NSString stringWithFormat:@"Display %lu",(unsigned long)index+1],@"current":@(NSEqualPoints(window.screen.frame.origin,screen.frame.origin))}];index++;}result=values;}
   else if([op isEqual:@"action"]){
    NSString *action=args[@"action"];
    if([action isEqual:@"top-on"])window.level=NSFloatingWindowLevel;
    else if([action isEqual:@"top-off"])window.level=NSNormalWindowLevel;
    else if([action isEqual:@"fullscreen-off"]){if(fullscreen(window))[window toggleFullScreen:nil];}
    else if([action isEqual:@"toggle-fullscreen"])[window toggleFullScreen:nil];
    else if([action isEqual:@"maximize"]){if(fullscreen(window))[window toggleFullScreen:nil];[window zoom:nil];}
    else if([action isEqual:@"move-display"]){
     id monitor=args[@"monitor"];if(!monitor||monitor==NSNull.null)failure=@"Choose a display";
     else if([monitor unsignedLongLongValue]>=NSScreen.screens.count)failure=@"Display is no longer connected";
     else{if(fullscreen(window))[window toggleFullScreen:nil];if(window.isZoomed)[window zoom:nil];NSScreen *screen=NSScreen.screens[[monitor unsignedIntegerValue]];NSRect area=logicalRect(screen.visibleFrame);NSSize size=[window contentRectForFrameRect:window.frame].size;double chrome=MAX(0,window.frame.size.height-size.height);size.width=MIN(size.width,area.size.width);size.height=MIN(size.height,MAX(1,area.size.height-chrome));NSRect outer=[window frameRectForContentRect:NSMakeRect(0,0,size.width,size.height)];outer.origin=NSMakePoint(area.origin.x,globalTop()-area.origin.y-outer.size.height);[window setFrame:outer display:YES];}
    }else failure=@"Unknown pane window action";
   }else failure=@"Native pane operation is unavailable";
  }@catch(NSException *exception){failure=exception.reason?:@"Native pane operation failed";}
  NSString *value=json(result);ottoPanesComplete(owner,call,(char*)value.UTF8String,failure?(char*)failure.UTF8String:NULL);
 }};
 if(NSThread.isMainThread)execute();else dispatch_async(dispatch_get_main_queue(),execute);
}}
