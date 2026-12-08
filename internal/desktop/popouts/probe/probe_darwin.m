//go:build darwin && cgo && otto_native_popouts_probe
#import <Cocoa/Cocoa.h>
#import <WebKit/WebKit.h>
#import <stdio.h>
extern void ottoPopoutsProbeReport(char*,int);
extern int ottoPopoutsProbePanels(void);
extern int ottoPopoutsProbeFrameAndClose(void);
extern int ottoPopoutsProbeRemembered(void);
extern int ottoPopoutsProbeRecreatedFrame(void);
extern int ottoPopoutsProbeClose(char*);
extern int ottoPopoutsProbeNonminiFocusHide(void);
static BOOL check(NSString *name,BOOL passed){ottoPopoutsProbeReport((char*)name.UTF8String,passed);return passed;}

@interface OttoPopoutWeakObjects:NSObject
@property(weak)NSWindow *window;
@property(weak)WKWebView *view;
@end
@implementation OttoPopoutWeakObjects @end
@interface OttoPopoutCommandProbe:NSObject
@property(strong)NSWindow *primary;
@property(strong)WKWebView *primaryView;
@property(strong)NSMutableDictionary<NSString*,OttoPopoutWeakObjects*> *objects;
@property(strong)NSMutableArray<OttoPopoutWeakObjects*> *closed;
@property NSUInteger attempts;
@property BOOL finished;
-(void)start;
@end
static OttoPopoutCommandProbe *probe;
@implementation OttoPopoutCommandProbe
-(void)later:(NSUInteger)ms then:(void(^)(void))block{@autoreleasepool{dispatch_after(dispatch_time(DISPATCH_TIME_NOW,(int64_t)ms*NSEC_PER_MSEC),dispatch_get_main_queue(),^{@autoreleasepool{block();}});}}
-(void)finish{@autoreleasepool{if(self.finished)return;self.finished=YES;ottoPopoutsProbeReport("complete",1);}}
-(void)expect:(NSString*)script view:(WKWebView*)view name:(NSString*)name then:(void(^)(void))next{@autoreleasepool{
 if(!view){check(name,NO);[self finish];return;}
 [view evaluateJavaScript:script completionHandler:^(id value,NSError *error){@autoreleasepool{
  if(!error&&[value boolValue]){check(name,YES);self.attempts=0;next();return;}
  if(++self.attempts>100){fprintf(stderr,"popout assertion %s: %s url=%s\n",name.UTF8String,error.localizedDescription.UTF8String?:"condition false",view.URL.absoluteString.UTF8String?:"nil");fflush(stderr);check(name,NO);[self finish];return;}
  [self later:100 then:^{@autoreleasepool{[self expect:script view:view name:name then:next];}}];
 }}];
}}
-(void)run:(NSString*)script view:(WKWebView*)view then:(void(^)(void))next{@autoreleasepool{
 [view evaluateJavaScript:script completionHandler:^(id value,NSError *error){@autoreleasepool{
  if(error){fprintf(stderr,"popout driver JS: %s\n",error.localizedDescription.UTF8String);fflush(stderr);check(@"native-popout-script-driver",NO);[self finish];return;}next();
 }}];
}}
-(void)start{@autoreleasepool{
 [self expect:@"window.popoutFirstBridge===true&&window.popoutContext?.label==='main'" view:self.primaryView name:@"popout-main-real-first-script-native-context" then:^{@autoreleasepool{
  [self run:@"window.open1=false;(async()=>{const label=await __OTTO_NATIVE__.invoke('open_popout',{route:' #/home ',title:'Window\\n one'});window.open1=label==='popout-1';})().catch(e=>window.popoutError=String(e));void 0" view:self.primaryView then:^{@autoreleasepool{
   [self expect:@"window.open1===true&&!window.popoutError" view:self.primaryView name:@"real-native-open-popout-command" then:^{@autoreleasepool{[self firstView];}}];
  }}];
 }}];
}}
-(void)firstView{@autoreleasepool{
 OttoPopoutWeakObjects *objects=self.objects[@"popout-1"];WKWebView *view=objects.view;NSWindow *window=objects.window;
 if(!check(@"popout-command-created-actual-distinct-window-and-view",window&&view&&window!=self.primary&&view!=self.primaryView&&view.window==window)){[self finish];return;}
 check(@"popout-command-native-title-and-chrome",[window.title isEqual:@"Window one"]&&(window.styleMask&NSWindowStyleMaskFullSizeContentView)&&window.titlebarAppearsTransparent&&window.titleVisibility==NSWindowTitleHidden);
 check(@"popout-command-separate-controller-shared-local-credentials",view.configuration.userContentController!=self.primaryView.configuration.userContentController&&view.configuration.websiteDataStore==self.primaryView.configuration.websiteDataStore);
 [self expect:@"window.popoutFirstBridge===true&&window.popoutContext?.label==='popout-1'&&window.popoutContext?.owner===null&&window.popoutFirstTitle==='Window one'&&location.search==='?popout=1'&&location.hash==='#/home'" view:view name:@"popout-native-title-and-identity-before-first-document-script" then:^{@autoreleasepool{[self repeatAndSecond];}}];
}}
-(void)repeatAndSecond{@autoreleasepool{
 [self run:@"window.open2=false;(async()=>{const same=await __OTTO_NATIVE__.invoke('open_popout',{route:'/home',title:'replacement'});const other=await __OTTO_NATIVE__.invoke('open_popout',{route:'git',title:'Git fixture'});window.open2=same==='popout-1'&&other==='popout-2';})().catch(e=>window.popoutError=String(e));void 0" view:self.primaryView then:^{@autoreleasepool{
  [self expect:@"window.open2===true&&!window.popoutError" view:self.primaryView name:@"native-popout-route-singleton-and-distinct-second-route" then:^{@autoreleasepool{
   check(@"native-popout-repeat-keeps-same-objects-and-original-title",self.objects.count==2&&[self.objects[@"popout-1"].window.title isEqual:@"Window one"]&&self.objects[@"popout-1"].window!=self.objects[@"popout-2"].window);
   [self expect:@"window.popoutContext?.label==='popout-2'&&location.hash==='#/git'" view:self.objects[@"popout-2"].view name:@"second-real-popout-document-context" then:^{@autoreleasepool{
    check(@"generic-native-focus-then-hide-on-nonminimized-view",ottoPopoutsProbeNonminiFocusHide()!=0&&!self.objects[@"popout-2"].window.visible);
    [self later:200 then:^{@autoreleasepool{
     check(@"generic-native-focus-does-not-queue-delayed-dock-reopen",!self.objects[@"popout-2"].window.visible);
     [self openInOtto];
    }}];
   }}];
  }}];
 }}];
}}
-(void)openInOtto{@autoreleasepool{
 if(!check(@"native-popout-fixture-creates-real-tray-and-bar-panels",ottoPopoutsProbePanels()!=0)){[self finish];return;}
 if(!check(@"native-popout-fixture-panels-actually-visible",self.objects[@"otto-tray"].window.visible&&self.objects[@"otto-bar"].window.visible)){[self finish];return;}
 [self run:@"window.openInDone=false;__OTTO_NATIVE__.invoke('open_in_otto',{route:'settings/appearance'}).then(()=>window.openInDone=true).catch(e=>window.popoutError=String(e));void 0" view:self.objects[@"popout-2"].view then:^{@autoreleasepool{
  [self expect:@"window.openInDone===true&&!window.popoutError" view:self.objects[@"popout-2"].view name:@"real-open-in-otto-command-wire-result" then:^{@autoreleasepool{
   check(@"real-open-in-otto-hides-actual-tray-and-bar",!self.objects[@"otto-tray"].window.visible&&!self.objects[@"otto-bar"].window.visible);
   [self expect:@"location.hash==='#/settings/appearance'&&window.popoutContext?.label==='main'" view:self.primaryView name:@"real-open-in-otto-changes-actual-primary-route" then:^{@autoreleasepool{
    check(@"real-open-in-otto-focuses-existing-primary",self.primary.visible&&self.primary.keyWindow);
    [self persistence];
   }}];
  }}];
 }}];
}}
-(void)persistence{@autoreleasepool{
 [self.closed addObject:self.objects[@"popout-1"]];
 check(@"actual-popout-final-frame-save-and-native-close",ottoPopoutsProbeFrameAndClose()!=0);
 [self.objects removeObjectForKey:@"popout-1"];
 check(@"actual-popout-frame-store-retains-source-route-recency",ottoPopoutsProbeRemembered()!=0);
 [self later:150 then:^{@autoreleasepool{
  OttoPopoutWeakObjects *closed=self.closed.firstObject;
  check(@"closed-first-popout-native-objects-released",!closed.window&&!closed.view);
  [self run:@"window.open3=false;__OTTO_NATIVE__.invoke('open_popout',{route:'home'}).then(label=>window.open3=label==='popout-3').catch(e=>window.popoutError=String(e));void 0" view:self.primaryView then:^{@autoreleasepool{
   [self expect:@"window.open3===true&&!window.popoutError" view:self.primaryView name:@"real-popout-reopen-consumes-fresh-label" then:^{@autoreleasepool{
    [self expect:@"window.popoutContext?.label==='popout-3'&&location.hash==='#/home'" view:self.objects[@"popout-3"].view name:@"reopened-popout-has-fresh-native-bridge-context" then:^{@autoreleasepool{
     check(@"reopened-popout-restores-saved-physical-frame",ottoPopoutsProbeRecreatedFrame()!=0);
     [self invalidRoute];
    }}];
   }}];
  }}];
 }}];
}}
-(void)invalidRoute{@autoreleasepool{
 // Source rejects s and s/..., not the ordinary alphabet-valid share module.
 [self run:@"window.invalidDenied=false;__OTTO_NATIVE__.invoke('open_popout',{route:'s/secret'}).then(()=>window.invalidDenied=false).catch(()=>window.invalidDenied=true);void 0" view:self.primaryView then:^{@autoreleasepool{
  [self expect:@"window.invalidDenied===true" view:self.primaryView name:@"actual-native-popout-command-rejects-source-forbidden-route" then:^{@autoreleasepool{
   check(@"invalid-native-popout-route-creates-no-window",self.objects.count==4);
   [self cleanup];
  }}];
 }}];
}}
-(void)cleanup{@autoreleasepool{
 for(NSString *label in self.objects.allKeys){[self.closed addObject:self.objects[label]];check([@"actual-popout-fixture-close-" stringByAppendingString:label],ottoPopoutsProbeClose((char*)label.UTF8String)!=0);}
 [self.objects removeAllObjects];
 [self later:150 then:^{@autoreleasepool{
  BOOL released=YES;for(OttoPopoutWeakObjects *objects in self.closed)if(objects.window||objects.view)released=NO;
  check(@"all-closed-popout-and-fixture-panel-native-objects-released",released);
  [self expect:@"window.popoutContext?.label==='main'&&typeof window.__OTTO_NATIVE__==='object'" view:self.primaryView name:@"primary-native-assets-and-bridge-survive-popout-cleanup" then:^{@autoreleasepool{[self finish];}}];
 }}];
}}
@end
void otto_popouts_probe_created(const char *label,void *window,void *view){@autoreleasepool{
 OttoPopoutWeakObjects *objects=[OttoPopoutWeakObjects new];objects.window=(__bridge NSWindow*)window;objects.view=(__bridge WKWebView*)view;probe.objects[[NSString stringWithUTF8String:label]]=objects;
}}
int otto_popouts_probe_show_panels(void){@autoreleasepool{
 if(!NSThread.isMainThread)return 0;
 for(NSString *label in @[@"otto-tray",@"otto-bar"]){
  OttoPopoutWeakObjects *objects=probe.objects[label];NSWindow *panel=objects.window;WKWebView *view=objects.view;
  if(![panel isKindOfClass:NSPanel.class]||!(panel.styleMask&NSWindowStyleMaskNonactivatingPanel)||view.window!=panel)return 0;
  // Exact frozen panel::show_without_activation sequence, with no generic
  // focus/unminimize/activation operation substituted into fixture setup.
  [panel orderFrontRegardless];[panel makeKeyWindow];[panel makeFirstResponder:view];
 }
 return 1;
}}
void otto_popouts_probe_start(void *window,void *view){@autoreleasepool{
 probe=[OttoPopoutCommandProbe new];probe.primary=(__bridge NSWindow*)window;probe.primaryView=(__bridge WKWebView*)view;probe.objects=[NSMutableDictionary dictionary];probe.closed=[NSMutableArray array];
 [probe later:150 then:^{@autoreleasepool{[probe start];}}];
}}
