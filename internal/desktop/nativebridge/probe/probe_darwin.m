//go:build darwin && cgo && otto_native_adapter_probe

#import <Cocoa/Cocoa.h>
#import <WebKit/WebKit.h>
#include <stdint.h>

extern void ottoAdapterProbeReport(char *name,int passed);
extern uint64_t ottoAdapterProbeAttach(void *window,void *view);
extern int ottoAdapterProbeEmit(void);
extern int ottoAdapterProbeRemoteRevoked(void);
extern int ottoAdapterProbeGeneration(void);
extern int ottoAdapterProbeDenials(void);
extern int ottoAdapterProbeClose(void);
extern int ottoAdapterProbeMoved(char *label);
extern int ottoAdapterProbeCaller(void *window,void *view,int mode);
int otto_adapter_probe_handles(void *window,void *view,void *expectedWindow,void *expectedView){return NSThread.isMainThread&&window==expectedWindow&&view==expectedView;}
static void report(const char *name,BOOL passed){ottoAdapterProbeReport((char *)name,passed?1:0);}

@interface OttoAdapterFixture : NSObject <WKURLSchemeHandler,WKNavigationDelegate>
@property(nonatomic,weak) NSWindow *primary;
@property(nonatomic,weak) WKWebView *primaryView;
@property(nonatomic,strong) NSArray<WKUserScript *> *originalScripts;
@property(nonatomic,strong) NSWindow *secondary;
@property(nonatomic,strong) WKWebView *local;
@property(nonatomic,strong) WKWebView *remote;
@property(nonatomic,copy) NSString *remoteURL;
@property(nonatomic,copy) NSString *clientJS;
@property(nonatomic) BOOL finished;
@property(nonatomic) NSInteger phase;
- (void)start;
- (void)poll;
- (void)finish;
@end
static OttoAdapterFixture *fixtureNative;

