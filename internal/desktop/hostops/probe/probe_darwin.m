//go:build darwin && cgo && otto_hostops_probe

#import <Cocoa/Cocoa.h>
#import <WebKit/WebKit.h>
#include <math.h>
extern void ottoHostopsProbeReport(char *,int);
extern int ottoHostopsProbeAttach(void *,void *);
extern int ottoHostopsProbeOperation(int);
static void report(const char *name,BOOL passed){ottoHostopsProbeReport((char *)name,passed?1:0);}

@interface OttoHostopsFixture:NSObject<WKURLSchemeHandler,WKNavigationDelegate,NSWindowDelegate>
@property(nonatomic,strong)NSWindow *window;
@property(nonatomic,strong)WKWebView *view;
@property(nonatomic,copy)NSString *client;
@property(nonatomic)NSInteger phase;
@property(nonatomic)BOOL finished;
@property(nonatomic)BOOL closed;
@property(nonatomic)BOOL initialZoomed;
@property(nonatomic)NSInteger lifecycleCloseRequests;
@property(nonatomic)BOOL vetoNextClose;
-(void)start;
-(void)poll;
-(void)finish;
@end
static OttoHostopsFixture *fixture;
@implementation OttoHostopsFixture
-(void)webView:(WKWebView *)view startURLSchemeTask:(id<WKURLSchemeTask>)task{
 NSString *body=nil,*type=nil;
 if([task.request.URL.host isEqual:@"app"]){
  if([task.request.URL.path isEqual:@"/index.html"]){body=@"<!doctype html><html><head><script src='otto://app/client.js'></script></head><body>Owned native hostops fixture</body></html>";type=@"text/html";}
  if([task.request.URL.path isEqual:@"/client.js"]){body=self.client;type=@"application/javascript";}
 }
 if(!body){[task didFailWithError:[NSError errorWithDomain:@"HostopsFixture" code:1 userInfo:nil]];return;}
 NSData *data=[body dataUsingEncoding:NSUTF8StringEncoding];
 [task didReceiveResponse:[[NSURLResponse alloc]initWithURL:task.request.URL MIMEType:type expectedContentLength:data.length textEncodingName:@"utf-8"]];[task didReceiveData:data];[task didFinish];
}
-(void)webView:(WKWebView *)view stopURLSchemeTask:(id<WKURLSchemeTask>)task{}
-(BOOL)windowShouldClose:(NSWindow *)window{
 self.lifecycleCloseRequests++;
 if(self.vetoNextClose){self.vetoNextClose=NO;return NO;}
 return YES;
}
-(void)windowWillClose:(NSNotification *)notification{self.closed=YES;}
-(void)start{
 self.window=[[NSWindow alloc]initWithContentRect:NSMakeRect(80,80,520,350) styleMask:NSWindowStyleMaskTitled|NSWindowStyleMaskClosable|NSWindowStyleMaskResizable|NSWindowStyleMaskMiniaturizable backing:NSBackingStoreBuffered defer:NO];
 self.window.releasedWhenClosed=NO;self.window.delegate=self;self.window.title=@"Otto hostops isolated assertion window";
 WKWebViewConfiguration *config=[WKWebViewConfiguration new];config.websiteDataStore=WKWebsiteDataStore.nonPersistentDataStore;[config setURLSchemeHandler:self forURLScheme:@"otto"];
 self.view=[[WKWebView alloc]initWithFrame:self.window.contentView.bounds configuration:config];self.view.autoresizingMask=NSViewWidthSizable|NSViewHeightSizable;self.view.navigationDelegate=self;[self.window.contentView addSubview:self.view];
 if(!ottoHostopsProbeAttach((__bridge void *)self.window,(__bridge void *)self.view)){report("fixture-native-attach",NO);[self finish];return;}
 [self.window orderFront:nil];self.initialZoomed=self.window.zoomed;
 [self.view loadRequest:[NSURLRequest requestWithURL:[NSURL URLWithString:@"otto://app/index.html"]]];
 __weak OttoHostopsFixture *weakSelf=self;
 dispatch_after(dispatch_time(DISPATCH_TIME_NOW,30*NSEC_PER_SEC),dispatch_get_main_queue(),^{OttoHostopsFixture *owner=weakSelf;if(owner&&!owner.finished){report("native-hostops-assertion-watchdog",NO);[owner finish];}});
 [self poll];
}
-(void)later{__weak OttoHostopsFixture *weakSelf=self;dispatch_after(dispatch_time(DISPATCH_TIME_NOW,20*NSEC_PER_MSEC),dispatch_get_main_queue(),^{OttoHostopsFixture *owner=weakSelf;if(owner&&!owner.finished)[owner poll];});}
-(void)poll{
 if(self.finished)return;
 if(self.phase==0||self.phase==2){
  NSString *readyScript=self.phase==2?@"window.hostopsFixture?.ready===true&&window.hostopsFixture.replacement===true":@"window.hostopsFixture?.ready===true";
  [self.view evaluateJavaScript:readyScript completionHandler:^(id ready,NSError *error){
   if(self.finished)return;if(error||![ready boolValue]){[self later];return;}
   if(self.phase==0){
    report("actual-wkwebview-page-zoom",ottoHostopsProbeOperation(0)&&fabs(self.view.pageZoom-1.5)<0.0001);
    BOOL maximized=ottoHostopsProbeOperation(1)&&self.window.zoomed!=self.initialZoomed;
    report("actual-window-toggle-maximize",maximized);
    report("actual-window-toggle-maximize-restores",ottoHostopsProbeOperation(1)&&self.window.zoomed==self.initialZoomed);
    report("actual-native-close-delegate-installed",ottoHostopsProbeOperation(2)!=0);
    [self.window performClose:nil];
    report("native-user-close-synchronously-deferred",!self.closed);
    self.phase=1;[self later];return;
   }
   double before=self.view.pageZoom;
   report("stale-caller-zoom-rejected-without-native-effect",ottoHostopsProbeOperation(4)&&fabs(self.view.pageZoom-before)<0.0001);
   report("replacement-generation-native-zoom",ottoHostopsProbeOperation(0)&&fabs(self.view.pageZoom-1.5)<0.0001);
   report("replacement-generation-close-guard",ottoHostopsProbeOperation(2)!=0);
   [self.view evaluateJavaScript:@"window.hostopsFixture.allow=true;window.hostopsFixture.holdDecision=true;true" completionHandler:^(id value,NSError *error){
    if(error){report("fixture-allow-script",NO);[self finish];return;}
    report("programmatic-window-close-request-submitted",ottoHostopsProbeOperation(3)!=0);
    report("programmatic-window-close-synchronously-deferred",!self.closed);self.phase=3;[self later];
   }];
  }];return;
 }
 if(self.phase==1){
  [self.view evaluateJavaScript:@"window.hostopsFixture?.requests===1&&window.hostopsFixture?.decisions===1" completionHandler:^(id prevented,NSError *error){
   if(self.finished)return;if(error||![prevented boolValue]){[self later];return;}
   report("actual-close-event-js-prevention-keeps-window",!self.closed);
   report("actual-unlisten-removes-delegate",ottoHostopsProbeOperation(5)&&self.window.delegate==self);
   self.phase=2;[self.view loadRequest:[NSURLRequest requestWithURL:[NSURL URLWithString:@"otto://app/index.html?replacement=1"]]];[self later];
  }];return;
 }
 if(self.phase==3){
  // The request must have reached JS while its async decision is still held.
  // This tests deferral without assuming anything about WebKit event latency.
  [self.view evaluateJavaScript:@"window.hostopsFixture?.requests===1&&window.hostopsFixture?.decisions===0&&typeof window.hostopsFixture?.releaseDecision==='function'" completionHandler:^(id pending,NSError *error){
   if(self.finished)return;
   if(self.closed){report("programmatic-window-close-while-js-decision-pending",NO);[self finish];return;}
   if(error||![pending boolValue]){[self later];return;}
   report("programmatic-window-close-while-js-decision-pending",!self.closed);
   self.phase=4;self.vetoNextClose=YES;
   [self.view evaluateJavaScript:@"window.hostopsFixture.releaseDecision();true" completionHandler:^(id value,NSError *error){if(error){report("fixture-release-decision-script",NO);[self finish];}}];
   [self later];
  }];return;
 }
 if(self.phase==4){
  if(self.closed){report("approved-close-preserves-underlying-lifecycle-veto",NO);[self finish];return;}
  if(self.lifecycleCloseRequests==0){[self later];return;}
  report("approved-close-reenters-underlying-lifecycle-once",self.lifecycleCloseRequests==1);
  report("approved-close-preserves-underlying-lifecycle-veto",!self.closed);
  self.phase=5;
  [self.view evaluateJavaScript:@"window.hostopsFixture.holdDecision=false;true" completionHandler:^(id value,NSError *error){
   if(error){report("fixture-unhold-decision-script",NO);[self finish];return;}
   report("programmatic-close-after-lifecycle-veto-submitted",ottoHostopsProbeOperation(3)!=0);
   [self later];
  }];return;
 }
 if(self.phase==5){
  if(!self.closed){[self later];return;}
  report("approved-retry-reenters-underlying-lifecycle",self.lifecycleCloseRequests==2);
  report("actual-close-event-js-acceptance-closes-owned-window",YES);[self finish];
 }
}
-(void)finish{
 if(self.finished)return;self.finished=YES;
 [self.view stopLoading];self.view.navigationDelegate=nil;
 // Only fixture-owned objects are cleaned up; existing app/user windows are untouched.
 self.window.delegate=nil;[self.window close];[self.view removeFromSuperview];
 self.view=nil;self.window=nil;report("complete",YES);fixture=nil;
}
@end
void otto_hostops_probe_start(const char *client){
 fixture=[OttoHostopsFixture new];fixture.client=[NSString stringWithUTF8String:client];OttoHostopsFixture *owner=fixture;
 dispatch_async(dispatch_get_main_queue(),^{[owner start];});
}
