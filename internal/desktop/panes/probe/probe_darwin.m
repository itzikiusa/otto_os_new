//go:build darwin && cgo && otto_native_panes_probe

#import <Cocoa/Cocoa.h>
#import <WebKit/WebKit.h>
extern void ottoPanesProbeReport(char*,int);
extern void ottoPanesProbeMarkQuitting(void);
extern int ottoPanesProbeUnboundClose(void);
extern int ottoPanesProbeFocused(char*);
static void report(const char *name,BOOL passed){ottoPanesProbeReport((char*)name,passed?1:0);}
@interface OttoPaneFixture:NSObject
@property(nonatomic,weak) NSWindow *window;
@property(nonatomic,weak) WKWebView *primary;
@property(nonatomic,strong) WKWebView *child;
@property(nonatomic,weak) NSWindow *companion;
@property(nonatomic) NSRect originalFrame;
@property(nonatomic) NSInteger seenPhase;
@property(nonatomic) BOOL finished;
@property(nonatomic) BOOL closeRequested;
@property(nonatomic) BOOL quitCloseRequested;
@property(nonatomic) NSInteger entered;
@property(nonatomic) NSInteger exited;
@property(nonatomic,strong) NSMutableArray *observations;
@end
static OttoPaneFixture *fixture;
@implementation OttoPaneFixture
-(void)finish{if(self.finished)return;self.finished=YES;for(id observer in self.observations)[NSNotificationCenter.defaultCenter removeObserver:observer];self.observations=nil;report("complete",YES);fixture=nil;}
-(void)later{__weak OttoPaneFixture *weak=self;dispatch_after(dispatch_time(DISPATCH_TIME_NOW,20*NSEC_PER_MSEC),dispatch_get_main_queue(),^{OttoPaneFixture *strong=weak;if(strong&&!strong.finished)[strong poll];});}
-(void)advance:(NSInteger)phase{self.seenPhase=phase;[self.primary evaluateJavaScript:[NSString stringWithFormat:@"window.paneFixture.nativeAdvance=%ld",(long)phase] completionHandler:nil];[self later];}
-(void)reportChecks:(NSArray*)checks{for(NSDictionary *check in checks)report([check[@"name"]UTF8String],[check[@"ok"]boolValue]);}
-(void)document:(const char*)name then:(void(^)(void))next{
 [self.child evaluateJavaScript:@"window.paneFixture.sentinel==='original-pane-document'&&!window.__OTTO_NATIVE__._isClosed()" completionHandler:^(id value,NSError *error){report(name,!error&&[value boolValue]);next();}];
}
-(void)poll{
 if(self.finished)return;
 [self.primary evaluateJavaScript:@"({phase:window.paneFixture?.phase??0,error:window.paneFixture?.error??null,checks:window.paneFixture?.checks??[]})" completionHandler:^(id raw,NSError *error){
  if(self.finished)return;
  if(error||![raw isKindOfClass:NSDictionary.class]){[self later];return;}
  NSDictionary *value=raw;NSInteger phase=[value[@"phase"]integerValue];
  if(phase==99){fprintf(stderr,"pane client error: %s\n",[value[@"error"]description].UTF8String);[self reportChecks:value[@"checks"]];report("pane-native-client-completed",NO);[self finish];return;}
  if(phase==self.seenPhase||phase==0){[self later];return;}
  if(phase==1){
   self.originalFrame=self.window.frame;
   for(NSView *view in self.window.contentView.subviews)if(view!=self.primary&&[view isKindOfClass:WKWebView.class]){self.child=(WKWebView*)view;break;}
   report("actual-native-child-created",self.child!=nil);
   if(!self.child){[self finish];return;}
   report("pane-distinct-user-content-controller",self.child.configuration.userContentController!=self.primary.configuration.userContentController);
   [NSApp activateIgnoringOtherApps:YES];[self.window makeKeyAndOrderFront:nil];[self.window makeFirstResponder:self.primary];
   report("native-focus-identifies-actual-host",ottoPanesProbeFocused("main"));
   [self.window makeFirstResponder:self.child];report("native-focus-identifies-attached-child",ottoPanesProbeFocused("otto-pane-main"));
   NSWindow *unrelated=[[NSWindow alloc]initWithContentRect:NSMakeRect(0,0,100,100) styleMask:NSWindowStyleMaskTitled backing:NSBackingStoreBuffered defer:NO];unrelated.releasedWhenClosed=NO;[unrelated makeKeyAndOrderFront:nil];
   report("native-focus-rejects-unowned-key-window",ottoPanesProbeFocused(""));[unrelated close];[self.window makeKeyAndOrderFront:nil];[self.window makeFirstResponder:self.primary];

   report("pane-preserves-real-wails-asset-scheme",[self.child.configuration urlSchemeHandlerForURLScheme:@"wails"]==[self.primary.configuration urlSchemeHandlerForURLScheme:@"wails"]&&[self.child.configuration urlSchemeHandlerForURLScheme:@"wails"]!=nil);
   report("pane-preserves-host-data-store",self.child.configuration.websiteDataStore==self.primary.configuration.websiteDataStore);
   report("pane-real-attached-native-bounds",self.child.window==self.window&&fabs(self.child.frame.origin.x-300)<1&&fabs(self.child.frame.size.width-500)<1&&fabs(self.child.frame.size.height-430)<1&&!self.child.hidden);
   [self.child evaluateJavaScript:@"({checks:window.paneFixture.checks,separate:typeof window.webkit.messageHandlers.external==='undefined',fetch:false})" completionHandler:^(id child,NSError *childError){
    report("pane-no-primary-wails-external-identity",!childError&&[child[@"separate"]boolValue]);if(!childError)[self reportChecks:child[@"checks"]];[self advance:phase];
   }];return;
  }
  if(phase==2){
   self.companion=self.child.window;[self.companion makeKeyAndOrderFront:nil];[self.companion makeFirstResponder:self.child];report("native-focus-identifies-actual-companion",ottoPanesProbeFocused("otto-pane-window-main"));report("side-detach-same-view-distinct-native-window",self.companion&&self.companion!=self.window&&self.child.superview==self.companion.contentView);
   report("native-companion-delegate-forwards-fullscreen-lifecycle",[self.companion.delegate respondsToSelector:@selector(windowDidEnterFullScreen:)]&&[self.companion.delegate respondsToSelector:@selector(windowDidExitFullScreen:)]&&[self.companion.delegate respondsToSelector:@selector(windowDidResize:)]);
   report("side-detach-fills-native-window",NSEqualRects(self.child.frame,self.companion.contentView.bounds)&&!self.child.hidden);
   __weak OttoPaneFixture *weak=self;self.observations=[NSMutableArray array];
   [self.observations addObject:[NSNotificationCenter.defaultCenter addObserverForName:NSWindowDidEnterFullScreenNotification object:self.companion queue:nil usingBlock:^(NSNotification *note){weak.entered++;}]];
   [self.observations addObject:[NSNotificationCenter.defaultCenter addObserverForName:NSWindowDidExitFullScreenNotification object:self.companion queue:nil usingBlock:^(NSNotification *note){weak.exited++;}]];
   [self document:"side-detach-preserves-same-dom-and-channel" then:^{[self advance:phase];}];return;
  }
  if(phase==7){report("native-pane-window-level-elevated",self.child.window.level>NSNormalWindowLevel);[self advance:phase];return;}
  if(phase==8){report("native-pane-window-maximized",self.child.window.isZoomed);[self advance:phase];return;}
  if(phase==9){if(self.entered==0){[self later];return;}report("native-pane-window-fullscreen-entered",(self.child.window.styleMask&NSWindowStyleMaskFullScreen)!=0);
   [self.primary evaluateJavaScript:@"window.paneFixture.stateEvents.some(state=>state?.fullscreen===true)" completionHandler:^(id emitted,NSError *err){report("native-fullscreen-notification-emits-pane-state",!err&&[emitted boolValue]);[self advance:phase];}];return;}
  if(phase==10){if(self.exited==0){[self later];return;}report("native-pane-window-fullscreen-exited",(self.child.window.styleMask&NSWindowStyleMaskFullScreen)==0);[self advance:phase];return;}
  if(phase==3){[self.window makeKeyAndOrderFront:nil];[self.window makeFirstResponder:self.child];report("native-focus-after-companion-return-has-no-stale-window",ottoPanesProbeFocused("otto-pane-main"));self.window.level=NSFloatingWindowLevel;report("side-return-same-native-parent",self.child.window==self.window);report("side-return-companion-destroyed",self.companion==nil||!self.companion.visible);[self document:"side-return-retains-dom" then:^{[self advance:phase];}];return;}
  if(phase==4){
   if(!self.closeRequested){
    report("primary-detach-preserves-existing-host-level",self.window.level>NSNormalWindowLevel);
    report("primary-detach-same-child-companion",self.child.window!=self.window&&self.child.window!=nil);
    report("primary-detach-real-host-frame-adjusted",!NSEqualRects(self.originalFrame,self.window.frame));
    self.closeRequested=YES;[self.child.window performClose:nil];[self later];return;
   }
   if(self.child.window!=self.window){[self later];return;}
   report("companion-close-intercept-returns-child",self.child.window==self.window&&self.window.visible);
   [self advance:phase];return;
  }
  if(phase==5){report("primary-return-restores-original-host-frame",fabs(self.window.frame.origin.x-self.originalFrame.origin.x)<2&&fabs(self.window.frame.origin.y-self.originalFrame.origin.y)<2&&fabs(self.window.frame.size.width-self.originalFrame.size.width)<2&&fabs(self.window.frame.size.height-self.originalFrame.size.height)<2);[self document:"primary-return-same-dom-and-channel" then:^{[self advance:phase];}];return;}
  if(phase==6){
   report("pane-close-removes-native-child",self.child.superview==nil);[self.window makeKeyAndOrderFront:nil];[self.window makeFirstResponder:self.primary];report("native-focus-after-child-destruction-is-host",ottoPanesProbeFocused("main"));
   [self reportChecks:value[@"checks"]];
   [self.primary callAsyncJavaScript:@"const runtime=await import('/wails/runtime.js');return typeof window.webkit.messageHandlers.external?.postMessage==='function'&&typeof runtime.Events.Emit==='function'&&!window.__OTTO_NATIVE__._isClosed();" arguments:@{} inFrame:nil inContentWorld:WKContentWorld.pageWorld completionHandler:^(id intact,NSError *err){if(self.finished)return;report("pane-cleanup-preserves-primary-wails-and-native-handlers",!err&&[intact isKindOfClass:NSNumber.class]&&[intact boolValue]);[self advance:phase];}];return;
  }
  if(phase==13){
   self.child=nil;for(NSView *view in self.window.contentView.subviews)if(view!=self.primary&&[view isKindOfClass:WKWebView.class]){self.child=(WKWebView*)view;break;}
   report("quitting-fixture-second-real-pane-created",self.child!=nil);if(!self.child){[self finish];return;}[self advance:phase];return;
  }
  if(phase==14){
   if(!self.quitCloseRequested){self.quitCloseRequested=YES;self.companion=self.child.window;ottoPanesProbeMarkQuitting();[self.companion performClose:nil];[self later];return;}
   report("explicit-quitting-bypasses-native-return-interception",!self.companion.visible&&self.child.window!=self.window);
   [self finish];return;
  }
  report("unexpected-native-pane-phase",NO);[self finish];
 }];
}
@end
void otto_panes_probe_start(void *window,void *view){
 report("unbound-backend-background-close-before-wails-loop",ottoPanesProbeUnboundClose()!=0);
 fixture=[OttoPaneFixture new];fixture.window=(__bridge NSWindow*)window;fixture.primary=(__bridge WKWebView*)view;fixture.originalFrame=fixture.window.frame;
 __weak OttoPaneFixture *weak=fixture;dispatch_after(dispatch_time(DISPATCH_TIME_NOW,60*NSEC_PER_SEC),dispatch_get_main_queue(),^{OttoPaneFixture *strong=weak;if(strong&&!strong.finished){report("actual-pane-assertion-watchdog",NO);[strong finish];}});
 dispatch_async(dispatch_get_main_queue(),^{[fixture poll];});
}
