//go:build darwin && cgo

#import <Cocoa/Cocoa.h>
#import <WebKit/WebKit.h>
#import "../nativebridge/ui_delegate_darwin.h"
#import "../nativebridge/delegate_darwin.h"
#include <stdint.h>
#ifdef OTTO_POPOUTS_TRACE
#include <stdio.h>
#endif
extern int ottoWindowsAllowed(uintptr_t,uint64_t);
extern void ottoWindowsComplete(uintptr_t,uint64_t,char*,char*);
extern int ottoWindowsAttach(uintptr_t,char*,void*,void*);
extern void ottoWindowsEvent(uintptr_t,char*,int);
extern void ottoWindowsClosed(uintptr_t);
extern void ottoWindowsCreated(uintptr_t,char*,char*,void*,void*);

static void closedWindow(uintptr_t owner,NSString *label);
static NSString *json(id value){NSData *data=[NSJSONSerialization dataWithJSONObject:value?:NSNull.null options:NSJSONWritingFragmentsAllowed error:nil];return [[NSString alloc]initWithData:data encoding:NSUTF8StringEncoding];}
static double globalTop(void){return NSScreen.screens.count?NSMaxY(NSScreen.screens[0].frame):0;}
static BOOL full(NSWindow *window){return (window.styleMask&NSWindowStyleMaskFullScreen)!=0;}
static NSDictionary *frame(NSWindow *window,NSString *label){
 NSRect rect=window.frame;double scale=window.backingScaleFactor;
 return @{@"label":label,@"x":@((int32_t)llround(rect.origin.x*scale)),@"y":@((int32_t)llround((globalTop()-NSMaxY(rect))*scale)),@"w":@((uint32_t)llround(rect.size.width*scale)),@"h":@((uint32_t)llround(rect.size.height*scale)),@"fullscreen":@((BOOL)full(window)),@"focused":@((BOOL)(NSApp.isActive&&NSApp.keyWindow==window))};
}
static void apply(NSWindow *window,NSDictionary *value){
 double scale=window.backingScaleFactor?:1;
 NSRect rect=NSMakeRect([value[@"x"]doubleValue]/scale,0,[value[@"w"]doubleValue]/scale,[value[@"h"]doubleValue]/scale);
 rect.origin.y=globalTop()-[value[@"y"]doubleValue]/scale-rect.size.height;
 [window setFrame:rect display:YES];
 if([value[@"fullscreen"]boolValue]&&!full(window))[window toggleFullScreen:nil];
}
static BOOL hostLabel(NSString *label){
 if([label isEqual:@"main"])return YES;
 if(![label hasPrefix:@"w"]||label.length<2)return NO;
 NSString *number=[label substringFromIndex:1];if([number rangeOfCharacterFromSet:NSCharacterSet.decimalDigitCharacterSet.invertedSet].location!=NSNotFound)return NO;
 return number.longLongValue>=2;
}
@interface OttoHostView:WKWebView @end
@implementation OttoHostView
-(BOOL)acceptsFirstMouse:(NSEvent*)event{@autoreleasepool{return YES;}}
@end
@interface OttoHostDelegate:NSObject<NSWindowDelegate,OttoNativeDelegateLayer>
@property(strong) id<NSWindowDelegate> original;
@property uintptr_t owner;
@property(copy) NSString *label;
@property(copy) NSString *role;
@end
@implementation OttoHostDelegate
-(id<NSWindowDelegate>)ottoPreviousDelegate{return self.original;}
-(BOOL)ottoDelegateActive{@autoreleasepool{return self.owner!=0;}}
-(BOOL)respondsToSelector:(SEL)selector{@autoreleasepool{return [super respondsToSelector:selector]||[self.original respondsToSelector:selector];}}
-(id)forwardingTargetForSelector:(SEL)selector{return [self.original respondsToSelector:selector]?self.original:[super forwardingTargetForSelector:selector];}
-(BOOL)windowShouldClose:(NSWindow*)window{@autoreleasepool{
 if([self.role isEqual:@"invitation"])return YES;
 if([self.role isEqual:@"tray"]||[self.role isEqual:@"bar"]){[window orderOut:nil];return NO;}
 if(self.owner){ottoWindowsEvent(self.owner,(char*)self.label.UTF8String,0);return NO;}
 return [self.original respondsToSelector:_cmd]?[self.original windowShouldClose:window]:YES;
}}
-(void)windowDidMove:(NSNotification*)note{@autoreleasepool{if([self.original respondsToSelector:_cmd])[self.original windowDidMove:note];if(self.owner)ottoWindowsEvent(self.owner,(char*)self.label.UTF8String,1);}}
-(void)windowDidResize:(NSNotification*)note{@autoreleasepool{if([self.original respondsToSelector:_cmd])[self.original windowDidResize:note];if(self.owner)ottoWindowsEvent(self.owner,(char*)self.label.UTF8String,1);}}
-(void)windowDidEnterFullScreen:(NSNotification*)note{@autoreleasepool{if([self.original respondsToSelector:_cmd])[self.original windowDidEnterFullScreen:note];if(self.owner)ottoWindowsEvent(self.owner,(char*)self.label.UTF8String,1);}}
-(void)windowDidExitFullScreen:(NSNotification*)note{@autoreleasepool{if([self.original respondsToSelector:_cmd])[self.original windowDidExitFullScreen:note];if(self.owner)ottoWindowsEvent(self.owner,(char*)self.label.UTF8String,1);}}
-(void)windowWillClose:(NSNotification*)note{@autoreleasepool{
 if([self.original respondsToSelector:_cmd])[self.original windowWillClose:note];
 if(self.owner)closedWindow(self.owner,self.label);
}}
@end
@interface OttoHostDocument:OttoSourceUIDelegate<WKNavigationDelegate,WKUIDelegate>
@property(strong) WKWebView *view;
@property(copy) NSString *role;
@property(copy) NSString *origin;
@property(copy) NSString *roomID;
@property(copy) NSString *invitationFragment;
@end
static NSString *webOrigin(NSURL *url){
 NSURLComponents *value=[NSURLComponents componentsWithURL:url resolvingAgainstBaseURL:NO];if(!value.scheme||!value.host)return nil;
 value.scheme=value.scheme.lowercaseString;value.host=value.host.lowercaseString;
 if(([value.scheme isEqual:@"https"]&&value.port.intValue==443)||([value.scheme isEqual:@"http"]&&value.port.intValue==80))value.port=nil;
 value.path=@"";value.query=nil;value.fragment=nil;value.user=nil;value.password=nil;return value.string;
}
@interface OttoHostPanel:NSPanel
#ifdef OTTO_POPOUTS_TRACE
@property(copy)NSString *traceLabel;
#endif
@end
@implementation OttoHostPanel
-(BOOL)canBecomeKeyWindow{return YES;}
-(BOOL)canBecomeMainWindow{return NO;}
#ifdef OTTO_POPOUTS_TRACE
-(void)orderWindow:(NSWindowOrderingMode)place relativeTo:(NSInteger)other{@autoreleasepool{
 fprintf(stderr,"POPOUTS_TRACE panel order label=%s place=%ld visible=%d stack=%s\n",self.traceLabel.UTF8String?:"unset",(long)place,self.visible,[[NSThread callStackSymbols]componentsJoinedByString:@" | "].UTF8String);fflush(stderr);
 [super orderWindow:place relativeTo:other];
}}
#endif
@end
@implementation OttoHostDocument
-(void)webView:(WKWebView*)view decidePolicyForNavigationAction:(WKNavigationAction*)action decisionHandler:(void(^)(WKNavigationActionPolicy))decision{@autoreleasepool{
 NSURLComponents *url=[NSURLComponents componentsWithURL:action.request.URL resolvingAgainstBaseURL:NO];
 BOOL local=[url.scheme isEqual:@"wails"]&&[url.host isEqual:@"wails"]&&!url.port&&!url.user&&!url.password;
 BOOL allowed=local;
 if([self.role isEqual:@"invitation"]){
  NSString *clean=[@"/room/" stringByAppendingString:self.roomID?:@""];
  allowed=[webOrigin(action.request.URL)isEqual:self.origin]&&[url.path isEqual:@"/"]&&!url.query&&!url.user&&!url.password&&([url.fragment isEqual:self.invitationFragment]||[url.fragment isEqual:clean]);
 }else if([self.role isEqual:@"hosted-room"]){allowed=local&&[url.path isEqual:@"/index.html"]&&!url.query&&[url.fragment isEqual:[@"/room-host/" stringByAppendingString:self.roomID?:@""]];}
 else if(self.role){allowed=YES;} // Source local popout/panel builders install no navigation restriction.
 if(([self.role isEqual:@"invitation"]||[self.role isEqual:@"hosted-room"])&&action.shouldPerformDownload)allowed=NO;
 decision(allowed?WKNavigationActionPolicyAllow:WKNavigationActionPolicyCancel);
}}
-(void)webView:(WKWebView*)view decidePolicyForNavigationResponse:(WKNavigationResponse*)response decisionHandler:(void(^)(WKNavigationResponsePolicy))decision{@autoreleasepool{
 BOOL guarded=[self.role isEqual:@"invitation"]||[self.role isEqual:@"hosted-room"];
 NSString *disposition=[response.response isKindOfClass:NSHTTPURLResponse.class]?[(NSHTTPURLResponse*)response.response valueForHTTPHeaderField:@"Content-Disposition"]:nil;
 decision(guarded&&(!response.canShowMIMEType||[disposition.lowercaseString hasPrefix:@"attachment"])?WKNavigationResponsePolicyCancel:WKNavigationResponsePolicyAllow);
}}
-(WKWebView*)webView:(WKWebView*)view createWebViewWithConfiguration:(WKWebViewConfiguration*)configuration forNavigationAction:(WKNavigationAction*)action windowFeatures:(WKWindowFeatures*)features{return nil;}
@end
@interface OttoHostBinding:NSObject
@property(weak) NSWindow *window;
@property(weak) WKWebView *view;
@property(strong) NSWindow *ownedWindow;
@property(strong) OttoHostDocument *document;
@property(strong) OttoHostDelegate *delegate;
@end
@implementation OttoHostBinding @end
@interface OttoHostOwner:NSObject
@property uintptr_t owner;
@property(strong) WKWebViewConfiguration *configuration;
@property(strong) NSMutableDictionary<NSString*,OttoHostBinding*> *windows;
@end
@implementation OttoHostOwner
-(instancetype)init{if((self=[super init]))_windows=[NSMutableDictionary dictionary];return self;}
@end
static NSMutableDictionary<NSNumber*,OttoHostOwner*> *owners;
static OttoHostDelegate *observe(uintptr_t owner,NSString *label,NSWindow *window){
 OttoHostDelegate *delegate=[OttoHostDelegate new];delegate.owner=owner;delegate.label=label;delegate.original=OttoLiveDelegate(window.delegate);window.delegate=delegate;return delegate;
}
static void unobserve(OttoHostBinding *binding){
 binding.delegate.owner=0;
 if(binding.window.delegate==binding.delegate)binding.window.delegate=OttoLiveDelegate(binding.delegate.original);
}
static void closedWindow(uintptr_t owner,NSString *label){
 OttoHostOwner *state=owners[@(owner)];OttoHostBinding *binding=state.windows[label];if(!binding)return;
 // Revoke the native layer before callback-driven registry/handle cleanup.
 unobserve(binding);[binding.view stopLoading];[state.windows removeObjectForKey:label];
 ottoWindowsEvent(owner,(char*)label.UTF8String,2);
 if([label isEqual:@"main"])ottoWindowsEvent(owner,(char*)label.UTF8String,3);
}
int otto_windows_bind(uintptr_t owner,void *window,void *view){@autoreleasepool{
 if(!NSThread.isMainThread||!window||!view)return 0;
 NSWindow *ns=(__bridge NSWindow*)window;WKWebView *web=(__bridge WKWebView*)view;
 if(![ns isKindOfClass:NSWindow.class]||![web isKindOfClass:WKWebView.class]||web.window!=ns)return 0;
 if(!owners)owners=[NSMutableDictionary dictionary];if(owners[@(owner)])return 0;
 OttoHostOwner *state=[OttoHostOwner new];state.owner=owner;
 state.configuration=[web.configuration copy];state.configuration.userContentController=[WKUserContentController new];
 OttoHostBinding *binding=[OttoHostBinding new];binding.window=ns;binding.view=web;binding.delegate=observe(owner,@"main",ns);state.windows[@"main"]=binding;owners[@(owner)]=state;return 1;
}}
static NSString *createRoleView(OttoHostOwner *state,NSDictionary *args){@autoreleasepool{
 NSString *role=args[@"role"],*label=args[@"label"],*destination=args[@"url"];
 BOOL invitation=[role isEqual:@"invitation"],panel=[role isEqual:@"tray"]||[role isEqual:@"bar"];
 if(!label||state.windows[label])return @"native view identity already exists";
 CGFloat width=[args[@"width"]doubleValue],height=[args[@"height"]doubleValue];
 NSWindowStyleMask mask=panel?(NSWindowStyleMaskBorderless|NSWindowStyleMaskNonactivatingPanel):(NSWindowStyleMaskTitled|NSWindowStyleMaskClosable|NSWindowStyleMaskMiniaturizable|NSWindowStyleMaskResizable);
 if([role isEqual:@"popout"])mask|=NSWindowStyleMaskFullSizeContentView;
 NSWindow *window=panel?[[OttoHostPanel alloc]initWithContentRect:NSMakeRect(0,0,width,height) styleMask:mask backing:NSBackingStoreBuffered defer:NO]:[[NSWindow alloc]initWithContentRect:NSMakeRect(0,0,width,height) styleMask:mask backing:NSBackingStoreBuffered defer:NO];
#ifdef OTTO_POPOUTS_TRACE
 if(panel)((OttoHostPanel*)window).traceLabel=label;
#endif
 window.releasedWhenClosed=NO;window.title=args[@"title"]?:@"Otto";window.contentMinSize=NSMakeSize([args[@"minWidth"]doubleValue],[args[@"minHeight"]doubleValue]);
 if(panel||[role isEqual:@"popout"]){window.opaque=NO;window.backgroundColor=NSColor.clearColor;window.titleVisibility=NSWindowTitleHidden;window.titlebarAppearsTransparent=YES;window.hasShadow=YES;}
 if(panel){NSPanel *native=(NSPanel*)window;native.floatingPanel=YES;native.becomesKeyOnlyIfNeeded=NO;native.hidesOnDeactivate=NO;native.level=NSStatusWindowLevel;native.collectionBehavior=NSWindowCollectionBehaviorCanJoinAllSpaces|NSWindowCollectionBehaviorFullScreenAuxiliary|NSWindowCollectionBehaviorIgnoresCycle;}
 WKWebViewConfiguration *configuration=invitation?[WKWebViewConfiguration new]:[state.configuration copy];
 configuration.userContentController=[WKUserContentController new];
 if(invitation){configuration.websiteDataStore=WKWebsiteDataStore.nonPersistentDataStore;}
 if(@available(macOS 14.0,*)){if(!invitation)configuration.preferences.inactiveSchedulingPolicy=WKInactiveSchedulingPolicyNone;}
 OttoHostDocument *document=[OttoHostDocument new];document.role=role;document.origin=webOrigin([NSURL URLWithString:args[@"origin"]?:@""]);document.roomID=args[@"roomID"];document.invitationFragment=args[@"invitationFragment"];
 document.view=[[OttoHostView alloc]initWithFrame:window.contentView.bounds configuration:configuration];document.view.autoresizingMask=NSViewWidthSizable|NSViewHeightSizable;document.view.navigationDelegate=document;document.view.UIDelegate=document;
 if(panel||[role isEqual:@"popout"]){[document.view setValue:@NO forKey:@"drawsBackground"];NSVisualEffectView *material=[[NSVisualEffectView alloc]initWithFrame:window.contentView.bounds];material.material=panel?NSVisualEffectMaterialPopover:NSVisualEffectMaterialSidebar;material.blendingMode=NSVisualEffectBlendingModeBehindWindow;material.state=panel?NSVisualEffectStateActive:NSVisualEffectStateFollowsWindowActiveState;material.autoresizingMask=NSViewWidthSizable|NSViewHeightSizable;if(panel){window.contentView.wantsLayer=YES;window.contentView.layer.cornerRadius=12;window.contentView.layer.masksToBounds=YES;}[window.contentView addSubview:material];}
 [window.contentView addSubview:document.view];
 if([role isEqual:@"popout"]){NSString *source=[NSString stringWithFormat:@"window.__OTTO_POPOUT__={title:%@};",json(window.title)];[configuration.userContentController addUserScript:[[WKUserScript alloc]initWithSource:source injectionTime:WKUserScriptInjectionTimeAtDocumentStart forMainFrameOnly:YES]];}
 OttoHostBinding *binding=[OttoHostBinding new];binding.window=window;binding.view=document.view;binding.ownedWindow=window;binding.document=document;binding.delegate=observe(state.owner,label,window);binding.delegate.role=role;state.windows[label]=binding;
 if(!invitation&&!ottoWindowsAttach(state.owner,(char*)label.UTF8String,(__bridge void*)window,(__bridge void*)document.view)){unobserve(binding);[state.windows removeObjectForKey:label];[window close];return @"actual local view bridge registration failed";}
 ottoWindowsCreated(state.owner,(char*)label.UTF8String,(char*)role.UTF8String,(__bridge void*)window,(__bridge void*)document.view);
 if([args[@"frame"]isKindOfClass:NSDictionary.class])apply(window,args[@"frame"]);
 [document.view loadRequest:[NSURLRequest requestWithURL:[NSURL URLWithString:destination]]];
 if([args[@"visible"]boolValue]){[window makeKeyAndOrderFront:nil];[NSApp activateIgnoringOtherApps:YES];[window makeFirstResponder:document.view];}
 return nil;
}}
void otto_windows_execute(uintptr_t owner,uint64_t call,const char *operation,const char *arguments){@autoreleasepool{
 NSString *op=[NSString stringWithUTF8String:operation],*raw=[NSString stringWithUTF8String:arguments];
 void(^run)(void)=^{@autoreleasepool{
  if(!ottoWindowsAllowed(owner,call)){ottoWindowsComplete(owner,call,"null","native window task canceled or owner closed");return;}
  OttoHostOwner *state=owners[@(owner)];id result=NSNull.null;NSString *failure=nil;
  NSDictionary *args=[NSJSONSerialization JSONObjectWithData:[raw dataUsingEncoding:NSUTF8StringEncoding] options:NSJSONReadingFragmentsAllowed error:nil];if(![args isKindOfClass:NSDictionary.class])args=@{};
  @try{
   if(!state){failure=@"native window factory is not bound";}
   else if([op isEqual:@"windows"]){
    NSMutableArray *list=[NSMutableArray array];for(NSString *label in state.windows){NSWindow *window=state.windows[label].window;if(window)[list addObject:frame(window,label)];}result=list;
   }else if([op isEqual:@"monitors"]){
    NSMutableArray *list=[NSMutableArray array];for(NSScreen *screen in NSScreen.screens){NSRect rect=screen.frame;double scale=screen.backingScaleFactor;[list addObject:@{@"x":@((int32_t)llround(rect.origin.x*scale)),@"y":@((int32_t)llround((globalTop()-NSMaxY(rect))*scale)),@"w":@((uint32_t)llround(rect.size.width*scale)),@"h":@((uint32_t)llround(rect.size.height*scale))}];}result=list;
   }else if([op isEqual:@"create"]||[op isEqual:@"create-snip"]){
    NSString *label=args[@"label"];
    BOOL snip=[op isEqual:@"create-snip"];
    NSString *snipID=[args[@"snipID"]isKindOfClass:NSString.class]?args[@"snipID"]:nil;
    NSCharacterSet *safeSnipCharacters=[NSCharacterSet characterSetWithCharactersInString:@"ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz0123456789"];
    if(!hostLabel(label)||[label isEqual:@"main"]||state.windows[label])failure=@"native host label invalid or already exists";
    else if(snip&&(!snipID||snipID.length<8||snipID.length>64||[snipID rangeOfCharacterFromSet:safeSnipCharacters.invertedSet].location!=NSNotFound))failure=@"invalid snip id";
    else{
     NSWindow *window=[[NSWindow alloc]initWithContentRect:NSMakeRect(0,0,1280,800) styleMask:NSWindowStyleMaskTitled|NSWindowStyleMaskClosable|NSWindowStyleMaskMiniaturizable|NSWindowStyleMaskResizable|NSWindowStyleMaskFullSizeContentView backing:NSBackingStoreBuffered defer:NO];
     window.releasedWhenClosed=NO;window.title=@"Otto";window.titleVisibility=NSWindowTitleHidden;window.titlebarAppearsTransparent=YES;window.opaque=NO;window.backgroundColor=NSColor.clearColor;window.contentMinSize=NSMakeSize(980,640);
     WKWebViewConfiguration *configuration=[state.configuration copy];configuration.userContentController=[WKUserContentController new];if(@available(macOS 14.0,*))configuration.preferences.inactiveSchedulingPolicy=WKInactiveSchedulingPolicyNone;
     // Source build_window_with_init uses the ordinary registry window with
     // this document-start route. Add it before Attach and initial navigation;
     // the controller already validates the same ASCII-only id boundary.
     if(snip){NSString *source=[NSString stringWithFormat:@"window.__OTTO_ROUTE__='snip/%@';",snipID];[configuration.userContentController addUserScript:[[WKUserScript alloc]initWithSource:source injectionTime:WKUserScriptInjectionTimeAtDocumentStart forMainFrameOnly:YES]];}
     OttoHostDocument *document=[OttoHostDocument new];document.view=[[OttoHostView alloc]initWithFrame:window.contentView.bounds configuration:configuration];document.view.autoresizingMask=NSViewWidthSizable|NSViewHeightSizable;[document.view setValue:@NO forKey:@"drawsBackground"];document.view.navigationDelegate=document;document.view.UIDelegate=document;[window.contentView addSubview:document.view];
     NSVisualEffectView *material=[[NSVisualEffectView alloc]initWithFrame:window.contentView.bounds];material.material=NSVisualEffectMaterialSidebar;material.blendingMode=NSVisualEffectBlendingModeBehindWindow;material.state=NSVisualEffectStateFollowsWindowActiveState;material.autoresizingMask=NSViewWidthSizable|NSViewHeightSizable;[window.contentView addSubview:material positioned:NSWindowBelow relativeTo:document.view];
     OttoHostBinding *binding=[OttoHostBinding new];binding.window=window;binding.ownedWindow=window;binding.view=document.view;binding.document=document;binding.delegate=observe(owner,label,window);state.windows[label]=binding;
     if(!ottoWindowsAttach(owner,(char*)label.UTF8String,(__bridge void*)window,(__bridge void*)document.view)){
      unobserve(binding);[state.windows removeObjectForKey:label];[window close];failure=@"actual secondary bridge registration failed";
     }else{
      apply(window,args);[document.view loadRequest:[NSURLRequest requestWithURL:[NSURL URLWithString:@"wails://wails/index.html"]]];[window makeKeyAndOrderFront:nil];[NSApp activateIgnoringOtherApps:YES];[window makeFirstResponder:document.view];
     }
    }
   }else if([op isEqual:@"create-view"]){failure=createRoleView(state,args);}
   else if([op isEqual:@"focus"]){NSWindow *window=state.windows[args[@"label"]].window;if(!window)failure=@"native window is closed";else{
#ifdef OTTO_POPOUTS_TRACE
    fprintf(stderr,"POPOUTS_TRACE focus before label=%s tray=%d bar=%d\n",[args[@"label"]UTF8String],state.windows[@"otto-tray"].window.visible,state.windows[@"otto-bar"].window.visible);fflush(stderr);
#endif
    // Tao set_minimized(false) returns immediately when already restored.
    // An unconditional deminiaturize queues a later Dock restore response
    // which can order an intentionally hidden window front again.
    if(window.miniaturized)[window deminiaturize:nil];
    [window makeKeyAndOrderFront:nil];[NSApp activateIgnoringOtherApps:YES];[window makeFirstResponder:state.windows[args[@"label"]].view];
#ifdef OTTO_POPOUTS_TRACE
    fprintf(stderr,"POPOUTS_TRACE focus after label=%s tray=%d bar=%d\n",[args[@"label"]UTF8String],state.windows[@"otto-tray"].window.visible,state.windows[@"otto-bar"].window.visible);fflush(stderr);
#endif
   }}
   else if([op isEqual:@"hide-window"]){
    // Source panel hiding is idempotent when that panel was never built.
#ifdef OTTO_POPOUTS_TRACE
    fprintf(stderr,"POPOUTS_TRACE hide before label=%s found=%d visible=%d\n",[args[@"label"]UTF8String],state.windows[args[@"label"]].window!=nil,state.windows[args[@"label"]].window.visible);fflush(stderr);
#endif
    [state.windows[args[@"label"]].window orderOut:nil];
#ifdef OTTO_POPOUTS_TRACE
    fprintf(stderr,"POPOUTS_TRACE hide after label=%s visible=%d\n",[args[@"label"]UTF8String],state.windows[args[@"label"]].window.visible);fflush(stderr);
    dispatch_async(dispatch_get_main_queue(),^{@autoreleasepool{fprintf(stderr,"POPOUTS_TRACE hide next-turn label=%s tray=%d bar=%d\n",[args[@"label"]UTF8String],state.windows[@"otto-tray"].window.visible,state.windows[@"otto-bar"].window.visible);fflush(stderr);}});
#endif
   }
   else if([op isEqual:@"set-route"]){
    WKWebView *view=state.windows[args[@"label"]].view;NSString *route=args[@"route"];
    if(!view)failure=@"native view is unavailable";
    else if(![route isKindOfClass:NSString.class])failure=@"native route is invalid";
    else{
     // Providers validate their source route grammar. Serialize the complete
     // string literal here so route data cannot become evaluated JavaScript.
     NSString *hash=[@"/" stringByAppendingString:route];
     NSString *script=[NSString stringWithFormat:@"window.location.hash = %@;",json(hash)];
     // Tauri's source eval queues this real effect and ignores its result in
     // open_in_otto; the fixture independently checks the committed native DOM.
     [view evaluateJavaScript:script completionHandler:nil];
    }
   }
   else if([op isEqual:@"set-zoom"]){
    WKWebView *view=state.windows[args[@"label"]].view;
    double factor=[args[@"factor"] doubleValue];
    if(factor<0.6)factor=0.6;else if(factor>2.0)factor=2.0;
    if(!view)failure=@"native view is unavailable";
    else if(@available(macOS 11.0,*)){view.pageZoom=(CGFloat)factor;}
    else{failure=@"native pageZoom requires macOS 11 or newer";}
   }
   else if([op isEqual:@"navigate"]){WKWebView *view=state.windows[args[@"label"]].view;NSURL *url=[NSURL URLWithString:args[@"url"]];if(!view||!url)failure=@"native view is unavailable";else [view loadRequest:[NSURLRequest requestWithURL:url]];}
   else if([op isEqual:@"apply"]){NSWindow *window=state.windows[args[@"label"]].window;if(!window)failure=@"native window is closed";else apply(window,args);}
   else if([op isEqual:@"close-window"]){NSWindow *window=state.windows[args[@"label"]].window;if(!window)failure=@"native window is closed";else [window close];}
   else if([op isEqual:@"request-close"]){NSWindow *window=state.windows[args[@"label"]].window;if(!window)failure=@"native window is closed";else [window performClose:nil];}
   else if([op isEqual:@"role"]){
    NSString *role=args[@"role"];
    if([role isEqual:@"about"])[NSApp orderFrontStandardAboutPanel:nil];
    else if([role isEqual:@"hide"])[NSApp hide:nil];
    else{
     // Source Muda predefined items use these nil-target responder actions.
     // Keep an explicit host-only whitelist, never a caller-supplied selector.
     NSDictionary *actions=@{@"undo":@"undo:",@"redo":@"redo:",@"cut":@"cut:",@"copy":@"copy:",@"paste":@"paste:",@"fullscreen":@"toggleFullScreen:",@"minimize":@"performMiniaturize:",@"maximize":@"performZoom:"};
     NSString *action=actions[role];
     if(action)[NSApp sendAction:NSSelectorFromString(action) to:nil from:nil];
     else failure=@"unsupported native menu role";
    }
   }
   else if([op isEqual:@"close-backend"]){
    for(NSString *label in state.windows.allKeys){OttoHostBinding *binding=state.windows[label];unobserve(binding);[binding.view stopLoading];ottoWindowsEvent(owner,(char*)label.UTF8String,2);if(binding.ownedWindow)[binding.ownedWindow close];}
    [state.windows removeAllObjects];[owners removeObjectForKey:@(owner)];ottoWindowsClosed(owner);
   }else failure=@"unknown native window operation";
  }@catch(NSException *exception){failure=@"native window operation failed";}
  NSString *encoded=json(result);ottoWindowsComplete(owner,call,(char*)encoded.UTF8String,failure?(char*)failure.UTF8String:NULL);
 }};
 if(NSThread.isMainThread)run();else dispatch_async(dispatch_get_main_queue(),run);
}}
