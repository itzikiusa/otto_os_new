//go:build darwin && !ios && !server
#import <Cocoa/Cocoa.h>
#import <WebKit/WebKit.h>
#import <objc/runtime.h>
#import "webview_window_darwin.h"
#import "native_hooks_darwin.h"
#include <stdlib.h>
#include <string.h>

static char wailsOttoCustodyKey;
@interface WailsOttoNativeCustody : NSObject
@property(retain) NSWindow<WailsWebviewWindow> *window;
@property(retain) WKWebView *view;
@property BOOL closed;
@property BOOL released;
- (void)didClose:(NSNotification *)notification;
@end
@implementation WailsOttoNativeCustody
- (void)didClose:(NSNotification *)notification {
 if ([NSThread isMainThread] && notification.object == self.window) self.closed = YES;
}
- (void)dealloc {
 [[NSNotificationCenter defaultCenter] removeObserver:self];
 [_view release]; [_window release]; [super dealloc];
}
@end

int wailsOttoOnMainThread(void) { return [NSThread isMainThread] ? 1 : 0; }
int wailsOttoConfigureStore(void *raw, const char *identifier) {
 if (![NSThread isMainThread] || !raw) return 1;
 // Empty is intentionally the untouched framework default branch: do not even
 // ask WebKit for a named store when no host selected one.
 if (!identifier || !identifier[0]) return 0;
 @autoreleasepool { @try {
  NSString *text = [NSString stringWithUTF8String:identifier];
  NSUUID *uuid = [[[NSUUID alloc] initWithUUIDString:text] autorelease];
  if (!uuid || ![uuid.UUIDString.lowercaseString isEqualToString:text]) return 2;
  if (@available(macOS 14.0, *)) {
   WKWebViewConfiguration *config = (WKWebViewConfiguration*)raw;
   WKWebsiteDataStore *selected = [WKWebsiteDataStore dataStoreForIdentifier:uuid];
   if (!selected || ![selected.identifier isEqual:uuid]) return 4;
   config.websiteDataStore = selected;
   if (![config.websiteDataStore.identifier isEqual:uuid]) return 4;
   return 0;
  }
  return 3;
 } @catch (NSException *exception) { return 5; } }
}
void *wailsOttoNativeView(void *raw) {
 if (![NSThread isMainThread] || !raw) return NULL;
 NSWindow<WailsWebviewWindow> *window=(NSWindow<WailsWebviewWindow>*)raw;
 if (![window isKindOfClass:NSWindow.class] || ![window conformsToProtocol:@protocol(WailsWebviewWindow)]) return NULL;
 WKWebView *view=window.webView;
 if (![view isKindOfClass:WKWebView.class] || view.window!=window) return NULL;
 return view;
}
char *wailsOttoStoreIdentifier(void *raw) {
 if (![NSThread isMainThread] || !raw) return NULL;
 if (@available(macOS 14.0, *)) {
  WKWebView *view=(WKWebView*)raw;
  if (![view isKindOfClass:WKWebView.class]) return NULL;
  NSUUID *uuid=view.configuration.websiteDataStore.identifier;
  return strdup(uuid ? uuid.UUIDString.lowercaseString.UTF8String : "");
 }
 return strdup("");
}
void *wailsOttoClaimNative(void *rawWindow, void *rawView) {
 if (![NSThread isMainThread] || !rawWindow || !rawView || wailsOttoNativeView(rawWindow)!=rawView) return NULL;
 NSWindow<WailsWebviewWindow> *window=(NSWindow<WailsWebviewWindow>*)rawWindow;
 if (objc_getAssociatedObject(window,&wailsOttoCustodyKey)) return NULL;
 WailsOttoNativeCustody *state=[[WailsOttoNativeCustody alloc] init];
 state.window=window;state.view=(WKWebView*)rawView;
 // Preserve the original window allocation across close. The explicit owner
 // acknowledgment balances it after the real close and callback/view drain.
 [window setReleasedWhenClosed:NO];
 objc_setAssociatedObject(window,&wailsOttoCustodyKey,state,OBJC_ASSOCIATION_RETAIN_NONATOMIC);
 [[NSNotificationCenter defaultCenter] addObserver:state selector:@selector(didClose:) name:NSWindowWillCloseNotification object:window];
 return state; // original +1 retained until explicit release
}
int wailsOttoNativeLive(void *raw) {
 if (![NSThread isMainThread] || !raw) return 0;
 WailsOttoNativeCustody *state=(WailsOttoNativeCustody*)raw;
 return !state.released&&!state.closed&&state.window&&state.view&&state.view.window==state.window&&state.window.webView==state.view;
}
int wailsOttoVerifyStore(void *raw, const char *expected) {
 if (![NSThread isMainThread] || !expected || !expected[0] || !wailsOttoNativeLive(raw)) return 0;
 @autoreleasepool {
  if (@available(macOS 14.0, *)) {
   WailsOttoNativeCustody *state=(WailsOttoNativeCustody*)raw;
   NSString *text=[NSString stringWithUTF8String:expected];NSUUID *uuid=[[[NSUUID alloc]initWithUUIDString:text]autorelease];
   return uuid&&[uuid.UUIDString.lowercaseString isEqualToString:text]&&[state.view.configuration.websiteDataStore.identifier isEqual:uuid];
  }
  return 0;
 }
}
void wailsOttoMarkClosed(void *raw) {
 if (![NSThread isMainThread] || !raw) return;
 NSWindow *window=(NSWindow*)raw;WailsOttoNativeCustody *state=objc_getAssociatedObject(window,&wailsOttoCustodyKey);
 if (state && state.window==window && !state.released) state.closed=YES;
}
int wailsOttoReleaseClosed(void *raw) {
 if (![NSThread isMainThread] || !raw) return 0;
 WailsOttoNativeCustody *state=(WailsOttoNativeCustody*)raw;
 if (state.released || !state.closed || !state.window || !state.view || objc_getAssociatedObject(state.window,&wailsOttoCustodyKey)!=state) return 0;
 NSWindow<WailsWebviewWindow> *window=state.window;WKWebView *view=state.view;
 // The callback owner invokes this only after revoking/draining all borrowers.
 // Keep guards through the rest of the current native close notification stack.
 [[window retain] autorelease]; [[view retain] autorelease];
 state.released=YES;
 [[NSNotificationCenter defaultCenter] removeObserver:state];
 [view stopLoading];view.navigationDelegate=nil;view.UIDelegate=nil;
 [view.configuration.userContentController removeScriptMessageHandlerForName:@"external"];
 [view removeFromSuperview];window.webView=nil;
 objc_setAssociatedObject(window,&wailsOttoCustodyKey,nil,OBJC_ASSOCIATION_RETAIN_NONATOMIC);
 [window release]; // balance the original windowNew allocation, once
 [state release]; // its property guards release at dealloc
 return 1;
}
