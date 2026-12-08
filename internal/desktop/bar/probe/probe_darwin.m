//go:build darwin && cgo && otto_native_bar_probe
#import <Cocoa/Cocoa.h>
#import <WebKit/WebKit.h>
#import <stdio.h>
extern void ottoBarProbeReport(char*,int);
extern int ottoBarProbeObserve(int);
extern int ottoBarProbeAction(int);
extern int ottoBarProbeClosed(void);
static BOOL check(NSString *name,BOOL passed){ottoBarProbeReport((char*)name.UTF8String,passed);return passed;}
@interface OttoBarCommandProbe:NSObject
@property(strong)NSWindow *primary;
@property(strong)WKWebView *primaryView;
@property(weak)NSPanel *panel;
@property(weak)WKWebView *panelView;
@property pid_t frontmost;
@property NSUInteger attempts;
@property BOOL finished;
@property NSRect workArea;
@property double anchorBottom;
@property(copy)NSString *oldDocument;
-(void)start;
@end
static OttoBarCommandProbe *probe;
@implementation OttoBarCommandProbe
-(void)later:(NSUInteger)ms then:(void(^)(void))block{@autoreleasepool{dispatch_after(dispatch_time(DISPATCH_TIME_NOW,(int64_t)ms*NSEC_PER_MSEC),dispatch_get_main_queue(),^{@autoreleasepool{block();}});}}
-(void)finish{@autoreleasepool{if(self.finished)return;self.finished=YES;ottoBarProbeReport("complete",1);}}
-(void)expect:(NSString*)script view:(WKWebView*)view name:(NSString*)name then:(void(^)(void))next{@autoreleasepool{
 if(!view){check(name,NO);[self finish];return;}
 [view evaluateJavaScript:script completionHandler:^(id value,NSError *error){@autoreleasepool{
  if(!error&&[value boolValue]){check(name,YES);self.attempts=0;next();return;}
  if(++self.attempts>100){fprintf(stderr,"bar assertion %s: %s\n",name.UTF8String,error.localizedDescription.UTF8String?:"condition false");fflush(stderr);check(name,NO);[self finish];return;}
  [self later:100 then:^{@autoreleasepool{[self expect:script view:view name:name then:next];}}];
 }}];
}}
-(void)run:(NSString*)script view:(WKWebView*)view then:(void(^)(void))next{@autoreleasepool{
 [view evaluateJavaScript:script completionHandler:^(id value,NSError *error){@autoreleasepool{
  if(error){fprintf(stderr,"bar JS driver: %s\n",error.localizedDescription.UTF8String);fflush(stderr);check(@"bar-native-driver-script",NO);[self finish];return;}next();
 }}];
}}
-(void)start{@autoreleasepool{
 [self expect:@"barFirstBridge===true&&barContext?.label==='main'" view:self.primaryView name:@"bar-primary-real-first-script-native-context" then:^{@autoreleasepool{
  [self expect:@"barFirstBridge===true&&barContext?.label==='otto-bar'&&barShown.length===0&&barHidden===0&&barVoice.length===0" view:self.panelView name:@"bar-panel-real-first-script-native-context" then:^{@autoreleasepool{
   if(!ottoBarProbeObserve(0)){[self finish];return;}
   check(@"canceled-bar-observation-never-borrows-native-handles",ottoBarProbeAction(5)!=0);
   self.frontmost=NSWorkspace.sharedWorkspace.frontmostApplication.processIdentifier;
   if(!check(@"real-tray-service-shows-before-bar-mutual-exclusion",ottoBarProbeAction(3)&&!ottoBarProbeAction(6))){[self finish];return;}
   [self run:@"window.showDone=false;__OTTO_NATIVE__.invoke('bar_show').then(()=>showDone=true).catch(e=>window.barError=String(e));void 0" view:self.primaryView then:^{@autoreleasepool{
    [self expect:@"showDone===true&&!window.barError" view:self.primaryView name:@"actual-native-bar-show-command" then:^{@autoreleasepool{
     [self expect:@"barShown.length===1&&barShown[0].width===680&&barShown[0].height===56&&document.hasFocus()" view:self.panelView name:@"actual-bar-shown-payload-and-dom-focus" then:^{@autoreleasepool{
      if(!ottoBarProbeObserve(1)){[self finish];return;}
      check(@"bar-show-hides-actual-tray-panel",ottoBarProbeAction(6)!=0);
      [self expect:@"barShown.length===0&&barHidden===0&&barVoice.length===0" view:self.primaryView name:@"bar-events-target-only-native-panel-lease" then:^{@autoreleasepool{[self resize];}}];
     }}];
    }}];
   }}];
  }}];
 }}];
}}
-(void)resize{@autoreleasepool{
 [self run:@"window.resizeDone=false;__OTTO_NATIVE__.invoke('bar_resize',{height:5000,width:5000}).then(f=>{window.barFrame=f;resizeDone=true}).catch(e=>window.barError=String(e));void 0" view:self.panelView then:^{@autoreleasepool{
  [self expect:@"resizeDone===true&&barFrame.width<=720&&barFrame.height<=560&&barFrame.radius===18&&!window.barError" view:self.panelView name:@"actual-bar-resize-returns-source-clamped-frame" then:^{@autoreleasepool{
   if(!ottoBarProbeObserve(2)){[self finish];return;}
   [self run:@"window.resizeSmall=false;__OTTO_NATIVE__.invoke('bar_resize',{height:1,width:1,radius:5}).then(f=>{window.smallFrame=f;resizeSmall=true}).catch(e=>window.barError=String(e));void 0" view:self.panelView then:^{@autoreleasepool{
    [self expect:@"resizeSmall===true&&smallFrame.width===360&&smallFrame.height===40&&smallFrame.radius===5&&!window.barError" view:self.panelView name:@"actual-bar-resize-minimum-and-explicit-radius" then:^{@autoreleasepool{
     if(!ottoBarProbeObserve(3)){[self finish];return;}[self hideAndToggle];
    }}];
   }}];
  }}];
 }}];
}}
-(void)hideAndToggle{@autoreleasepool{
 [self run:@"window.hideDone=false;__OTTO_NATIVE__.invoke('bar_hide').then(()=>hideDone=true).catch(e=>window.barError=String(e));void 0" view:self.panelView then:^{@autoreleasepool{
  [self expect:@"hideDone===true&&barHidden===1&&!window.barError" view:self.panelView name:@"actual-bar-hide-command-and-targeted-hidden-event" then:^{@autoreleasepool{
   if(!ottoBarProbeObserve(4)){[self finish];return;}
   [self run:@"window.secondHide=false;__OTTO_NATIVE__.invoke('bar_hide').then(()=>secondHide=true);void 0" view:self.panelView then:^{@autoreleasepool{
    [self expect:@"secondHide===true&&barHidden===1" view:self.panelView name:@"source-hidden-bar-hide-does-not-emit-again" then:^{@autoreleasepool{
     [self run:@"window.toggleDone=false;__OTTO_NATIVE__.invoke('bar_toggle').then(()=>toggleDone=true);void 0" view:self.panelView then:^{@autoreleasepool{
      [self expect:@"toggleDone===true&&barShown.length===2&&barShown[1].width===360&&barShown[1].height===40" view:self.panelView name:@"actual-bar-toggle-restores-stored-size" then:^{@autoreleasepool{
       [self run:@"window.toggleHidden=false;__OTTO_NATIVE__.invoke('bar_toggle').then(()=>toggleHidden=true);void 0" view:self.panelView then:^{@autoreleasepool{
        [self expect:@"toggleHidden===true&&barHidden===2" view:self.panelView name:@"actual-bar-second-toggle-hides" then:^{@autoreleasepool{[self voice];}}];
       }}];
      }}];
     }}];
    }}];
   }}];
  }}];
 }}];
}}
-(void)voice{@autoreleasepool{
 if(!check(@"actual-native-voice-press-shows-hidden-bar",ottoBarProbeAction(0)!=0)){[self finish];return;}
 [self expect:@"barShown.length===3&&barVoice.length===1&&barVoice[0]===true" view:self.panelView name:@"actual-voice-pressed-targeted-after-shown" then:^{@autoreleasepool{
  check(@"actual-native-voice-release",ottoBarProbeAction(1)!=0);
  [self expect:@"barShown.length===3&&barVoice.length===2&&barVoice[1]===false" view:self.panelView name:@"actual-voice-release-does-not-show-again" then:^{@autoreleasepool{
   if(!check(@"actual-tray-show-hides-bar-before-Ask",ottoBarProbeAction(3)&&!self.panel.visible)){[self finish];return;}
   if(!check(@"real-native-Ask-menu-target-dispatched",ottoBarProbeAction(4)!=0)){[self finish];return;}
   [self expect:@"barShown.length===4&&barHidden===3&&document.hasFocus()" view:self.panelView name:@"actual-tray-Ask-menu-opens-real-bar-service" then:^{@autoreleasepool{
    check(@"actual-tray-Ask-hides-tray-panel",ottoBarProbeAction(6)!=0);
    [self reload];
   }}];
  }}];
 }}];
}}
-(void)reload{@autoreleasepool{
 [self.panelView evaluateJavaScript:@"barDocument" completionHandler:^(id value,NSError *error){@autoreleasepool{
  if(error||![value isKindOfClass:NSString.class]){check(@"bar-reload-records-existing-document",NO);[self finish];return;}
  self.oldDocument=value;[self.panelView reload];[self later:100 then:^{@autoreleasepool{
   NSData *encoded=[NSJSONSerialization dataWithJSONObject:@[self.oldDocument] options:0 error:nil];NSString *old=[[NSString alloc]initWithData:encoded encoding:NSUTF8StringEncoding];
   NSString *condition=[NSString stringWithFormat:@"barDocument!==(%@)[0]&&barFirstBridge===true&&barContext?.label==='otto-bar'&&barShown.length===0",old];
   [self expect:condition view:self.panelView name:@"actual-bar-reload-new-document-and-native-context" then:^{@autoreleasepool{
    check(@"actual-bar-observation-rechecks-current-reload-lease",ottoBarProbeObserve(5)!=0);
    [self run:@"window.afterReload=false;__OTTO_NATIVE__.invoke('bar_show').then(()=>afterReload=true);void 0" view:self.panelView then:^{@autoreleasepool{
     [self expect:@"afterReload===true&&barShown.length===1&&barShown[0].width===360&&barShown[0].height===40" view:self.panelView name:@"actual-bar-events-reach-fresh-native-generation" then:^{@autoreleasepool{[self close];}}];
    }}];
   }}];
  }}];
 }}];
}}
-(void)close{@autoreleasepool{
 check(@"actual-bar-service-and-backend-close",ottoBarProbeAction(2)!=0);
 [self later:150 then:^{@autoreleasepool{
  check(@"closed-bar-owner-rejects-borrowed-observation-and-detaches-lease",ottoBarProbeClosed()!=0);
  check(@"actual-bar-native-panel-and-webview-released",!self.panel&&!self.panelView);
  [self expect:@"barContext?.label==='main'&&typeof __OTTO_NATIVE__==='object'&&barShown.length===0&&barVoice.length===0" view:self.primaryView name:@"primary-assets-bridge-survive-bar-provider-cleanup" then:^{@autoreleasepool{[self finish];}}];
 }}];
}}
@end
static NSVisualEffectView *effectFor(NSPanel *panel){for(NSView *child in panel.contentView.subviews)if([child isKindOfClass:NSVisualEffectView.class])return (NSVisualEffectView*)child;return nil;}
int otto_bar_probe_observe(int stage,void *rawWindow,void *rawView){@autoreleasepool{
 NSPanel *panel=(__bridge NSPanel*)rawWindow;WKWebView *view=(__bridge WKWebView*)rawView;
 if(!NSThread.isMainThread||![panel isKindOfClass:NSPanel.class]||![view isKindOfClass:WKWebView.class]||view.window!=panel)return 0;
 NSVisualEffectView *effect=effectFor(panel);BOOL passed=YES;double top=NSScreen.screens.count?NSMaxY(NSScreen.screens.firstObject.frame):0;
 if(stage==0){
  passed&=check(@"actual-bar-hidden-nonactivating-status-panel-configuration",!panel.visible&&(panel.styleMask&NSWindowStyleMaskNonactivatingPanel)&&panel.canBecomeKeyWindow&&!panel.canBecomeMainWindow&&panel.level==NSStatusWindowLevel&&panel.floatingPanel&&!panel.hidesOnDeactivate&&!panel.becomesKeyOnlyIfNeeded);
  passed&=check(@"actual-bar-HUD-active-glass-and-rounded-default-pill",effect&&effect.material==NSVisualEffectMaterialHUDWindow&&effect.state==NSVisualEffectStateActive&&effect.blendingMode==NSVisualEffectBlendingModeBehindWindow&&panel.contentView.layer.masksToBounds&&fabs(panel.contentView.layer.cornerRadius-28)<0.01&&panel.contentView.bounds.size.width==680&&panel.contentView.bounds.size.height==56);
  passed&=check(@"actual-bar-distinct-controller-and-shared-local-credential-store",view.configuration.userContentController!=probe.primaryView.configuration.userContentController&&view.configuration.websiteDataStore==probe.primaryView.configuration.websiteDataStore);
  NSScreen *screen=nil;NSPoint cursor=NSEvent.mouseLocation;for(NSScreen *candidate in NSScreen.screens)if(NSPointInRect(cursor,candidate.frame)){screen=candidate;break;}if(!screen)screen=NSScreen.screens.firstObject;
  if(!screen)return 0;probe.workArea=screen.visibleFrame;probe.anchorBottom=top-NSMinY(probe.workArea)-96;
 }else if(stage==1){
  NSResponder *responder=panel.firstResponder;BOOL wk=responder==view||([responder isKindOfClass:NSView.class]&&[(NSView*)responder isDescendantOf:view]);
  passed&=check(@"actual-bar-key-panel-and-WK-first-responder",panel.visible&&panel.keyWindow&&wk);
  passed&=check(@"actual-bar-show-preserves-current-frontmost-process",NSWorkspace.sharedWorkspace.frontmostApplication.processIdentifier==probe.frontmost);
  double expectedX=NSMidX(probe.workArea)-340;
  passed&=check(@"actual-bar-cursor-screen-bottom-anchor-and-default-geometry",fabs(panel.frame.origin.x-expectedX)<1&&fabs((top-NSMaxY(panel.frame)+panel.frame.size.height)-probe.anchorBottom)<1&&panel.contentView.bounds.size.width==680&&panel.contentView.bounds.size.height==56);
 }else if(stage==2){
  double areaTop=top-NSMaxY(probe.workArea),h=fmin(560,fmax(40,probe.anchorBottom-areaTop-24)),w=fmin(720,fmax(360,probe.workArea.size.width-16));
  passed&=check(@"actual-bar-native-frame-grows-upward-and-clamps-work-area",fabs(panel.contentView.bounds.size.width-w)<1&&fabs(panel.contentView.bounds.size.height-h)<1&&fabs((top-NSMaxY(panel.frame)+panel.frame.size.height)-probe.anchorBottom)<1);
  passed&=check(@"actual-bar-expanded-radius-and-HUD-material-updated",effect.material==NSVisualEffectMaterialHUDWindow&&effect.state==NSVisualEffectStateActive&&fabs(panel.contentView.layer.cornerRadius-18)<0.01);
 }else if(stage==3){passed&=check(@"actual-bar-native-minimum-size-and-explicit-glass-radius",panel.contentView.bounds.size.width==360&&panel.contentView.bounds.size.height==40&&fabs(panel.contentView.layer.cornerRadius-5)<0.01);
 }else if(stage==4){passed&=check(@"actual-bar-hide-updates-native-visibility",!panel.visible);
 }else if(stage==5){passed&=check(@"actual-bar-native-lease-borrow-after-document-replacement",panel.visible&&view.window==panel);
 }else return 0;
 return passed?1:0;
}}
int otto_bar_probe_tray_menu(void *rawMenu){@autoreleasepool{
 NSMenu *menu=(__bridge NSMenu*)rawMenu;if(!NSThread.isMainThread||![menu isKindOfClass:NSMenu.class]||menu.numberOfItems!=7)return 0;
 NSMenuItem *ask=[menu itemAtIndex:1];if(![ask.representedObject isEqual:@"tray-ask"]||!ask.target||!ask.action)return 0;return [NSApp sendAction:ask.action to:ask.target from:ask]?1:0;
}}
void otto_bar_probe_created(void *window,void *view){@autoreleasepool{probe.panel=(__bridge NSPanel*)window;probe.panelView=(__bridge WKWebView*)view;}}
void otto_bar_probe_start(void *window,void *view){@autoreleasepool{
 probe=[OttoBarCommandProbe new];probe.primary=(__bridge NSWindow*)window;probe.primaryView=(__bridge WKWebView*)view;
 [probe later:150 then:^{@autoreleasepool{[probe start];}}];
}}
