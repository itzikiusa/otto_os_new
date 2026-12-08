//go:build darwin && cgo && otto_native_tray_probe
#import <Cocoa/Cocoa.h>
#import <WebKit/WebKit.h>
#import <stdio.h>
extern void ottoTrayProbeReport(char*,int);
extern int ottoTrayProbeObserve(int);
extern int ottoTrayProbeAction(int);
extern int ottoTrayProbeClosed(void);
extern int ottoTrayProbeUnavailableMenus(void);
static BOOL check(NSString *name,BOOL passed){ottoTrayProbeReport((char*)name.UTF8String,passed);return passed;}

@interface OttoTrayCommandProbe:NSObject
@property(strong)NSWindow *primary;
@property(strong)WKWebView *primaryView;
// Weak observations are solely fixture destruction oracles. Production never
// retains borrowed pointers or accepts them from JavaScript.
@property(weak)NSPanel *panel;
@property(weak)WKWebView *panelView;
@property(weak)NSStatusItem *item;
@property(weak)NSMenu *menu;
@property NSInteger statusWindowNumber;
@property NSPoint statusPoint;
@property pid_t frontmostBefore;
@property NSUInteger attempts;
@property BOOL finished;
-(void)start;
@end
static OttoTrayCommandProbe *probe;
@implementation OttoTrayCommandProbe
-(void)later:(NSUInteger)milliseconds then:(void(^)(void))block{@autoreleasepool{dispatch_after(dispatch_time(DISPATCH_TIME_NOW,(int64_t)milliseconds*NSEC_PER_MSEC),dispatch_get_main_queue(),^{@autoreleasepool{block();}});}}
-(void)finish{@autoreleasepool{if(self.finished)return;self.finished=YES;ottoTrayProbeReport("complete",1);}}
-(void)expect:(NSString*)script view:(WKWebView*)view name:(NSString*)name then:(void(^)(void))next{@autoreleasepool{
 if(!view){check(name,NO);[self finish];return;}
 [view evaluateJavaScript:script completionHandler:^(id value,NSError *error){@autoreleasepool{
  if(!error&&[value boolValue]){check(name,YES);self.attempts=0;next();return;}
  if(++self.attempts>100){fprintf(stderr,"tray assertion %s: %s\n",name.UTF8String,error.localizedDescription.UTF8String?:"condition false");fflush(stderr);check(name,NO);[self finish];return;}
  [self later:100 then:^{@autoreleasepool{[self expect:script view:view name:name then:next];}}];
 }}];
}}
-(void)run:(NSString*)script view:(WKWebView*)view then:(void(^)(void))next{@autoreleasepool{
 [view evaluateJavaScript:script completionHandler:^(id value,NSError *error){@autoreleasepool{
  if(error){fprintf(stderr,"tray JS driver: %s\n",error.localizedDescription.UTF8String);fflush(stderr);check(@"tray-native-driver-script",NO);[self finish];return;}next();
 }}];
}}
-(void)start{@autoreleasepool{
 [self expect:@"window.trayFirstBridge===true&&window.trayNativeContext?.label==='main'" view:self.primaryView name:@"tray-main-real-first-script-native-context" then:^{@autoreleasepool{
  [self expect:@"window.trayFirstBridge===true&&window.trayNativeContext?.label==='otto-tray'&&window.trayShownCount===0" view:self.panelView name:@"tray-panel-real-first-script-native-context" then:^{@autoreleasepool{
   if(!ottoTrayProbeObserve(0)){[self finish];return;}
   [self run:@"window.status1=false;(async()=>{const info=await __OTTO_NATIVE__.invoke('tray_info');if(info.has_tray!==true)throw Error('actual status item absent');await __OTTO_NATIVE__.invoke('tray_set_status',{running:2,needsYou:0});window.status1=true;})().catch(e=>window.trayError=String(e));void 0" view:self.primaryView then:^{@autoreleasepool{
    [self expect:@"window.status1===true&&!window.trayError" view:self.primaryView name:@"real-native-tray-info-and-running-status-commands" then:^{@autoreleasepool{
     if(!ottoTrayProbeObserve(1)){[self finish];return;}[self needsYou];
    }}];
   }}];
  }}];
 }}];
}}
-(void)needsYou{@autoreleasepool{
 [self run:@"window.status2=false;__OTTO_NATIVE__.invoke('tray_set_status',{running:2,needsYou:1}).then(()=>window.status2=true).catch(e=>window.trayError=String(e));void 0" view:self.panelView then:^{@autoreleasepool{
  [self expect:@"window.status2===true&&!window.trayError" view:self.panelView name:@"real-tray-page-status-update-over-native-bridge" then:^{@autoreleasepool{
   if(!ottoTrayProbeObserve(2)){[self finish];return;}
   check(@"tray-assistant-and-supervisor-dependencies-remain-explicitly-unavailable",ottoTrayProbeAction(5)!=0);
   if(!ottoTrayProbeObserve(10)){[self finish];return;}
   [self waitNativeMenu];
  }}];
 }}];
}}
-(void)waitNativeMenu{@autoreleasepool{
 if(ottoTrayProbeUnavailableMenus()>=2){check(@"actual-native-menu-actions-dispatch-without-fake-provider-success",YES);[self show];return;}
 if(++self.attempts>100){check(@"actual-native-menu-actions-dispatch-without-fake-provider-success",NO);[self finish];return;}
 [self later:100 then:^{@autoreleasepool{[self waitNativeMenu];}}];
}}
-(void)show{@autoreleasepool{
 self.attempts=0;self.frontmostBefore=NSWorkspace.sharedWorkspace.frontmostApplication.processIdentifier;
 if(!check(@"actual-tray-service-show",ottoTrayProbeAction(0)!=0)){[self finish];return;}
 [self expect:@"window.trayShownCount===1&&document.hasFocus()" view:self.panelView name:@"actual-tray-shown-event-and-dom-focus" then:^{@autoreleasepool{
  if(!ottoTrayProbeObserve(3)){[self finish];return;}
  [self expect:@"window.trayShownCount===0" view:self.primaryView name:@"tray-shown-event-targets-only-native-panel-lease" then:^{@autoreleasepool{[self hideCommand];}}];
 }}];
}}
-(void)hideCommand{@autoreleasepool{
 [self run:@"window.hiddenByCommand=false;__OTTO_NATIVE__.invoke('tray_popover_hide').then(()=>window.hiddenByCommand=true).catch(e=>window.trayError=String(e));void 0" view:self.panelView then:^{@autoreleasepool{
  [self expect:@"window.hiddenByCommand===true&&!window.trayError" view:self.panelView name:@"real-native-tray-popover-hide-command" then:^{@autoreleasepool{
   if(!ottoTrayProbeObserve(4)){[self finish];return;}
   [self later:350 then:^{@autoreleasepool{[self blurGuard];}}];
  }}];
 }}];
}}
-(void)blurGuard{@autoreleasepool{
 if(!check(@"actual-tray-second-show",ottoTrayProbeAction(0)!=0)){[self finish];return;}
 [self expect:@"window.trayShownCount===2" view:self.panelView name:@"actual-tray-second-targeted-shown-event" then:^{@autoreleasepool{
  check(@"actual-tray-blur-dispatch",ottoTrayProbeAction(2)!=0);
  check(@"actual-tray-blur-hide-is-deferred-outside-event-stack",self.panel.visible);
  [self later:30 then:^{@autoreleasepool{
   check(@"actual-tray-blur-next-turn-hide",!self.panel.visible);
   check(@"actual-tray-immediate-guarded-toggle",ottoTrayProbeAction(3)!=0&&!self.panel.visible);
   [self later:350 then:^{@autoreleasepool{
    check(@"actual-tray-toggle-after-guard",ottoTrayProbeAction(3)!=0);
    [self expect:@"window.trayShownCount===3&&document.hasFocus()" view:self.panelView name:@"actual-tray-reopened-after-source-guard" then:^{@autoreleasepool{[self close];}}];
   }}];
  }}];
 }}];
}}
-(void)close{@autoreleasepool{
 check(@"actual-tray-backend-close",ottoTrayProbeAction(4)!=0);
 [self later:150 then:^{@autoreleasepool{
  check(@"closed-tray-owner-rejects-borrowed-observation-and-detaches-lease",ottoTrayProbeClosed()!=0);
  check(@"actual-tray-status-menu-panel-and-webview-released",!self.item&&!self.menu&&!self.panel&&!self.panelView);
  [self expect:@"window.trayNativeContext?.label==='main'&&typeof window.__OTTO_NATIVE__==='object'" view:self.primaryView name:@"primary-native-assets-bridge-survive-tray-cleanup" then:^{@autoreleasepool{[self finish];}}];
 }}];
}}
@end

