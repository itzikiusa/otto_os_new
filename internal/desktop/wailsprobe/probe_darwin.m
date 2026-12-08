//go:build darwin && cgo && otto_native_probe

#import <Cocoa/Cocoa.h>
#import <WebKit/WebKit.h>
#include <string.h>

extern void ottoWailsReport(char *name, int passed);
static void report(const char *name, BOOL passed) { ottoWailsReport((char *)name, passed ? 1 : 0); }

@interface OttoWailsProbe : NSObject <WKURLSchemeHandler, WKScriptMessageHandler, WKNavigationDelegate, WKUIDelegate>
@property(nonatomic, weak) NSWindow *primary;
@property(nonatomic, weak) WKWebView *wailsView;
@property(nonatomic, strong) NSWindow *companion;
@property(nonatomic, strong) WKWebView *local;
@property(nonatomic, strong) WKWebView *remote;
@property(nonatomic, copy) NSString *remoteURL;
@property(nonatomic) BOOL localLoaded;
@property(nonatomic) BOOL remoteLoaded;
@property(nonatomic) BOOL localMessage;
@property(nonatomic) BOOL iframeDenied;
@property(nonatomic) BOOL started;
@property(nonatomic) BOOL finished;
- (void)start;
- (void)finish;
- (void)advance;
@end

static OttoWailsProbe *activeProbe;

@implementation OttoWailsProbe
- (void)webView:(WKWebView *)view startURLSchemeTask:(id<WKURLSchemeTask>)task {
    NSURL *url = task.request.URL;
    if (![url.absoluteString isEqualToString:@"otto-probe://local/index.html"]) {
        [task didFailWithError:[NSError errorWithDomain:@"OttoProbe" code:1 userInfo:nil]];
        return;
    }
    NSString *html = @"<!doctype html><title>trusted-secondary-probe</title><script>window.ottoIdentity='same-dom';window.addEventListener('otto-probe:targeted',e=>window.ottoReply=e.detail);window.webkit.messageHandlers.otto.postMessage('ping')</script><iframe srcdoc=\"&lt;script&gt;window.webkit.messageHandlers.otto.postMessage('iframe-attempt')&lt;/script&gt;\"></iframe>";
    NSData *data = [html dataUsingEncoding:NSUTF8StringEncoding];
    [task didReceiveResponse:[[NSURLResponse alloc] initWithURL:url MIMEType:@"text/html" expectedContentLength:data.length textEncodingName:@"utf-8"]];
    [task didReceiveData:data];
    [task didFinish];
}
- (void)webView:(WKWebView *)view stopURLSchemeTask:(id<WKURLSchemeTask>)task {}

- (void)userContentController:(WKUserContentController *)controller didReceiveScriptMessage:(WKScriptMessage *)message {
    if (self.finished) return;
    WKSecurityOrigin *origin = message.frameInfo.securityOrigin;
    if (message.webView == self.local && !message.frameInfo.mainFrame) {
        // Real subframe IPC reaches this handler but is rejected before dispatch.
        report("secondary-bridge-denies-subframe", YES);
        self.iframeDenied = YES;
        [self advance];
        return;
    }
    // Identity comes from WebKit, never a label supplied in message.body.
    BOOL valid = message.webView == self.local && message.frameInfo.mainFrame &&
        [origin.protocol isEqualToString:@"otto-probe"] && [origin.host isEqualToString:@"local"] &&
        [message.body isKindOfClass:NSString.class] && [message.body isEqual:@"ping"];
    report("secondary-bridge-native-caller-identity", valid);
    if (!valid) { [self finish]; return; }
    self.localMessage = YES;
    // Only this specific native view receives this event. The remote view is
    // neither registered with Wails nor a subscriber to this custom bridge.
    [self.local evaluateJavaScript:@"window.dispatchEvent(new CustomEvent('otto-probe:targeted',{detail:'local-owner'}))" completionHandler:nil];
    [self advance];
}

