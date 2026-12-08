//go:build darwin && cgo

#import <Cocoa/Cocoa.h>
#import <WebKit/WebKit.h>
#import "native_darwin.h"

@interface OttoBackgroundObserver : NSObject
@property(nonatomic,strong) NSWindow *window;
@property(nonatomic,strong) WKWebView *view;
@property(nonatomic,strong) NSMutableArray *tokens;
@property(nonatomic,assign) BOOL active;
@property(nonatomic,assign) BOOL closing;
@property(nonatomic,assign) uint64_t revision;
@property(nonatomic,assign) void *context;
@property(nonatomic,assign) OttoBackgroundCallback callback;
- (OttoBackgroundSnapshot)snapshot;
- (void)changed;
- (void)stop;
@end

@implementation OttoBackgroundObserver
- (OttoBackgroundSnapshot)snapshot {
  BOOL power = NO;
  if (@available(macOS 12.0,*)) power = NSProcessInfo.processInfo.lowPowerModeEnabled;
  BOOL visible = !self.closing && self.window.visible && !self.window.miniaturized && !NSApp.hidden;
  BOOL occluded = self.closing || (self.window.occlusionState & NSWindowOcclusionStateVisible) == 0;
  return (OttoBackgroundSnapshot){visible, occluded, power, self.revision};
}
- (void)changed {
  if (!self.active) return;
  // JS's receiving revision gate uses safe integers. Exhaustion stops admission
  // rather than wrapping into an older revision (not a practical runtime limit).
  if (self.revision >= 9007199254740991ULL) { [self stop]; return; }
  self.revision++;
  OttoBackgroundSnapshot snapshot = [self snapshot];
  if (self.callback) self.callback(self.context, snapshot);
}
- (void)stop {
  self.active = NO;
  self.callback = NULL;
  self.context = NULL;
  for (id token in self.tokens) [NSNotificationCenter.defaultCenter removeObserver:token];
  [self.tokens removeAllObjects];
  self.window = nil;
  self.view = nil;
}
@end

static void onMain(dispatch_block_t block) {
  if (NSThread.isMainThread) block();
  else dispatch_sync(dispatch_get_main_queue(), block);
}

void *otto_background_start(void *window, void *webview, void *context,
  OttoBackgroundCallback callback, OttoBackgroundSnapshot *initial) {
  if (!window || !webview || !callback || !initial) return NULL;
  __block void *result = NULL;
  onMain(^{ @autoreleasepool {
    NSWindow *nativeWindow = (__bridge NSWindow *)window;
    WKWebView *nativeView = (__bridge WKWebView *)webview;
    if (![nativeWindow isKindOfClass:NSWindow.class] || ![nativeView isKindOfClass:WKWebView.class] || nativeView.window != nativeWindow) return;
    OttoBackgroundObserver *observer = [OttoBackgroundObserver new];
    observer.window = nativeWindow;
    observer.view = nativeView;
    observer.context = context;
    observer.callback = callback;
    observer.tokens = [NSMutableArray new];
    observer.active = YES;
    observer.revision = 1;
    __weak OttoBackgroundObserver *weakObserver = observer;
    for (NSNotificationName name in @[NSWindowDidChangeOcclusionStateNotification, NSWindowDidMiniaturizeNotification, NSWindowDidDeminiaturizeNotification, NSWindowWillCloseNotification]) {
      id token = [NSNotificationCenter.defaultCenter addObserverForName:name object:nativeWindow queue:NSOperationQueue.mainQueue usingBlock:^(NSNotification *note) {
        OttoBackgroundObserver *live = weakObserver;
        if (!live.active) return;
        if ([note.name isEqualToString:NSWindowWillCloseNotification]) live.closing = YES;
        [live changed];
      }];
      [observer.tokens addObject:token];
    }
    for (NSNotificationName name in @[NSApplicationDidHideNotification, NSApplicationDidUnhideNotification, NSProcessInfoPowerStateDidChangeNotification]) {
      id token = [NSNotificationCenter.defaultCenter addObserverForName:name object:nil queue:NSOperationQueue.mainQueue usingBlock:^(NSNotification *note) {
        OttoBackgroundObserver *live = weakObserver;
        if (live.active) [live changed];
      }];
      [observer.tokens addObject:token];
    }
    // Registration + first read occur in the same main-queue turn. No window
    // visibility event can be lost between separate subscribe/read operations.
    *initial = [observer snapshot];
    result = (__bridge_retained void *)observer;
  }});
  return result;
}

void otto_background_stop(void *handle) {
  if (!handle) return;
  onMain(^{ @autoreleasepool {
    OttoBackgroundObserver *observer = (__bridge_transfer OttoBackgroundObserver *)handle;
    [observer stop];
  }});
}
