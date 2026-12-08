#import <Cocoa/Cocoa.h>
#import <WebKit/WebKit.h>
int otto_continuity_actual_store(void *rawWindow,void *rawView,const char *identifier){@autoreleasepool{
 if(!NSThread.isMainThread||!rawWindow||!rawView||!identifier)return 0;
 NSWindow *window=(__bridge NSWindow*)rawWindow;WKWebView *view=(__bridge WKWebView*)rawView;
 if(![window isKindOfClass:NSWindow.class]||![view isKindOfClass:WKWebView.class]||view.window!=window)return 0;
 NSUUID *expected=[[NSUUID alloc]initWithUUIDString:[NSString stringWithUTF8String:identifier]];if(!expected)return 0;
 if(@available(macOS 14.0,*))return [view.configuration.websiteDataStore.identifier isEqual:expected]?1:0;
 return 0;
}}
