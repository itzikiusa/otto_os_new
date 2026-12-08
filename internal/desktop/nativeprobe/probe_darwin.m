//go:build darwin && cgo

#import <Cocoa/Cocoa.h>
#import <WebKit/WebKit.h>
#include <stdio.h>

@interface OttoProbePanel : NSPanel
@end
@implementation OttoProbePanel
- (BOOL)canBecomeKeyWindow { return YES; }
- (BOOL)canBecomeMainWindow { return NO; }
@end

// Deliberately no WKScriptMessageHandler: remote views have zero native IPC.
@interface OttoProbeNavigation : NSObject <WKNavigationDelegate, WKUIDelegate>
@property(nonatomic) BOOL loaded;
@property(nonatomic) BOOL failed;
@end
@implementation OttoProbeNavigation
- (void)webView:(WKWebView *)view didFinishNavigation:(WKNavigation *)navigation {
    self.loaded = YES;
}
- (void)webView:(WKWebView *)view didFailNavigation:(WKNavigation *)navigation withError:(NSError *)error {
    self.failed = YES;
}
- (void)webView:(WKWebView *)view didFailProvisionalNavigation:(WKNavigation *)navigation withError:(NSError *)error {
    self.failed = YES;
}
// A production room needs exact origin/path/fragment policy; this experiment
// only loads local in-memory HTML and denies every external destination.
- (void)webView:(WKWebView *)view decidePolicyForNavigationAction:(WKNavigationAction *)action decisionHandler:(void (^)(WKNavigationActionPolicy))handler {
    handler([action.request.URL.absoluteString isEqualToString:@"about:blank"] ? WKNavigationActionPolicyAllow : WKNavigationActionPolicyCancel);
}
- (WKWebView *)webView:(WKWebView *)view createWebViewWithConfiguration:(WKWebViewConfiguration *)configuration forNavigationAction:(WKNavigationAction *)action windowFeatures:(WKWindowFeatures *)features {
    return nil;
}
@end

static BOOL pumpUntil(BOOL (^condition)(void), NSTimeInterval seconds) {
    NSDate *deadline = [NSDate dateWithTimeIntervalSinceNow:seconds];
    while (!condition() && [deadline timeIntervalSinceNow] > 0) {
        [[NSRunLoop mainRunLoop] runMode:NSDefaultRunLoopMode beforeDate:[NSDate dateWithTimeIntervalSinceNow:0.01]];
    }
    return condition();
}

static BOOL evaluate(WKWebView *view, NSString *script, NSString *expected) {
    __block BOOL done = NO;
    __block BOOL passed = NO;
    [view evaluateJavaScript:script completionHandler:^(id value, NSError *error) {
        passed = error == nil && [value isKindOfClass:[NSString class]] && [value isEqualToString:expected];
        done = YES;
    }];
    return pumpUntil(^BOOL { return done; }, 5) && passed;
}

static void report(const char *name, BOOL passed, int *failures) {
    printf("%s %s\n", passed ? "PASS" : "FAIL", name);
    fflush(stdout);
    if (!passed) (*failures)++;
}

