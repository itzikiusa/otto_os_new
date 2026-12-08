//go:build darwin && cgo
#import <Cocoa/Cocoa.h>
#import <WebKit/WebKit.h>
#include <string.h>
char *otto_rooms_native_url(void *rawWindow,void *rawView){@autoreleasepool{
 if(!NSThread.isMainThread||!rawWindow||!rawView)return NULL;
 NSWindow *window=(__bridge NSWindow*)rawWindow;WKWebView *view=(__bridge WKWebView*)rawView;
 if(![window isKindOfClass:NSWindow.class]||![view isKindOfClass:WKWebView.class]||view.window!=window)return NULL;
 const char *url=view.URL.absoluteString.UTF8String;return url?strdup(url):NULL;
}}