- (void)webView:(WKWebView *)view decidePolicyForNavigationAction:(WKNavigationAction *)action decisionHandler:(void (^)(WKNavigationActionPolicy))handler {
    NSString *allowed = view == self.local ? @"otto-probe://local/index.html" : self.remoteURL;
    // Only the controlled trusted fixture can create a srcdoc test subframe.
    BOOL testSubframe = view == self.local && !action.targetFrame.mainFrame && [action.request.URL.absoluteString isEqualToString:@"about:srcdoc"];
    handler(([action.request.URL.absoluteString isEqualToString:allowed] && action.targetFrame.mainFrame) || testSubframe ? WKNavigationActionPolicyAllow : WKNavigationActionPolicyCancel);
}
- (WKWebView *)webView:(WKWebView *)view createWebViewWithConfiguration:(WKWebViewConfiguration *)configuration forNavigationAction:(WKNavigationAction *)action windowFeatures:(WKWindowFeatures *)features { return nil; }
- (void)webView:(WKWebView *)view didFinishNavigation:(WKNavigation *)navigation {
    if (view == self.local) self.localLoaded = YES;
    if (view == self.remote) self.remoteLoaded = YES;
    [self advance];
}
- (void)webView:(WKWebView *)view didFailNavigation:(WKNavigation *)navigation withError:(NSError *)error {
    if (!self.finished) { report("secondary-navigation", NO); [self finish]; }
}
- (void)webView:(WKWebView *)view didFailProvisionalNavigation:(WKNavigation *)navigation withError:(NSError *)error {
    if (!self.finished) { report("secondary-provisional-navigation", NO); [self finish]; }
}
- (void)webViewWebContentProcessDidTerminate:(WKWebView *)view {
    if (!self.finished) { report("secondary-webprocess-alive", NO); [self finish]; }
}

- (void)start {
    report("native-ready-main-thread-and-wails-handles", NSThread.isMainThread && self.primary != nil && self.wailsView != nil && self.wailsView.window == self.primary);
    if (!NSThread.isMainThread || !self.primary || !self.wailsView) { [self finish]; return; }
    self.companion = [[NSWindow alloc] initWithContentRect:NSMakeRect(40,40,320,240) styleMask:NSWindowStyleMaskTitled backing:NSBackingStoreBuffered defer:NO];
    self.companion.releasedWhenClosed = NO;
    WKWebViewConfiguration *trusted = [[WKWebViewConfiguration alloc] init];
    trusted.websiteDataStore = [WKWebsiteDataStore nonPersistentDataStore];
    [trusted setURLSchemeHandler:self forURLScheme:@"otto-probe"];
    [trusted.userContentController addScriptMessageHandler:self name:@"otto"];
    self.local = [[WKWebView alloc] initWithFrame:NSMakeRect(0,0,240,160) configuration:trusted];
    self.local.navigationDelegate = self;
    self.local.UIDelegate = self;
    [self.primary.contentView addSubview:self.local];
    WKWebViewConfiguration *untrusted = [[WKWebViewConfiguration alloc] init];
    untrusted.websiteDataStore = [WKWebsiteDataStore nonPersistentDataStore];
    // Fresh user-content controller, no Wails runtime, handlers, or opener.
    self.remote = [[WKWebView alloc] initWithFrame:NSMakeRect(0,0,240,160) configuration:untrusted];
    self.remote.navigationDelegate = self;
    self.remote.UIDelegate = self;
    [self.companion.contentView addSubview:self.remote];
    [self.local loadRequest:[NSURLRequest requestWithURL:[NSURL URLWithString:@"otto-probe://local/index.html"]]];
    [self.remote loadRequest:[NSURLRequest requestWithURL:[NSURL URLWithString:self.remoteURL]]];
    __weak OttoWailsProbe *weakSelf = self;
    dispatch_after(dispatch_time(DISPATCH_TIME_NOW, 15*NSEC_PER_SEC), dispatch_get_main_queue(), ^{
        OttoWailsProbe *owner = weakSelf;
        if (owner && !owner.finished) { report("native-integration-watchdog", NO); [owner finish]; }
    });
}

