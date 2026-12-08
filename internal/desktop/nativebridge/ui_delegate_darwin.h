// WebKit defaults from the pinned Wry0.57 desktop delegate (MIT OR Apache-2.0).
// OS privacy decisions and bundle usage descriptions remain platform-owned.
#import <Cocoa/Cocoa.h>
#import <WebKit/WebKit.h>

@interface OttoSourceUIDelegate : NSObject<WKUIDelegate>
@end

// Layer only the source media policy over the already-owned Wails primary UI
// delegate. Its upload/dialog callbacks remain forwarded to that same object.
BOOL OttoInstallSourceUIDelegate(WKWebView *view);
