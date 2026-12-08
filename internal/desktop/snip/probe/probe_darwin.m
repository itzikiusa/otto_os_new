//go:build darwin && cgo && otto_native_snip_probe
#import <Cocoa/Cocoa.h>
#import <WebKit/WebKit.h>
#include <stdio.h>
#include <stdlib.h>
extern void ottoSnipProbeReport(char*,int);
extern char *ottoSnipProbeSnapshot(void);
extern int ottoSnipProbeAction(int);
static BOOL check(NSString *name,BOOL passed){ottoSnipProbeReport((char*)name.UTF8String,passed);return passed;}
static NSDictionary *snapshot(void){char *raw=ottoSnipProbeSnapshot();NSData *data=[[NSString stringWithUTF8String:raw]dataUsingEncoding:NSUTF8StringEncoding];free(raw);return [NSJSONSerialization JSONObjectWithData:data options:0 error:nil];}
// Independent physical-pixel oracle for the source clamp/fit algorithm.
static NSDictionary *snipFrame(NSDictionary *base){
 long long x=[base[@"x"]longLongValue]+48,y=[base[@"y"]longLongValue]+48,w=MIN([base[@"w"]longLongValue],1160),h=MIN([base[@"h"]longLongValue],820);
 NSMutableArray *monitors=[NSMutableArray array];double top=NSScreen.screens.count?NSMaxY(NSScreen.screens[0].frame):0;
 for(NSScreen *screen in NSScreen.screens){NSRect r=screen.frame;double scale=screen.backingScaleFactor;[monitors addObject:@[@(llround(r.origin.x*scale)),@(llround((top-NSMaxY(r))*scale)),@(llround(r.size.width*scale)),@(llround(r.size.height*scale))]];}
 BOOL visible=NO;for(NSArray *m in monitors){long long mx=[m[0]longLongValue],my=[m[1]longLongValue],mw=[m[2]longLongValue],mh=[m[3]longLongValue];if(x+w>mx+40&&x<mx+mw-40&&y>=my-20&&y<my+mh-40)visible=YES;}
 if(!visible&&monitors.count){NSArray *m=monitors[0];x=[m[0]longLongValue]+MAX(0,[m[2]longLongValue]-w)/2;y=[m[1]longLongValue]+MAX(0,[m[3]longLongValue]-h)/2;}
 NSArray *chosen=nil;long long score=-1;for(NSArray *m in monitors){long long mx=[m[0]longLongValue],my=[m[1]longLongValue],mw=[m[2]longLongValue],mh=[m[3]longLongValue];long long overlap=MAX(0,MIN(x+w,mx+mw)-MAX(x,mx))*MAX(0,MIN(y+h,my+mh)-MAX(y,my));if(overlap>=score){chosen=m;score=overlap;}}
 if(chosen){long long mx=[chosen[0]longLongValue],my=[chosen[1]longLongValue],mw=[chosen[2]longLongValue],mh=[chosen[3]longLongValue];w=MIN(w,mw);h=MIN(h,mh);x=MAX(mx,MIN(x,mx+mw-w));y=MAX(my,MIN(y,my+mh-h));}
 return @{@"label":@"w2",@"x":@(x),@"y":@(y),@"w":@(w),@"h":@(h),@"fullscreen":@NO};
}
@interface OttoSnipWeak:NSObject
@property(weak) NSWindow *window;
@property(weak) WKWebView *view;
@end
@implementation OttoSnipWeak @end
@interface OttoSnipProbe:NSObject
@property(strong) NSWindow *primary;
@property(strong) WKWebView *primaryView;
@property(strong) NSMutableDictionary<NSString*,OttoSnipWeak*> *objects;
@property(strong) NSDictionary *original;
@property NSUInteger attempts;
@property BOOL finished;
-(void)start;
@end
static OttoSnipProbe *probe;
@implementation OttoSnipProbe
-(void)later:(void(^)(void))next{dispatch_after(dispatch_time(DISPATCH_TIME_NOW,100*NSEC_PER_MSEC),dispatch_get_main_queue(),^{@autoreleasepool{next();}});}
-(void)finish{if(self.finished)return;self.finished=YES;ottoSnipProbeReport("complete",1);}
-(void)run:(NSString*)script then:(void(^)(void))next{
 [self.primaryView evaluateJavaScript:script completionHandler:^(id value,NSError *error){@autoreleasepool{if(error){fprintf(stderr,"snip driver: %s\n",error.localizedDescription.UTF8String);check(@"snip-native-script-driver",NO);[self finish];return;}next();}}];
}
-(void)expect:(NSString*)script view:(WKWebView*)view name:(NSString*)name then:(void(^)(void))next{
 if(!view){check(name,NO);[self finish];return;}
 [view evaluateJavaScript:script completionHandler:^(id value,NSError *error){@autoreleasepool{
  if(!error&&[value boolValue]){check(name,YES);self.attempts=0;next();return;}
  if(++self.attempts>100){fprintf(stderr,"snip assertion %s: %s URL=%s\n",name.UTF8String,error.localizedDescription.UTF8String?:"condition false",view.URL.absoluteString.UTF8String?:"nil");[self.primaryView evaluateJavaScript:@"JSON.stringify({done:window.snipDone,error:window.snipError})" completionHandler:^(id diagnostic,NSError *ignored){@autoreleasepool{fprintf(stderr,"snip client %s\n",[diagnostic description].UTF8String?:"nil");check(name,NO);[self finish];}}];return;}
  [self later:^{[self expect:script view:view name:name then:next];}];
 }}];
}
-(void)start{
 [self expect:@"window.snipFirstBridge===true&&window.snipContext?.label==='main'" view:self.primaryView name:@"snip-primary-first-script-context" then:^{
  self.original=snapshot();
  [self run:@"window.invalidDone=false;__OTTO_NATIVE__.invoke('open_snip_window',{snipId:'../bad'}).then(()=>window.invalidDone=false).catch(e=>window.invalidDone=String(e).includes('invalid snip id'));localStorage.setItem('owned-snip-fixture','shared-owned-credential-store');void 0" then:^{
   [self expect:@"window.invalidDone===true" view:self.primaryView name:@"snip-invalid-id-rejects-real-bridge-before-effects" then:^{
    NSDictionary *state=snapshot();check(@"snip-invalid-id-does-not-consume-registry-label",[state[@"Registry"][@"next_id"]intValue]==2&&[state[@"Live"]count]==1&&self.objects.count==0);
    [self open:@"0123456789ABCDEF" then:^{[self first];}];
   }];
  }];
 }];
}
-(void)open:(NSString*)identifier then:(void(^)(void))next{
 NSString *script=[NSString stringWithFormat:@"window.snipDone=false;window.snipError=null;__OTTO_NATIVE__.invoke('open_snip_window',{snipId:'%@'}).then(()=>window.snipDone=true).catch(e=>{window.snipError=String(e);window.snipDone='failed'});void 0",identifier];
 [self run:script then:^{
  [self expect:@"window.snipDone===true||window.snipDone==='failed'" view:self.primaryView name:@"snip-real-command-settled" then:^{
   [self.primaryView evaluateJavaScript:@"window.snipDone===true" completionHandler:^(id value,NSError *error){@autoreleasepool{
    if(!check(@"snip-real-command-created-native-editor",!error&&[value boolValue])){[self.primaryView evaluateJavaScript:@"window.snipError" completionHandler:^(id failure,NSError *ignored){@autoreleasepool{fprintf(stderr,"actual open_snip_window error: %s\n",[failure description].UTF8String?:"nil");[self finish];}}];return;}next();
   }}];
  }];
 }];
}
-(void)first{
 NSWindow *window=self.objects[@"w2"].window;WKWebView *view=self.objects[@"w2"].view;
 if(!check(@"snip-created-real-distinct-window-and-webview",window&&view&&window!=self.primary&&view!=self.primaryView&&view.window==window)){[self finish];return;}
 check(@"snip-separate-controller-shared-local-credential-store",view.configuration.userContentController!=self.primaryView.configuration.userContentController&&view.configuration.websiteDataStore==self.primaryView.configuration.websiteDataStore);
 [self expect:@"window.snipFirstBridge===true&&window.snipContext?.label==='w2'&&window.snipContext?.owner===null&&window.snipFirstRoute==='snip/0123456789ABCDEF'&&window.snipSharedStore==='shared-owned-credential-store'" view:view name:@"snip-route-and-native-context-before-first-asset-script" then:^{
  check(@"snip-actual-native-editor-focused",self.objects[@"w2"].window.keyWindow&&NSApp.isActive);
  NSDictionary *state=snapshot();NSDictionary *saved=nil;for(NSDictionary *entry in state[@"Registry"][@"windows"]){if([entry[@"label"]isEqual:@"w2"])saved=entry;}
  NSDictionary *original=[self.original[@"Live"]firstObject];
  check(@"snip-source-shared-registry-cascade-caps",[saved isEqual:snipFrame(original)]&&[state[@"Registry"][@"next_id"]intValue]==3);
  [self ordinary];
 }];
}
-(void)ordinary{
 if(!check(@"snip-and-ordinary-window-share-real-wN-allocator",ottoSnipProbeAction(0)!=0&&self.objects[@"w3"].window!=nil)){[self finish];return;}
 [self expect:@"window.snipContext?.label==='w3'&&window.snipFirstRoute===undefined" view:self.objects[@"w3"].view name:@"ordinary-window-not-pre-routed-as-snip" then:^{
  [self open:@"0123456789ABCDEF" then:^{
   check(@"snip-repeated-id-creates-fresh-real-editor",self.objects[@"w4"].window&&self.objects[@"w4"].window!=self.objects[@"w2"].window&&self.objects[@"w4"].view!=self.objects[@"w2"].view&&[snapshot()[@"Registry"][@"next_id"]intValue]==5);
   [self expect:@"window.snipContext?.label==='w4'&&window.snipFirstRoute==='snip/0123456789ABCDEF'" view:self.objects[@"w4"].view name:@"second-snip-first-script-context-and-route" then:^{[self closeEditors];}];
  }];
 }];
}
-(void)closeEditors{
 check(@"snip-close-real-editor-windows",ottoSnipProbeAction(1)!=0&&ottoSnipProbeAction(2)!=0);
 [self waitClosed];
}
-(void)waitClosed{
 if(self.objects[@"w2"].window||self.objects[@"w2"].view||self.objects[@"w4"].window||self.objects[@"w4"].view){if(++self.attempts<100){[self later:^{[self waitClosed];}];return;}}
 check(@"snip-closed-native-editor-objects-released",!self.objects[@"w2"].window&&!self.objects[@"w2"].view&&!self.objects[@"w4"].window&&!self.objects[@"w4"].view);
 NSDictionary *state=snapshot();check(@"snip-native-close-revokes-host-targets-and-registry",[state[@"Targets"]isEqual:@[@"main",@"w3"]]&&[state[@"Registry"][@"windows"]count]==2);
 [self expect:@"window.snipContext?.label==='main'&&typeof __OTTO_NATIVE__==='object'&&document.body.textContent.includes('Native editor lifecycle')" view:self.primaryView name:@"snip-primary-bridge-and-assets-survive-editor-close" then:^{[self finish];}];
}
@end
void otto_snip_probe_created(const char *label,void *window,void *view){@autoreleasepool{
 if(!probe)return;OttoSnipWeak *objects=[OttoSnipWeak new];objects.window=(__bridge NSWindow*)window;objects.view=(__bridge WKWebView*)view;probe.objects[[NSString stringWithUTF8String:label]]=objects;
}}
void otto_snip_probe_start(void *window,void *view){@autoreleasepool{
 probe=[OttoSnipProbe new];probe.primary=(__bridge NSWindow*)window;probe.primaryView=(__bridge WKWebView*)view;probe.objects=[NSMutableDictionary dictionary];dispatch_async(dispatch_get_main_queue(),^{@autoreleasepool{[probe start];}});
}}
