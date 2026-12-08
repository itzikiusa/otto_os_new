//go:build darwin && cgo

package wailsruntime

/*
#cgo CFLAGS: -x objective-c -fobjc-arc
#cgo LDFLAGS: -framework Cocoa -framework WebKit
#import <Cocoa/Cocoa.h>
#import <WebKit/WebKit.h>
#import <objc/runtime.h>
#include <stdint.h>

// This handler is intentionally inert. The framework's original delegate still
// owns navigation/UI behavior; arbitrary page messages never reach its native
// HandleMessage path. Legitimate controls use the current native Caller.
@interface OttoFrameworkFence : NSObject <WKScriptMessageHandler>
@property(nonatomic,weak) WKWebView *view;
@property(nonatomic,weak) NSWindow *window;
@property(nonatomic) BOOL closed;
@end
@implementation OttoFrameworkFence
- (void)userContentController:(WKUserContentController *)controller didReceiveScriptMessage:(WKScriptMessage *)message {
 // No Go callback, authority-bearing decode, or deferred native work.
}
@end
static char ottoFrameworkFenceKey;
static uintptr_t ottoRuntimeInstall(void *windowPointer, void *viewPointer) {
 if(!NSThread.isMainThread || !windowPointer || !viewPointer)return 0;
 NSWindow *window=(__bridge NSWindow*)windowPointer;
 WKWebView *view=(__bridge WKWebView*)viewPointer;
 if(![window isKindOfClass:NSWindow.class] || ![view isKindOfClass:WKWebView.class] || view.window!=window || objc_getAssociatedObject(view,&ottoFrameworkFenceKey))return 0;
 OttoFrameworkFence *fence=[OttoFrameworkFence new];fence.view=view;fence.window=window;
 WKUserContentController *controller=view.configuration.userContentController;
 [controller removeScriptMessageHandlerForName:@"external"];
 [controller addScriptMessageHandler:fence name:@"external"];
 objc_setAssociatedObject(view,&ottoFrameworkFenceKey,fence,OBJC_ASSOCIATION_RETAIN_NONATOMIC);
 return (uintptr_t)CFBridgingRetain(fence);
}
static int ottoRuntimeClose(uintptr_t handle) {
 if(!NSThread.isMainThread || !handle)return 0;
 OttoFrameworkFence *fence=(__bridge OttoFrameworkFence*)(void*)handle;
 WKWebView *view=fence.view;
 if(fence.closed)return 0;
 if(view && objc_getAssociatedObject(view,&ottoFrameworkFenceKey)!=fence)return 0;
 fence.closed=YES;
 if(view){[view.configuration.userContentController removeScriptMessageHandlerForName:@"external"];objc_setAssociatedObject(view,&ottoFrameworkFenceKey,nil,OBJC_ASSOCIATION_RETAIN_NONATOMIC);}
 fence.view=nil;fence.window=nil;
 CFRelease((CFTypeRef)(void*)handle);
 return 1;
}
*/
import "C"

import "otto/internal/desktop/nativebridge"

func installExternalFence(view nativebridge.NativeView) uintptr {
	return uintptr(C.ottoRuntimeInstall(view.Window, view.WebView))
}
func closeExternalFence(handle uintptr) bool { return C.ottoRuntimeClose(C.uintptr_t(handle)) != 0 }