static NSBitmapImageRep *bitmapFor(NSImage *image){for(NSImageRep *rep in image.representations)if([rep isKindOfClass:NSBitmapImageRep.class])return (NSBitmapImageRep*)rep;return nil;}
static BOOL imageMatches(NSStatusItem *item,BOOL needsYou,BOOL dot){
 NSImage *image=item.button.image;NSBitmapImageRep *bitmap=bitmapFor(image);
 if(!image||!bitmap||bitmap.pixelsWide!=36||bitmap.pixelsHigh!=36||bitmap.bitsPerPixel!=32||image.size.width!=18||image.size.height!=18||image.template==needsYou)return NO;
 unsigned char *pixels=bitmap.bitmapData;if(!pixels)return NO;
 NSInteger stride=bitmap.bytesPerRow,center=19*stride+16*4,dotIndex=6*stride+30*4;
 if(pixels[center+3]!=255||pixels[34*stride+4+3]!=0||pixels[dotIndex+3]!=(dot?255:0))return NO;
 if(needsYou)return pixels[center]==0xf5&&pixels[center+1]==0xa6&&pixels[center+2]==0x23;
 return pixels[center]==0&&pixels[center+1]==0&&pixels[center+2]==0;
}
int otto_tray_probe_observe(int stage,void *rawItem,void *rawMenu,void *rawWindow,void *rawView){@autoreleasepool{
 NSStatusItem *item=(__bridge NSStatusItem*)rawItem;NSMenu *menu=(__bridge NSMenu*)rawMenu;NSPanel *panel=(__bridge NSPanel*)rawWindow;WKWebView *view=(__bridge WKWebView*)rawView;
 if(!NSThread.isMainThread||![item isKindOfClass:NSStatusItem.class]||![menu isKindOfClass:NSMenu.class]||![panel isKindOfClass:NSPanel.class]||![view isKindOfClass:WKWebView.class]||view.window!=panel)return 0;
 BOOL passed=YES;
 if(stage==0){
  probe.item=item;probe.menu=menu;
  passed&=check(@"actual-status-item-image-idle-template-and-18pt-raster",imageMatches(item,NO,NO)&&[item.button.toolTip isEqual:@"Otto"]);
  NSArray *titles=@[@"Open Otto",@"Ask Otto…",@"",@"Settings…",@"Restart Daemon",@"",@"Quit Otto"];
  NSArray *ids=@[@"tray-open",@"tray-ask",@"",@"tray-settings",@"tray-restart-daemon",@"",@"quit"];
  BOOL exact=menu.numberOfItems==7;
  if(exact)for(NSUInteger i=0;i<7;i++){NSMenuItem *entry=[menu itemAtIndex:i];if(i==2||i==5){if(!entry.separatorItem)exact=NO;}else if(![entry.title isEqual:titles[i]]||![entry.representedObject isEqual:ids[i]]||!entry.target||entry.action==NULL)exact=NO;}
  passed&=check(@"actual-status-menu-seven-source-entries-and-five-action-ids",exact);
  passed&=check(@"actual-tray-panel-hidden-nonactivating-native-configuration",!panel.visible&&(panel.styleMask&NSWindowStyleMaskNonactivatingPanel)&&panel.canBecomeKeyWindow&&!panel.canBecomeMainWindow&&panel.level==NSStatusWindowLevel&&llround(panel.contentView.bounds.size.width)==360&&llround(panel.contentView.bounds.size.height)==520);
  passed&=check(@"actual-tray-controller-is-distinct-with-shared-local-credential-store",view.configuration.userContentController!=probe.primaryView.configuration.userContentController&&view.configuration.websiteDataStore==probe.primaryView.configuration.websiteDataStore);
 }else if(stage==1){
  passed&=check(@"actual-running-status-template-dot-and-exact-tooltip",imageMatches(item,NO,YES)&&[item.button.toolTip isEqual:@"Otto — 2 running"]);
 }else if(stage==2){
  passed&=check(@"actual-needs-you-status-amber-nontemplate-and-exact-tooltip",imageMatches(item,YES,YES)&&[item.button.toolTip isEqual:@"Otto — 1 needs you · 2 running"]);
 }else if(stage==3){
  NSResponder *responder=panel.firstResponder;
  BOOL wkResponder=responder==view||([responder isKindOfClass:NSView.class]&&[(NSView*)responder isDescendantOf:view]);
  passed&=check(@"actual-tray-panel-key-and-wk-first-responder",panel.visible&&panel.keyWindow&&wkResponder);
  passed&=check(@"actual-tray-show-preserves-current-frontmost-process",NSWorkspace.sharedWorkspace.frontmostApplication.processIdentifier==probe.frontmostBefore);
  NSRect icon=[item.button.window convertRectToScreen:[item.button convertRect:item.button.bounds toView:nil]];NSScreen *screen=item.button.window.screen;
  double top=NSScreen.screens.count?NSMaxY(NSScreen.screens.firstObject.frame):0;
  double sx=screen.frame.origin.x,sy=top-NSMaxY(screen.frame),sw=screen.frame.size.width,sh=screen.frame.size.height;
  double ix=icon.origin.x,iy=top-NSMaxY(icon),x=fmax(fmin(ix+icon.size.width/2-180,sx+sw-360-8),sx+8),y=fmax(fmin(iy+icon.size.height+6,sy+sh-520-8),sy);
  passed&=check(@"actual-tray-panel-centers-under-icon-and-clamps-to-icon-screen",screen&&fabs(panel.frame.origin.x-x)<1.1&&fabs((top-NSMaxY(panel.frame))-y)<1.1);
 }else if(stage==4){passed&=check(@"actual-tray-native-hide-is-visible-state",!panel.visible);
 }else if(stage==10){
  // Dispatch actual native menu targets; real absent providers return unavailable.
  // No source service is replaced with a successful recording implementation.
  for(NSNumber *index in @[@1,@4]){NSMenuItem *entry=[menu itemAtIndex:index.integerValue];passed&=[NSApp sendAction:entry.action to:entry.target from:entry];}
 }else return 0;
 return passed?1:0;
}}
void otto_tray_probe_created(void *window,void *view){@autoreleasepool{probe.panel=(__bridge NSPanel*)window;probe.panelView=(__bridge WKWebView*)view;}}
void otto_tray_probe_start(void *window,void *view){@autoreleasepool{
 probe=[OttoTrayCommandProbe new];probe.primary=(__bridge NSWindow*)window;probe.primaryView=(__bridge WKWebView*)view;
 [probe later:150 then:^{@autoreleasepool{[probe start];}}];
}}