@implementation OttoAdapterFixture
- (void)webView:(WKWebView *)view startURLSchemeTask:(id<WKURLSchemeTask>)task{
 NSURL *url=task.request.URL;
 NSString *body=nil,*type=nil;
 if ([url.scheme isEqual:@"otto"]&&[url.host isEqual:@"app"]){
  if ([url.path isEqual:@"/index.html"]){body=@"<!doctype html><html><head><title>Native adapter secondary</title><script src='otto://app/client.js'></script></head><body>Native second view</body></html>";type=@"text/html";}
  if ([url.path isEqual:@"/client.js"]){body=self.clientJS;type=@"application/javascript";}
 }
 if(!body){[task didFailWithError:[NSError errorWithDomain:@"OttoAdapterFixture" code:1 userInfo:nil]];return;}
 NSData *data=[body dataUsingEncoding:NSUTF8StringEncoding];
 [task didReceiveResponse:[[NSURLResponse alloc]initWithURL:url MIMEType:type expectedContentLength:data.length textEncodingName:@"utf-8"]];
 [task didReceiveData:data];[task didFinish];
}
- (void)webView:(WKWebView *)view stopURLSchemeTask:(id<WKURLSchemeTask>)task{}
- (void)webView:(WKWebView *)view didFailProvisionalNavigation:(WKNavigation *)navigation withError:(NSError *)error{
 if(!self.finished&&error.code!=NSURLErrorCancelled){report("fixture-native-navigation",NO);[self finish];}
}
- (void)webView:(WKWebView *)view didFailNavigation:(WKNavigation *)navigation withError:(NSError *)error{
 if(!self.finished&&error.code!=NSURLErrorCancelled){report("fixture-native-navigation",NO);[self finish];}
}
- (void)start{
 self.secondary=[[NSWindow alloc]initWithContentRect:NSMakeRect(50,50,560,360) styleMask:NSWindowStyleMaskTitled backing:NSBackingStoreBuffered defer:NO];self.secondary.releasedWhenClosed=NO;
 WKWebViewConfiguration *localConfig=[[WKWebViewConfiguration alloc]init];localConfig.websiteDataStore=WKWebsiteDataStore.nonPersistentDataStore;
 [localConfig setURLSchemeHandler:self forURLScheme:@"otto"];
 self.local=[[WKWebView alloc]initWithFrame:NSMakeRect(0,0,280,240) configuration:localConfig];self.local.navigationDelegate=self;
 [self.secondary.contentView addSubview:self.local];
 report("secondary-native-adapter-registered",ottoAdapterProbeAttach((__bridge void*)self.secondary,(__bridge void*)self.local)!=0);
 WKWebViewConfiguration *remoteConfig=[[WKWebViewConfiguration alloc]init];remoteConfig.websiteDataStore=WKWebsiteDataStore.nonPersistentDataStore;
 self.remote=[[WKWebView alloc]initWithFrame:NSMakeRect(280,0,280,240) configuration:remoteConfig];self.remote.navigationDelegate=self;
 [self.secondary.contentView addSubview:self.remote];
 [self.local loadRequest:[NSURLRequest requestWithURL:[NSURL URLWithString:@"otto://app/index.html"]]];
 [self.remote loadRequest:[NSURLRequest requestWithURL:[NSURL URLWithString:self.remoteURL]]];
 __weak OttoAdapterFixture *weakSelf=self;
 dispatch_after(dispatch_time(DISPATCH_TIME_NOW,30*NSEC_PER_SEC),dispatch_get_main_queue(),^{OttoAdapterFixture *owner=weakSelf;if(owner&&!owner.finished){report("native-adapter-assertion-watchdog",NO);[owner finish];}});
 [self poll];
}
- (void)later{
 __weak OttoAdapterFixture *weakSelf=self;
 dispatch_after(dispatch_time(DISPATCH_TIME_NOW,20*NSEC_PER_MSEC),dispatch_get_main_queue(),^{OttoAdapterFixture *owner=weakSelf;if(owner&&!owner.finished)[owner poll];});
}
- (void)value:(WKWebView*)view script:(NSString*)script then:(void(^)(id,NSError*))next{
 if(self.finished)return;
 [view evaluateJavaScript:script completionHandler:^(id value,NSError *error){if(!self.finished)next(value,error);}];
}
- (void)check:(const char*)name view:(WKWebView*)view script:(NSString*)script then:(void(^)(void))next{
 [self value:view script:script then:^(id value,NSError *error){report(name,error==nil&&[value isKindOfClass:NSNumber.class]&&[value boolValue]);next();}];
}
- (void)poll{
 if(self.finished)return;
 if(self.phase==0){
  [self value:self.primaryView script:@"window.adapterFixture?.ready===true" then:^(id primaryReady,NSError *error){
   if(error||![primaryReady boolValue]){[self later];return;}
   [self value:self.local script:@"window.adapterFixture?.ready===true" then:^(id secondaryReady,NSError *error){
    if(error||![secondaryReady boolValue]||!ottoAdapterProbeDenials()){[self later];return;}
    [self check:"primary-real-registry-over-native-message" view:self.primaryView script:@"window.adapterBridgeAtFirstScript===true&&window.adapterFixture.registry===true&&window.adapterFixture.context===true" then:^{
     [self check:"secondary-real-registry-over-native-message" view:self.local script:@"window.adapterBridgeAtFirstScript===true&&window.adapterFixture.registry===true&&window.adapterFixture.context===true" then:^{
      [self check:"primary-unavailable-command-string-rejection" view:self.primaryView script:@"window.adapterFixture.unavailable===true" then:^{
       [self check:"secondary-unavailable-command-string-rejection" view:self.local script:@"window.adapterFixture.unavailable===true" then:^{
        report("borrowed-caller-current-native-handles-main-queue",ottoAdapterProbeCaller((__bridge void*)self.secondary,(__bridge void*)self.local,0)!=0);
        report("canceled-native-caller-skips-effect",ottoAdapterProbeCaller(NULL,NULL,1)!=0);
        report("native-subframes-rejected",ottoAdapterProbeDenials()!=0);
        report("targeted-native-event-scheduled",ottoAdapterProbeEmit()!=0);
        self.phase=1;[self later];
       }];
      }];
     }];
    }];
   }];
  }];return;
 }
 if(self.phase==1){
  [self value:self.local script:@"window.adapterFixture?.menuCount===1" then:^(id received,NSError *error){
   if(error||![received boolValue]){[self later];return;}
   [self check:"targeted-event-only-secondary" view:self.local script:@"window.adapterFixture.menu==='select-all'&&window.adapterFixture.menuCount===1" then:^{
    [self check:"primary-excluded-from-owner-event" view:self.primaryView script:@"window.adapterFixture.menuCount===0" then:^{
     [self check:"separate-remote-view-has-no-native-bridge" view:self.remote script:@"typeof window.__OTTO_NATIVE__==='undefined'&&typeof window.webkit?.messageHandlers?.otto==='undefined'&&typeof window.go==='undefined'" then:^{
      WKWebView *identity=self.local;
      [self.local removeFromSuperview];[self.primary.contentView addSubview:self.local];
      report("borrowed-caller-resolves-reparented-window",ottoAdapterProbeCaller((__bridge void*)self.primary,(__bridge void*)self.local,0)!=0);
      report("adapter-reparent-same-wkwebview",self.local==identity&&self.local.window==self.primary&&ottoAdapterProbeMoved("main")!=0);
      [self check:"adapter-reparent-same-dom-and-channel" view:self.local script:@"window.adapterFixture.sentinel==='original-document'&&!window.__OTTO_NATIVE__._isClosed()" then:^{
       [self.local evaluateJavaScript:@"window.__OTTO_NATIVE__.invoke('windows_registry').then(v=>window.adapterFixture.afterMove=v.length===2&&v[0]==='main'&&v[1]==='w2')" completionHandler:nil];
       self.phase=2;[self later];
      }];
     }];
    }];
   }];
  }];return;
 }
 if(self.phase==2){
  [self value:self.local script:@"window.adapterFixture?.afterMove===true" then:^(id moved,NSError *error){
   if(error||![moved boolValue]){[self later];return;}
   report("native-channel-response-after-reparent",YES);
   [self.local removeFromSuperview];[self.secondary.contentView addSubview:self.local];
   report("adapter-return-native-parent",self.local.window==self.secondary&&ottoAdapterProbeMoved("w2")!=0);
   [self check:"adapter-return-retains-dom" view:self.local script:@"window.adapterFixture.sentinel==='original-document'&&window.adapterFixture.menuCount===1" then:^{
    self.phase=3;[self.local loadRequest:[NSURLRequest requestWithURL:[NSURL URLWithString:self.remoteURL]]];[self later];
   }];
  }];return;
 }
 if(self.phase==3){
  [self value:self.local script:@"window.remoteStatus==='loaded'" then:^(id remoteReady,NSError *error){
   if(error||![remoteReady boolValue]||!ottoAdapterProbeRemoteRevoked()){[self later];return;}
   report("attached-nonlocal-document-capability-revoked",YES);
   report("remote-native-caller-skips-effect",ottoAdapterProbeCaller(NULL,NULL,2)!=0);
   [self.local evaluateJavaScript:@"window.__OTTO_NATIVE__.invoke('windows_registry').then(()=>window.remoteInvokeStatus='unexpected-success',()=>window.remoteInvokeStatus='denied')" completionHandler:nil];
   self.phase=4;[self later];
  }];return;
 }
 if(self.phase==4){
  [self value:self.local script:@"window.remoteInvokeStatus==='denied'" then:^(id denied,NSError *error){
   if(error||![denied boolValue]){[self later];return;}
   report("nonlocal-main-frame-cannot-invoke",YES);
   self.phase=5;[self.local loadRequest:[NSURLRequest requestWithURL:[NSURL URLWithString:@"otto://app/index.html"]]];[self later];
  }];return;
 }
 if(self.phase==5){
  [self value:self.local script:@"window.adapterFixture?.ready===true" then:^(id ready,NSError *error){
   if(error||![ready boolValue]){[self later];return;}
   report("stale-native-caller-skips-effect",ottoAdapterProbeCaller(NULL,NULL,3)!=0);
   report("local-document-return-fresh-native-generation",ottoAdapterProbeGeneration()!=0);
   [self check:"replacement-document-excludes-stale-event" view:self.local script:@"window.adapterFixture.menuCount===0&&window.adapterBridgeAtFirstScript===true&&window.adapterFixture.registry===true&&window.adapterFixture.context===true" then:^{
    report("host-close-native-cleanup-ack",ottoAdapterProbeClose()!=0);
    BOOL originals=self.originalScripts.count==self.primaryView.configuration.userContentController.userScripts.count;
    if(originals){NSArray *actual=self.primaryView.configuration.userContentController.userScripts;for(NSUInteger i=0;i<actual.count;i++)if(actual[i]!=self.originalScripts[i])originals=NO;}
    report("cleanup-preserves-original-wails-user-scripts",originals);
    // Resolve the actual stable v3 public ES module in the original PAGE world.
    // evaluateJavaScript alone would expose a Promise instead of its result.
    [self.primaryView callAsyncJavaScript:@"const runtime=await import('/wails/runtime.js');return typeof window.webkit.messageHandlers.external?.postMessage==='function'&&typeof runtime.Events.Emit==='function';" arguments:@{} inFrame:nil inContentWorld:WKContentWorld.pageWorld completionHandler:^(id value,NSError *error){
     if(self.finished)return;
     report("cleanup-preserves-wails-handler-runtime",error==nil&&[value isKindOfClass:NSNumber.class]&&[value boolValue]);
     [self check:"cleanup-removes-adapter-handler-and-closes-channel" view:self.primaryView script:@"typeof window.webkit.messageHandlers.otto==='undefined'&&window.__OTTO_NATIVE__._isClosed()" then:^{[self finish];}];
    }];
   }];
  }];return;
 }
}
- (void)finish{
 if(self.finished)return;
 self.finished=YES;
 ottoAdapterProbeClose();
 [self.local stopLoading];[self.remote stopLoading];self.local.navigationDelegate=nil;self.remote.navigationDelegate=nil;
 [self.local removeFromSuperview];[self.remote removeFromSuperview];[self.secondary close];
 self.local=nil;self.remote=nil;self.secondary=nil;self.originalScripts=nil;
 report("complete",YES);fixtureNative=nil;
}
@end

void otto_adapter_probe_prepare(void *window,void *view){
 fixtureNative=[[OttoAdapterFixture alloc]init];fixtureNative.primary=(__bridge NSWindow*)window;fixtureNative.primaryView=(__bridge WKWebView*)view;
 fixtureNative.originalScripts=[fixtureNative.primaryView.configuration.userContentController.userScripts copy];
}
void otto_adapter_probe_start(const char *remoteURL,const char *clientJS){
 OttoAdapterFixture *owner=fixtureNative;owner.remoteURL=[NSString stringWithUTF8String:remoteURL];owner.clientJS=[NSString stringWithUTF8String:clientJS];
 dispatch_async(dispatch_get_main_queue(),^{[owner start];});
}