- (void)check:(WKWebView *)view script:(NSString *)script expected:(NSString *)expected name:(const char *)name then:(void (^)(void))next {
    if (self.finished) return;
    [view evaluateJavaScript:script completionHandler:^(id value, NSError *error) {
        if (self.finished) return;
        report(name, error == nil && [value isKindOfClass:NSString.class] && [value isEqual:expected]);
        next();
    }];
}

- (void)advance {
    if (self.finished || self.started || !self.localLoaded || !self.remoteLoaded || !self.localMessage || !self.iframeDenied) return;
    self.started = YES;
    report("wails-and-secondary-simultaneous-native-parent", self.local.window == self.primary && self.wailsView.window == self.primary && self.remote.window == self.companion);
    [self check:self.local script:@"window.ottoIdentity+','+window.ottoReply" expected:@"same-dom,local-owner" name:"secondary-targeted-reply" then:^{
        WKWebView *identity = self.local;
        [self.local removeFromSuperview];
        [self.companion.contentView addSubview:self.local];
        report("actual-wails-detach-native-identity", identity == self.local && self.local.window == self.companion);
        [self check:self.local script:@"window.ottoIdentity" expected:@"same-dom" name:"actual-wails-detach-dom-identity" then:^{
            [self.local removeFromSuperview];
            [self.primary.contentView addSubview:self.local];
            report("actual-wails-return-native-parent", self.local.window == self.primary);
            [self check:self.local script:@"window.ottoIdentity" expected:@"same-dom" name:"actual-wails-return-dom-identity" then:^{
                report("remote-nonpersistent-separate-store", !self.remote.configuration.websiteDataStore.persistent && self.remote.configuration.websiteDataStore != self.local.configuration.websiteDataStore);
                [self check:self.remote script:@"[typeof window.go,typeof window.runtime,typeof window.webkit?.messageHandlers?.otto,typeof window.ottoReply,typeof window._wails,typeof window.webkit?.messageHandlers?.external].join(',')" expected:@"undefined,undefined,undefined,undefined,undefined,undefined" name:"remote-no-bindings-no-targeted-event" then:^{
                    [self finish];
                }];
            }];
        }];
    }];
}

- (void)finish {
    if (self.finished) return;
    self.finished = YES;
    [self.local stopLoading];
    [self.remote stopLoading];
    [self.local.configuration.userContentController removeScriptMessageHandlerForName:@"otto"];
    self.local.navigationDelegate = nil;
    self.local.UIDelegate = nil;
    self.remote.navigationDelegate = nil;
    self.remote.UIDelegate = nil;
    [self.local removeFromSuperview];
    [self.remote removeFromSuperview];
    [self.companion close];
    self.local = nil;
    self.remote = nil;
    self.companion = nil;
    report("secondary-cleanup-keeps-wails-primary", self.primary != nil && self.wailsView != nil && self.wailsView.window == self.primary);
    report("native-complete", YES);
    activeProbe = nil;
}
@end

void otto_wails_start(void *window, void *webview, const char *remoteURL) {
    // The pinned native-ready hook is the sole source of these borrowed objects.
    // Do not retain/release them or overwrite Wails' delegates/configuration.
    OttoWailsProbe *probe = [[OttoWailsProbe alloc] init];
    probe.primary = (__bridge NSWindow *)window;
    probe.wailsView = (__bridge WKWebView *)webview;
    probe.remoteURL = [NSString stringWithUTF8String:remoteURL];
    activeProbe = probe;
    dispatch_async(dispatch_get_main_queue(), ^{ [probe start]; });
}
