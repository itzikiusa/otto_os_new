// Native old-origin decoder for an explicitly owned temporary capture namespace.
// It never discovers or opens a default website store or a source user profile.
#import <AppKit/AppKit.h>
#import <WebKit/WebKit.h>
#include <stdatomic.h>
#include <stdbool.h>
#include <fcntl.h>
#include <sys/stat.h>
#include <unistd.h>
#include <stdlib.h>

static atomic_bool otto_export_cancelled;
static atomic_bool otto_export_started;
void otto_native_export_cancel(void) { atomic_store(&otto_export_cancelled, true); }
static BOOL exportPrivateFile(NSString *path) {
 struct stat s; return !lstat(path.fileSystemRepresentation,&s)&&S_ISREG(s.st_mode)&&s.st_uid==getuid()&&(s.st_mode&0777)==0600;
}
static NSDictionary *exportReadJSON(NSString *path) {
 if(!exportPrivateFile(path))return nil;
 NSData *raw=[NSData dataWithContentsOfFile:path];
 id value=raw?[NSJSONSerialization JSONObjectWithData:raw options:0 error:nil]:nil;
 return [value isKindOfClass:NSDictionary.class]?value:nil;
}
static BOOL exportWriteJSON(NSString *path,id value) {
 NSData *raw=[NSJSONSerialization dataWithJSONObject:value options:0 error:nil];if(!raw)return NO;
 int fd=open(path.fileSystemRepresentation,O_WRONLY|O_CREAT|O_EXCL|O_NOFOLLOW,0600);if(fd<0)return NO;
 const uint8_t *p=raw.bytes;NSUInteger left=raw.length;BOOL ok=YES;
 while(left){ssize_t n=write(fd,p,left);if(n<=0){ok=NO;break;}p+=n;left-=n;}
 if(ok)ok=fsync(fd)==0;if(close(fd))ok=NO;return ok;
}
static NSString *exportPhysical(NSString *path) {
 char *raw=realpath(path.fileSystemRepresentation,NULL);if(!raw)return nil;NSString *result=@(raw);free(raw);return result;
}
@interface OttoNativeExport:NSObject<NSApplicationDelegate,WKURLSchemeHandler,WKNavigationDelegate>
@property(copy) NSString *root,*operation,*nonce,*storeID,*bundleID,*modulePath,*libraryDirectory,*executableDigest,*assetManifestDigest;
@property(strong) NSDictionary<NSString *,NSData *> *assets;
@property(strong) NSUUID *identifier;
@property(strong) WKWebsiteDataStore *store;
@property(strong) WKWebView *view;
@property(strong) WKWebViewConfiguration *configuration;
@property(strong) NSWindow *window;
@property(strong) NSTimer *timer;
@property BOOL done,evaluated,bootstrapVerified,viewVerified;
@property int code;
@property double started;
@end
@implementation OttoNativeExport
-(NSString *)createdPath {return [self.root stringByAppendingPathComponent:@"native-export-selected.json"];}
-(BOOL)ownedStore {
 NSDictionary *r=exportReadJSON(self.createdPath);
 return [r[@"version"]isEqual:@1]&&[r[@"store_uuid"]isEqual:self.storeID]&&[r[@"nonce"]isEqual:self.nonce]&&[r[@"bundle_identifier"]isEqual:self.bundleID]&&[r[@"selected_from_absent_identifier"]isEqual:@YES];
}
-(BOOL)actualView {
 if(@available(macOS 14.0,*)){return NSThread.isMainThread&&self.view&&self.window&&self.view.window==self.window&&self.window.contentView==self.view&&self.view.configuration.websiteDataStore.persistent&&[self.view.configuration.websiteDataStore.identifier isEqual:self.identifier];}return NO;
}
-(void)finish:(BOOL)ok reason:(NSString *)reason snapshot:(NSString *)snapshot removed:(BOOL)removed {
 if(self.done)return;self.done=YES;self.code=ok?0:1;[self.timer invalidate];self.timer=nil;
 [self.view stopLoading];self.view.navigationDelegate=nil;self.window.contentView=nil;[self.window close];
 self.window=nil;self.view=nil;self.configuration=nil;self.store=nil;
 NSMutableDictionary *r=[@{@"executable_sha256":self.executableDigest,@"asset_manifest_sha256":self.assetManifestDigest,@"version":@1,@"ok":@(ok),@"operation":self.operation,@"nonce":self.nonce,@"store_uuid":self.storeID,@"bundle_identifier":self.bundleID,@"process_name":NSProcessInfo.processInfo.processName,@"library_directory":self.libraryDirectory?:NSNull.null,@"reason":reason,@"ephemeral_bootstrap_verified":@(self.bootstrapVerified),@"actual_view_store_verified":@(self.viewVerified),@"selected_uuid_absent":@(removed),@"source_profile_booted":@NO,@"default_store_accessed":@NO}mutableCopy];
 if(snapshot)r[@"snapshot_json"]=snapshot;
 NSString *path=[self.root stringByAppendingPathComponent:[@"result-" stringByAppendingString:[self.operation stringByAppendingString:@".json"]]];
 if(!exportWriteJSON(path,r))self.code=1;
 [NSApp stop:nil];[NSApp postEvent:[NSEvent otherEventWithType:NSEventTypeApplicationDefined location:NSZeroPoint modifierFlags:0 timestamp:0 windowNumber:0 context:nil subtype:0 data1:0 data2:0]atStart:NO];
}
-(void)applicationDidFinishLaunching:(NSNotification *)notification {
 (void)notification;self.started=NSProcessInfo.processInfo.systemUptime;
 self.timer=[NSTimer scheduledTimerWithTimeInterval:0.1 repeats:YES block:^(NSTimer *timer){(void)timer;if(atomic_load(&otto_export_cancelled))[self finish:NO reason:@"cancelled" snapshot:nil removed:NO];else if(NSProcessInfo.processInfo.systemUptime-self.started>30)[self finish:NO reason:@"native_deadline" snapshot:nil removed:NO];}];
 self.configuration=[WKWebViewConfiguration new];self.configuration.websiteDataStore=WKWebsiteDataStore.nonPersistentDataStore;
 self.view=[[WKWebView alloc]initWithFrame:NSMakeRect(0,0,1,1)configuration:self.configuration];
 self.bootstrapVerified=!self.view.configuration.websiteDataStore.persistent;
 if(!self.bootstrapVerified){[self finish:NO reason:@"ephemeral_initializer_failed" snapshot:nil removed:NO];return;}
 if(@available(macOS 14.0,*)) {
  [WKWebsiteDataStore fetchAllDataStoreIdentifiers:^(NSArray<NSUUID *> *identifiers){
   if(self.done)return;BOOL exists=[identifiers containsObject:self.identifier];
   if([self.operation isEqual:@"prepare"]){
    if(exists||[NSFileManager.defaultManager fileExistsAtPath:self.createdPath]){[self finish:NO reason:@"selected_uuid_not_fresh" snapshot:nil removed:NO];return;}
   }else if(![self ownedStore]){[self finish:NO reason:@"own_selection_receipt_unproved" snapshot:nil removed:NO];return;}
   if([self.operation isEqual:@"cleanup"]){
    if(!exists){[self finish:YES reason:@"own_uuid_absent" snapshot:nil removed:YES];return;}
    [WKWebsiteDataStore removeDataStoreForIdentifier:self.identifier completionHandler:^(NSError *error){
     if(self.done)return;if(error){[self finish:NO reason:@"own_uuid_public_removal_failed" snapshot:nil removed:NO];return;}
     [WKWebsiteDataStore fetchAllDataStoreIdentifiers:^(NSArray<NSUUID *> *after){if(self.done)return;BOOL absent=![after containsObject:self.identifier];[self finish:absent reason:@"own_uuid_public_removal_checked" snapshot:nil removed:absent];}];
    }];return;
   }
   if(!exists&&![self.operation isEqual:@"prepare"]){[self finish:NO reason:@"own_uuid_missing_before_export" snapshot:nil removed:NO];return;}
   if([self.operation isEqual:@"prepare"]&&!exportWriteJSON(self.createdPath,@{@"version":@1,@"store_uuid":self.storeID,@"nonce":self.nonce,@"bundle_identifier":self.bundleID,@"selected_from_absent_identifier":@YES})){[self finish:NO reason:@"own_selection_receipt_failed" snapshot:nil removed:NO];return;}
   self.store=[WKWebsiteDataStore dataStoreForIdentifier:self.identifier];
   if(!self.store.persistent||![self.store.identifier isEqual:self.identifier]){[self finish:NO reason:@"selected_store_mismatch" snapshot:nil removed:NO];return;}
   self.configuration.websiteDataStore=self.store;
   @try{[self.configuration setURLSchemeHandler:self forURLScheme:@"tauri"];}@catch(NSException *exception){(void)exception;[self finish:NO reason:@"old_origin_handler_failed" snapshot:nil removed:NO];return;}
   self.view=[[WKWebView alloc]initWithFrame:NSMakeRect(0,0,640,360)configuration:self.configuration];self.configuration=nil;
   self.window=[[NSWindow alloc]initWithContentRect:NSMakeRect(0,0,640,360)styleMask:NSWindowStyleMaskTitled backing:NSBackingStoreBuffered defer:NO];self.window.releasedWhenClosed=NO;self.window.contentView=self.view;
   self.viewVerified=[self actualView];if(!self.viewVerified){[self finish:NO reason:@"original_view_selected_store_unproved" snapshot:nil removed:NO];return;}
   self.window.title=@"Preparing saved drafts";[self.window orderBack:nil];self.view.navigationDelegate=self;
   [self.view loadRequest:[NSURLRequest requestWithURL:[NSURL URLWithString:@"tauri://localhost/__otto_continuity__/index.html"]]];
  }];
 }else [self finish:NO reason:@"named_store_api_unavailable" snapshot:nil removed:NO];
}
-(void)webView:(WKWebView *)view startURLSchemeTask:(id<WKURLSchemeTask>)task {
 NSURL *url=task.request.URL;NSString *prefix=@"/__otto_continuity__/";
 BOOL request=[self actualView]&&view==self.view&&[task.request.HTTPMethod isEqual:@"GET"]&&[url.scheme isEqual:@"tauri"]&&[url.host isEqual:@"localhost"]&&!url.port&&!url.user&&!url.password&&!url.query&&!url.fragment&&[url.path hasPrefix:prefix];
 NSString *relative=request?[url.path substringFromIndex:prefix.length]:nil;NSData *data=relative?self.assets[relative]:nil;
 if(!request||!data){[task didFailWithError:[NSError errorWithDomain:@"OttoNativeExport"code:1 userInfo:nil]];[self finish:NO reason:@"unselected_asset_request" snapshot:nil removed:NO];return;}
 NSString *type=[relative isEqual:@"index.html"]?@"text/html":@"text/javascript";
 [task didReceiveResponse:[[NSURLResponse alloc]initWithURL:url MIMEType:type expectedContentLength:data.length textEncodingName:@"utf-8"]];[task didReceiveData:data];[task didFinish];
}
-(void)webView:(WKWebView *)view stopURLSchemeTask:(id<WKURLSchemeTask>)task {(void)view;(void)task;}
-(void)webView:(WKWebView *)view decidePolicyForNavigationAction:(WKNavigationAction *)action decisionHandler:(void(^)(WKNavigationActionPolicy))handler {
 BOOL allowed=view==self.view&&action.targetFrame.isMainFrame&&[action.request.URL.absoluteString isEqual:@"tauri://localhost/__otto_continuity__/index.html"];
 handler(allowed?WKNavigationActionPolicyAllow:WKNavigationActionPolicyCancel);if(!allowed)[self finish:NO reason:@"unexpected_navigation" snapshot:nil removed:NO];
}
-(void)webView:(WKWebView *)view didFinishNavigation:(WKNavigation *)navigation {
 (void)navigation;if(self.done||self.evaluated)return;self.evaluated=YES;
 if(view!=self.view||![self actualView]){[self finish:NO reason:@"view_retired_before_export" snapshot:nil removed:NO];return;}
 NSString *body=@"const m=await import(moduleURL); return await m.captureNativeIndexedDBSnapshot();";
 if(@available(macOS 14.0,*)){
 [view callAsyncJavaScript:body arguments:@{@"moduleURL":[@"tauri://localhost/__otto_continuity__/"stringByAppendingString:self.modulePath]}inFrame:nil inContentWorld:WKContentWorld.pageWorld completionHandler:^(id result,NSError *error){
  if(self.done)return;
  if(error||view!=self.view||![self actualView]||![result isKindOfClass:NSDictionary.class]||[result count]!=2||![result[@"version"]isEqual:@1]||![result[@"snapshot_json"]isKindOfClass:NSString.class]){[self finish:NO reason:@"actual_codec_export_failed" snapshot:nil removed:NO];return;}
  NSString *snapshot=result[@"snapshot_json"];
  if(![snapshot canBeConvertedToEncoding:NSASCIIStringEncoding]){[self finish:NO reason:@"native_wire_not_ascii" snapshot:nil removed:NO];return;}
  if([self.operation isEqual:@"prepare"]&&![snapshot isEqual:@"{\"version\":1,\"editor\":null,\"clip\":null}"]){[self finish:NO reason:@"fresh_target_histories_not_empty" snapshot:nil removed:NO];return;}
  [self finish:YES reason:@"actual_original_view_codec_exported" snapshot:snapshot removed:NO];
 }];
 }else [self finish:NO reason:@"named_store_api_unavailable" snapshot:nil removed:NO];
}
-(void)webView:(WKWebView *)view didFailNavigation:(WKNavigation *)navigation withError:(NSError *)error {(void)view;(void)navigation;(void)error;[self finish:NO reason:@"navigation_failed" snapshot:nil removed:NO];}
-(void)webView:(WKWebView *)view didFailProvisionalNavigation:(WKNavigation *)navigation withError:(NSError *)error {(void)view;(void)navigation;(void)error;[self finish:NO reason:@"navigation_failed" snapshot:nil removed:NO];}
-(void)webViewWebContentProcessDidTerminate:(WKWebView *)view {(void)view;[self finish:NO reason:@"web_content_terminated" snapshot:nil removed:NO];}
@end
int otto_native_export_run(const char *requestJSON,const char *assetJSON) {@autoreleasepool{
 if(!NSThread.isMainThread||atomic_exchange(&otto_export_started,true))return 78;
 NSData *rdata=[@(requestJSON)dataUsingEncoding:NSUTF8StringEncoding];NSDictionary *r=[NSJSONSerialization JSONObjectWithData:rdata options:0 error:nil];
 if(![r isKindOfClass:NSDictionary.class])return 78;
 NSString *root=r[@"root"],*bundle=r[@"bundle_identifier"],*home=[root stringByAppendingPathComponent:@"home"];
 if(![exportPhysical(root)isEqual:root]||![exportPhysical(@(getenv("HOME")?:""))isEqual:home]||![exportPhysical(@(getenv("CFFIXED_USER_HOME")?:""))isEqual:home]||![NSBundle.mainBundle.bundleIdentifier isEqual:bundle]||![NSProcessInfo.processInfo.processName isEqual:@"otto-desktop"])return 78;
 NSString *library=[[NSFileManager.defaultManager URLForDirectory:NSLibraryDirectory inDomain:NSUserDomainMask appropriateForURL:nil create:NO error:nil]path];
 if(![library.lastPathComponent isEqual:@"Library"]||![exportPhysical(library.stringByDeletingLastPathComponent)isEqual:home])return 78;
 NSData *adata=[@(assetJSON)dataUsingEncoding:NSUTF8StringEncoding];NSDictionary *assetWire=[NSJSONSerialization JSONObjectWithData:adata options:0 error:nil];
 NSMutableDictionary *assets=[NSMutableDictionary new];for(NSString *key in assetWire[@"files"]){NSData *data=[[NSData alloc]initWithBase64EncodedString:assetWire[@"files"][key]options:0];if(!data)return 78;assets[key]=data;}
 OttoNativeExport *delegate=[OttoNativeExport new];delegate.executableDigest=r[@"executable_sha256"];delegate.assetManifestDigest=r[@"asset_manifest_sha256"];delegate.root=root;delegate.operation=r[@"operation"];delegate.nonce=r[@"nonce"];delegate.bundleID=bundle;delegate.storeID=r[@"store_uuid"];delegate.identifier=[[NSUUID alloc]initWithUUIDString:delegate.storeID];delegate.modulePath=assetWire[@"module"];delegate.assets=assets;delegate.libraryDirectory=library;
 if(!delegate.identifier)return 78;[NSApplication sharedApplication];[NSApp setActivationPolicy:NSApplicationActivationPolicyAccessory];NSApp.delegate=delegate;[NSApp run];NSApp.delegate=nil;return delegate.code;
}}
