//go:build darwin && cgo && otto_hostops_composition_probe

#import <Cocoa/Cocoa.h>
#import <WebKit/WebKit.h>
#include <stdint.h>
extern void ottoCompositionReport(char *,int);
extern int ottoCompositionAttach(int,void *,void *);
extern int ottoCompositionBindPanes(int,void *,void *);
extern void ottoCompositionQueue(int,int);
extern int ottoCompositionResult(int,int);
static void report(const char *n,BOOL ok){ottoCompositionReport((char *)n,ok?1:0);}
// Fixture-only typed access to native proxy revocation state. No KVC, handles,
// user windows, page-supplied IDs or production window searches are involved.
@protocol OttoFixturePaneLayer <NSObject>
-(uintptr_t)owner;
-(BOOL)destroying;
@end
@interface OttoCompositionFixture:NSObject<WKURLSchemeHandler,NSWindowDelegate>
@property(nonatomic,strong)NSWindow *window;
@property(nonatomic,strong)WKWebView *view;
@property(nonatomic,strong)WKWebView *child;
@property(nonatomic,strong)NSWindow *side;
@property(nonatomic,weak)id lower;
@property(nonatomic,copy)NSString *client;
@property(nonatomic)NSInteger stage;
@property(nonatomic)NSInteger phase;
@property(nonatomic)NSInteger waiting;
@property(nonatomic)NSInteger nextPhase;
@property(nonatomic)NSUInteger resizeCount;
@property(nonatomic)NSUInteger shouldCloseCount;
@property(nonatomic)NSUInteger beforeClose;
@property(nonatomic)BOOL closed;
@property(nonatomic)BOOL finished;
-(void)create;
-(void)poll;
-(void)finish;
@end
static OttoCompositionFixture *fixture;
@implementation OttoCompositionFixture
-(void)webView:(WKWebView *)view startURLSchemeTask:(id<WKURLSchemeTask>)task{
 NSString *body=nil,*type=nil;
 if([task.request.URL.host isEqual:@"app"]){if([task.request.URL.path isEqual:@"/index.html"]){body=@"<!doctype html><html><head><script src='otto://app/client.js'></script></head><body>Isolated composition assertions</body></html>";type=@"text/html";}if([task.request.URL.path isEqual:@"/client.js"]){body=self.client;type=@"application/javascript";}}
 if(!body){[task didFailWithError:[NSError errorWithDomain:@"CompositionFixture" code:1 userInfo:nil]];return;}
 NSData *data=[body dataUsingEncoding:NSUTF8StringEncoding];[task didReceiveResponse:[[NSURLResponse alloc]initWithURL:task.request.URL MIMEType:type expectedContentLength:data.length textEncodingName:@"utf-8"]];[task didReceiveData:data];[task didFinish];
}
-(void)webView:(WKWebView *)view stopURLSchemeTask:(id<WKURLSchemeTask>)task{}
-(void)windowDidResize:(NSNotification *)notification{self.resizeCount++;}
-(BOOL)windowShouldClose:(NSWindow *)sender{self.shouldCloseCount++;return YES;}
-(void)windowWillClose:(NSNotification *)notification{self.closed=YES;}
-(void)create{
 self.phase=0;self.closed=NO;self.resizeCount=0;self.shouldCloseCount=0;self.lower=nil;
 self.window=[[NSWindow alloc]initWithContentRect:NSMakeRect(90,90,600,400) styleMask:NSWindowStyleMaskTitled|NSWindowStyleMaskClosable|NSWindowStyleMaskResizable backing:NSBackingStoreBuffered defer:NO];self.window.releasedWhenClosed=NO;self.window.delegate=self;
 WKWebViewConfiguration *config=[WKWebViewConfiguration new];config.websiteDataStore=WKWebsiteDataStore.nonPersistentDataStore;[config setURLSchemeHandler:self forURLScheme:@"otto"];
 self.view=[[WKWebView alloc]initWithFrame:self.window.contentView.bounds configuration:config];[self.window.contentView addSubview:self.view];
 if(!ottoCompositionAttach((int)self.stage,(__bridge void *)self.window,(__bridge void *)self.view)){report("composition-native-attach",NO);[self finish];return;}
 [self.window orderFront:nil];[self.view loadRequest:[NSURLRequest requestWithURL:[NSURL URLWithString:@"otto://app/index.html"]]];[self later];
}
-(void)later{__weak OttoCompositionFixture *weakSelf=self;dispatch_after(dispatch_time(DISPATCH_TIME_NOW,20*NSEC_PER_MSEC),dispatch_get_main_queue(),^{OttoCompositionFixture *owner=weakSelf;if(owner&&!owner.finished)[owner poll];});}
-(void)queue:(int)operation next:(NSInteger)phase{self.waiting=operation;self.nextPhase=phase;self.phase=-1;ottoCompositionQueue((int)self.stage,operation);[self later];}
-(BOOL)bindPanes{BOOL ok=ottoCompositionBindPanes((int)self.stage,(__bridge void *)self.window,(__bridge void *)self.view)!=0;report("actual-composition-pane-backend-bound",ok);return ok;}
-(void)forwardResize:(const char *)name{
 NSUInteger before=self.resizeCount;id delegate=self.window.delegate;
 if([delegate respondsToSelector:@selector(windowDidResize:)])[delegate windowDidResize:[NSNotification notificationWithName:NSWindowDidResizeNotification object:self.window]];
 report(name,self.resizeCount==before+1);
}
-(void)next{
 self.window.delegate=nil;[self.view stopLoading];[self.child stopLoading];[self.child removeFromSuperview];[self.view removeFromSuperview];[self.side close];[self.window close];self.child=nil;self.side=nil;self.view=nil;self.window=nil;
 self.stage++;if(self.stage>2){[self finish];return;}[self create];
}
-(void)poll{
 if(self.finished)return;
 if(self.phase==-1){int result=ottoCompositionResult((int)self.stage,(int)self.waiting);if(!result){[self later];return;}if(result<0){report("composition-native-operation",NO);[self finish];return;}self.phase=self.nextPhase;}
 if(self.phase==0){[self.view evaluateJavaScript:@"window.hostopsFixture?.ready===true" completionHandler:^(id value,NSError *error){if(self.finished)return;if(error||![value boolValue]){[self later];return;}
   if(self.stage==0){if(![self bindPanes]){[self finish];return;}self.lower=self.window.delegate;[self queue:1 next:1];}
   else if(self.stage==1){[self queue:1 next:10];}
   else{if(![self bindPanes]){[self finish];return;}[self queue:4 next:20];}
  }];return;}
 if(self.stage==0){
  if(self.phase==1){[self queue:2 next:2];return;}
  if(self.phase==2){
   id<OttoFixturePaneLayer> lower=(id<OttoFixturePaneLayer>)self.lower;
   report("lower-pane-proxy-retained-and-revoked-before-owner-release",lower&&[lower respondsToSelector:@selector(owner)]&&[lower owner]==0&&[lower destroying]);
   [self forwardResize:"pane-under-hostops-close-preserves-original-resize-forwarding"];
   [self.window performClose:nil];report("upper-hostops-guard-still-defers-after-pane-backend-close",!self.closed);self.phase=3;[self later];return;
  }
  if(self.phase==3){[self.view evaluateJavaScript:@"window.hostopsFixture?.requests===1&&window.hostopsFixture?.decisions===1" completionHandler:^(id value,NSError *error){if(self.finished)return;if(error||![value boolValue]){[self later];return;}[self queue:3 next:4];}];return;}
  if(self.phase==4){report("pane-under-hostops-cleanup-restores-exact-original-delegate",self.window.delegate==self);NSUInteger before=self.shouldCloseCount;[self.window performClose:nil];report("pane-under-hostops-cleanup-preserves-original-close-forwarding",self.shouldCloseCount==before+1&&self.closed);[self next];return;}
 }
 if(self.stage==1){
  if(self.phase==10){self.lower=self.window.delegate;if(![self bindPanes]){[self finish];return;}[self queue:3 next:11];return;}
  if(self.phase==11){[self forwardResize:"hostops-under-pane-disable-preserves-original-resize-forwarding"];[self queue:2 next:12];return;}
  if(self.phase==12){report("hostops-under-pane-cleanup-restores-exact-original-delegate",self.window.delegate==self);NSUInteger before=self.shouldCloseCount;[self.window performClose:nil];report("hostops-under-pane-cleanup-preserves-original-close-forwarding",self.shouldCloseCount==before+1&&self.closed);[self next];return;}
 }
 if(self.stage==2){
  if(self.phase==20){for(NSView *view in self.window.contentView.subviews)if(view!=self.view&&[view isKindOfClass:WKWebView.class]){self.child=(WKWebView *)view;break;}if(!self.child){report("quit-fixture-real-pane-created",NO);[self finish];return;}[self queue:5 next:21];return;}
  if(self.phase==21){self.side=self.child.window;report("quit-fixture-child-actually-detached",self.side&&self.side!=self.window);[self queue:6 next:22];return;}
  if(self.phase==22){[self.side performClose:nil];report("quitting-close-does-not-return-native-child",!self.side.visible&&self.child.window!=self.window);[self queue:7 next:23];return;}
  if(self.phase==23){report("quitting-close-preserves-detached-state-and-original-frame",YES);[self queue:2 next:24];return;}
  if(self.phase==24){report("quitting-backend-cleanup-restores-original-delegate",self.window.delegate==self);[self next];return;}
 }
}
-(void)finish{if(self.finished)return;self.finished=YES;self.window.delegate=nil;[self.window close];[self.view stopLoading];[self.view removeFromSuperview];self.window=nil;self.view=nil;report("complete",YES);fixture=nil;}
@end
void otto_composition_start(const char *client){fixture=[OttoCompositionFixture new];fixture.client=[NSString stringWithUTF8String:client];OttoCompositionFixture *owner=fixture;dispatch_async(dispatch_get_main_queue(),^{[owner create];});__weak OttoCompositionFixture *weakSelf=owner;dispatch_after(dispatch_time(DISPATCH_TIME_NOW,50*NSEC_PER_SEC),dispatch_get_main_queue(),^{OttoCompositionFixture *current=weakSelf;if(current&&!current.finished){report("composition-native-watchdog",NO);[current finish];}});}