int otto_native_probe(void) {
    @autoreleasepool {
        if (![NSThread isMainThread]) return 2;
        [NSApplication sharedApplication];
        [NSApp setActivationPolicy:NSApplicationActivationPolicyAccessory];
        [NSApp finishLaunching];
        int failures = 0;
        NSWindow *host = [[NSWindow alloc] initWithContentRect:NSMakeRect(0, 0, 480, 320) styleMask:NSWindowStyleMaskTitled backing:NSBackingStoreBuffered defer:NO];
        NSWindow *detached = [[NSWindow alloc] initWithContentRect:NSMakeRect(0, 0, 480, 320) styleMask:NSWindowStyleMaskTitled backing:NSBackingStoreBuffered defer:NO];
        host.releasedWhenClosed = NO;
        detached.releasedWhenClosed = NO;
        report("distinct-native-windows", host != detached && host.contentView != detached.contentView, &failures);

        WKWebViewConfiguration *configuration = [[WKWebViewConfiguration alloc] init];
        configuration.websiteDataStore = [WKWebsiteDataStore nonPersistentDataStore];
        WKWebView *view = [[WKWebView alloc] initWithFrame:NSMakeRect(0, 0, 320, 240) configuration:configuration];
        OttoProbeNavigation *delegate = [[OttoProbeNavigation alloc] init];
        view.navigationDelegate = delegate;
        view.UIDelegate = delegate;
        [host.contentView addSubview:view];
        [view loadHTMLString:@"<!doctype html><title>isolated-native-probe</title><p>probe</p>" baseURL:nil];
        BOOL loaded = pumpUntil(^BOOL { return delegate.loaded || delegate.failed; }, 10) && delegate.loaded && !delegate.failed;
        report("webkit-load", loaded, &failures);
        report("js-result-callback", loaded && evaluate(view, @"window.ottoProbeIdentity='preserved'; window.ottoProbeIdentity", @"preserved"), &failures);
        WKWebView *identity = view;
        [view removeFromSuperview];
        [detached.contentView addSubview:view];
        report("detach-same-webview-and-dom", view == identity && view.superview == detached.contentView && evaluate(view, @"window.ottoProbeIdentity", @"preserved"), &failures);
        [view removeFromSuperview];
        [host.contentView addSubview:view];
        report("return-same-webview-and-dom", view == identity && view.superview == host.contentView && evaluate(view, @"window.ottoProbeIdentity", @"preserved"), &failures);
        report("room-nonpersistent-store", !view.configuration.websiteDataStore.persistent, &failures);
        report("room-no-injected-bridge", evaluate(view, @"[typeof window.go,typeof window.runtime,typeof window.webkit?.messageHandlers?.otto].join(',')", @"undefined,undefined,undefined"), &failures);
        NSRunningApplication *frontmost = NSWorkspace.sharedWorkspace.frontmostApplication;
        OttoProbePanel *panel = [[OttoProbePanel alloc] initWithContentRect:NSMakeRect(0, 0, 160, 80) styleMask:NSWindowStyleMaskBorderless | NSWindowStyleMaskNonactivatingPanel backing:NSBackingStoreBuffered defer:NO];
        panel.releasedWhenClosed = NO;
        panel.floatingPanel = YES;
        panel.hidesOnDeactivate = NO;
        panel.level = NSStatusWindowLevel;
        panel.collectionBehavior = NSWindowCollectionBehaviorCanJoinAllSpaces | NSWindowCollectionBehaviorFullScreenAuxiliary | NSWindowCollectionBehaviorIgnoresCycle;
        report("nonactivating-panel-configuration", [panel canBecomeKeyWindow] && ![panel canBecomeMainWindow] && (panel.styleMask & NSWindowStyleMaskNonactivatingPanel) != 0, &failures);
        [panel orderFrontRegardless];
        [panel makeKeyWindow];
        report("panel-becomes-key", pumpUntil(^BOOL { return panel.keyWindow; }, 1), &failures);
        report("panel-keeps-frontmost-application", frontmost != nil && [NSWorkspace.sharedWorkspace.frontmostApplication isEqual:frontmost], &failures);
        [panel orderOut:nil];
        NSStatusItem *item = [NSStatusBar.systemStatusBar statusItemWithLength:NSSquareStatusItemLength];
        report("native-status-item", item != nil && item.button != nil, &failures);
        [NSStatusBar.systemStatusBar removeStatusItem:item];
        [view stopLoading];
        view.navigationDelegate = nil;
        view.UIDelegate = nil;
        [view removeFromSuperview];
        [panel close];
        [detached close];
        [host close];
        printf("RESULT failures=%d; scope=standalone-AppKit-only; Wails-integration=UNPROVEN\n", failures);
        return failures == 0 ? 0 : 1;
    }
}
