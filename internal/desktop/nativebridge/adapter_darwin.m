//go:build darwin && cgo

#import <Cocoa/Cocoa.h>
#import <WebKit/WebKit.h>
#include <stdint.h>
#include <stdlib.h>

extern uint64_t ottoAdapterBootstrap(uintptr_t owner, uint64_t id, uint64_t generation, int mainFrame, char *url, char *frameOrigin, char *label, char *origin);
extern void ottoAdapterRequest(uintptr_t owner, uint64_t id, uint64_t generation, int mainFrame, char *url, char *origin, char *raw);
extern void ottoAdapterRevoke(uintptr_t owner, uint64_t id, uint64_t generation);
extern void ottoAdapterRejected(uintptr_t owner, uint64_t id, char *reason);
extern void ottoAdapterClosed(uintptr_t owner);
extern char *ottoAdapterContext(uintptr_t owner,uint64_t id,uint64_t generation);

static NSString *literal(id value) {
    NSData *data = [NSJSONSerialization dataWithJSONObject:value options:NSJSONWritingFragmentsAllowed error:nil];
    return data ? [[NSString alloc] initWithData:data encoding:NSUTF8StringEncoding] : nil;
}
static NSString *originForURL(NSURL *url) {
    if (url == nil) return nil;
    NSURLComponents *parts = [NSURLComponents componentsWithURL:url resolvingAgainstBaseURL:NO];
    if (!parts || parts.user || parts.password || !parts.scheme || !parts.host) return nil;
    return [NSString stringWithFormat:@"%@://%@%@",parts.scheme,parts.host,parts.port ? [@":" stringByAppendingString:parts.port.stringValue] : @""];
}
static NSString *originForFrame(WKFrameInfo *frame) {
    WKSecurityOrigin *origin = frame.securityOrigin;
    if (!origin.protocol || !origin.host) return nil;
    return [NSString stringWithFormat:@"%@://%@%@",origin.protocol,origin.host,origin.port ? [NSString stringWithFormat:@":%ld",(long)origin.port] : @""];
}
static NSString *documentURL(NSURL *url) {
    if (!url) return nil;
    NSURLComponents *parts = [NSURLComponents componentsWithURL:url resolvingAgainstBaseURL:NO];
    parts.fragment = nil;
    return parts.string;
}

@interface OttoNativeAttachment : NSObject <WKScriptMessageHandler>
@property(nonatomic) uintptr_t owner;
@property(nonatomic) uint64_t identifier;
@property(nonatomic) uint64_t generation;
@property(nonatomic, weak) NSWindow *window;
@property(nonatomic, weak) WKWebView *view;
@property(nonatomic, copy) NSString *label;
@property(nonatomic, copy) NSString *origin;
@property(nonatomic, copy) NSString *token;
@property(nonatomic, copy) NSString *lastDocumentURL;
@property(nonatomic, strong) WKUserScript *script;
@property(nonatomic) BOOL handlerInstalled;
@property(nonatomic) BOOL observing;
@property(nonatomic) BOOL closed;
- (void)close;
- (BOOL)local;
@end
static NSMutableDictionary<NSString *,OttoNativeAttachment *> *attachments;
static NSString *key(uintptr_t owner,uint64_t identifier) { return [NSString stringWithFormat:@"%llu:%llu",(unsigned long long)owner,(unsigned long long)identifier]; }

@implementation OttoNativeAttachment
- (BOOL)local {@autoreleasepool{ return self.view != nil && [originForURL(self.view.URL) isEqualToString:self.origin]; }}
- (void)reject:(const char *)reason {@autoreleasepool{
    if (!self.closed && self.owner) ottoAdapterRejected(self.owner,self.identifier,(char *)reason);
}}
- (void)observeValueForKeyPath:(NSString *)path ofObject:(id)object change:(NSDictionary *)change context:(void *)context {@autoreleasepool{
    if (self.closed || object != self.view || ![path isEqualToString:@"URL"]) return;
    NSString *next = documentURL(self.view.URL);
    BOOL same = next == self.lastDocumentURL || [next isEqualToString:self.lastDocumentURL];
    self.lastDocumentURL = next;
    if (!same && self.generation) {
        // Native committed URL changes revoke prior document work. Hash-only
        // SPA routing leaves the lease intact. Same-URL reload is fenced by
        // the subsequent document-start bootstrap and native nonce instead.
        ottoAdapterRevoke(self.owner,self.identifier,self.generation);
        self.generation = 0;
        self.token = nil;
    }
}}
- (void)userContentController:(WKUserContentController *)controller didReceiveScriptMessage:(WKScriptMessage *)message {@autoreleasepool{
    if (self.closed || !self.owner) return;
    if (message.webView != self.view) { [self reject:"wrong-native-view"]; return; }
    if (!message.frameInfo.mainFrame) { [self reject:"subframe"]; return; }
    NSString *frameOrigin = originForFrame(message.frameInfo);
    if (![self local] || ![frameOrigin isEqualToString:self.origin]) {
        [self reject:"nonlocal-origin"];
        // Never settle a main-frame promise using a subframe's supplied ID.
        [self.view evaluateJavaScript:@"window.__OTTO_NATIVE__?._denied('Native origin is not authorized')" completionHandler:nil];
        return;
    }
    if (![message.body isKindOfClass:NSDictionary.class]) { [self reject:"malformed-envelope"]; return; }
    NSDictionary *body = message.body;
    NSString *kind = [body[@"kind"] isKindOfClass:NSString.class] ? body[@"kind"] : nil;
    if ([kind isEqualToString:@"bootstrap"]) {
        uint64_t generation = ottoAdapterBootstrap(self.owner,self.identifier,self.generation,1,(char *)self.view.URL.absoluteString.UTF8String,(char *)frameOrigin.UTF8String,(char *)self.label.UTF8String,(char *)self.origin.UTF8String);
        if (!generation) { [self reject:"bootstrap-rejected"]; return; }
        self.generation = generation;
        self.token = NSUUID.UUID.UUIDString;
        char *rawContext=ottoAdapterContext(self.owner,self.identifier,self.generation);
        if(!rawContext){[self reject:"native-context-unavailable"];return;}
        NSString *metadata=[NSString stringWithUTF8String:rawContext];free(rawContext);
        NSString *script = [NSString stringWithFormat:@"window.__OTTO_NATIVE__?._ready(%@,%@)",literal(self.token),metadata];
        [self.view evaluateJavaScript:script completionHandler:nil];
        return;
    }
    if (![kind isEqualToString:@"request"] || !self.generation || !self.token || ![body[@"token"] isKindOfClass:NSString.class] || ![body[@"token"] isEqual:self.token]) {
        [self reject:"stale-or-malformed-request"]; return;
    }
    NSData *data = [NSJSONSerialization dataWithJSONObject:body options:0 error:nil];
    if (!data) { [self reject:"malformed-json"]; return; }
    NSString *raw = [[NSString alloc] initWithData:data encoding:NSUTF8StringEncoding];
    ottoAdapterRequest(self.owner,self.identifier,self.generation,1,(char *)self.view.URL.absoluteString.UTF8String,(char *)frameOrigin.UTF8String,(char *)raw.UTF8String);
}}
- (void)close {@autoreleasepool{
    if (self.closed) return;
    self.closed = YES;
    WKWebView *view = self.view;
    if (view) {
        [view evaluateJavaScript:@"window.__OTTO_NATIVE__?._closed()" completionHandler:nil];
        if (self.observing) { @try { [view removeObserver:self forKeyPath:@"URL"]; } @catch (NSException *exception) {} }
        WKUserContentController *controller = view.configuration.userContentController;
        if (self.handlerInstalled) [controller removeScriptMessageHandlerForName:@"otto"];
        // WKUserContentController has no remove-one-user-script API. Preserve
        // every original Wails/other-owner script object and its ordering.
        if (self.script) {
            NSArray<WKUserScript *> *scripts = controller.userScripts;
            [controller removeAllUserScripts];
            for (WKUserScript *script in scripts) if (script != self.script) [controller addUserScript:script];
        }
    }
    self.owner = 0;
    self.generation = 0;
    self.token = nil;
    self.script = nil;
    self.view = nil;
    self.window = nil;
}}
@end

int otto_adapter_attach(uintptr_t owner,uint64_t identifier,uint64_t generation,void *window,void *view,const char *label,const char *origin,const char *script) {@autoreleasepool{
    if (!NSThread.isMainThread || !window || !view) return 0;
    NSWindow *ns = (__bridge NSWindow *)window;
    WKWebView *wk = (__bridge WKWebView *)view;
    if (![ns isKindOfClass:NSWindow.class] || ![wk isKindOfClass:WKWebView.class] || wk.window != ns) return 0;
    if (!attachments) attachments = [NSMutableDictionary dictionary];
    NSString *identifierKey = key(owner,identifier);
    if (attachments[identifierKey]) return 0;
    OttoNativeAttachment *state = [[OttoNativeAttachment alloc] init];
    state.owner = owner; state.identifier = identifier; state.generation = generation;
    state.window = ns; state.view = wk;
    state.label = [NSString stringWithUTF8String:label]; state.origin = [NSString stringWithUTF8String:origin];
    state.lastDocumentURL = documentURL(wk.URL);
    NSString *source = [NSString stringWithUTF8String:script];
    @try {
        [wk.configuration.userContentController addScriptMessageHandler:state name:@"otto"];
        state.handlerInstalled = YES;
        state.script = [[WKUserScript alloc] initWithSource:source injectionTime:WKUserScriptInjectionTimeAtDocumentStart forMainFrameOnly:YES];
        [wk.configuration.userContentController addUserScript:state.script];
        [wk addObserver:state forKeyPath:@"URL" options:NSKeyValueObservingOptionNew context:NULL];
        state.observing = YES;
        attachments[identifierKey] = state;
        // The native-ready callback may occur after this document started;
        // bootstrap is idempotent and also installs in the current live page.
        if ([state local]) [wk evaluateJavaScript:source completionHandler:nil];
        return 1;
    } @catch (NSException *exception) {
        [state close];
        [attachments removeObjectForKey:identifierKey];
        return 0;
    }
}}

void otto_adapter_respond(uintptr_t owner,uint64_t identifier,uint64_t generation,const char *json) {@autoreleasepool{
    NSString *response = [NSString stringWithUTF8String:json];
    dispatch_async(dispatch_get_main_queue(), ^{@autoreleasepool{
        OttoNativeAttachment *state = attachments[key(owner,identifier)];
        if (!state || state.closed || state.generation != generation || !state.token || ![state local]) return;
        NSString *script = [NSString stringWithFormat:@"window.__OTTO_NATIVE__?._response(%@,%@)",literal(state.token),response];
        [state.view evaluateJavaScript:script completionHandler:nil];
    }});
}}
void otto_adapter_deliver(uintptr_t owner,uint64_t identifier,uint64_t generation,const char *name,const char *payload) {@autoreleasepool{
    NSString *eventName = [NSString stringWithUTF8String:name];
    NSString *eventPayload = [NSString stringWithUTF8String:payload];
    dispatch_async(dispatch_get_main_queue(), ^{@autoreleasepool{
        OttoNativeAttachment *state = attachments[key(owner,identifier)];
        if (!state || state.closed || state.generation != generation || !state.token || ![state local]) return;
        NSString *script = [NSString stringWithFormat:@"window.__OTTO_NATIVE__?._event(%@,%@,%@)",literal(state.token),literal(eventName),eventPayload];
        [state.view evaluateJavaScript:script completionHandler:nil];
    }});
}}
void otto_adapter_detach(uintptr_t owner,uint64_t identifier,uint64_t generation) {@autoreleasepool{
    void (^remove)(void) = ^{@autoreleasepool{
        NSString *identifierKey = key(owner,identifier);
        OttoNativeAttachment *state = attachments[identifierKey];
        if (!state || state.generation != generation) return;
        [state close];
        [attachments removeObjectForKey:identifierKey];
    }};
    if (NSThread.isMainThread) remove(); else dispatch_async(dispatch_get_main_queue(),remove);
}}
void otto_adapter_close(uintptr_t owner) {@autoreleasepool{
    void (^remove)(void) = ^{@autoreleasepool{
        for (NSString *identifierKey in attachments.allKeys) {
            OttoNativeAttachment *state = attachments[identifierKey];
            if (state.owner == owner) { [state close]; [attachments removeObjectForKey:identifierKey]; }
        }
        ottoAdapterClosed(owner);
    }};
    if (NSThread.isMainThread) remove(); else dispatch_async(dispatch_get_main_queue(),remove);
}}

extern void ottoAdapterWithNative(uintptr_t owner,uint64_t call,void *window,void *view);
void otto_adapter_with_native(uintptr_t owner,uint64_t identifier,uint64_t generation,uint64_t call){@autoreleasepool{
 void (^resolve)(void)=^{@autoreleasepool{
  OttoNativeAttachment *state=attachments[key(owner,identifier)];
  WKWebView *view=state.view;
  NSWindow *window=view.window; // Current parent; the initial window is stale after a move.
  if(!state||state.closed||state.generation!=generation||!state.token||![state local]||!window){
   ottoAdapterWithNative(owner,call,NULL,NULL);return;
  }
  ottoAdapterWithNative(owner,call,(__bridge void *)window,(__bridge void *)view);
 }};
 if(NSThread.isMainThread)resolve();else dispatch_async(dispatch_get_main_queue(),resolve);
}}

// Telemetry receipt capture uses the same actual attachment ownership as native
// calls, but transports only main-bundle metadata, never borrowed view pointers.
extern void ottoAdapterTelemetry(uintptr_t owner,uint64_t call,int valid,char *executable,char *bundle,int appBundle);
void otto_adapter_with_telemetry(uintptr_t owner,uint64_t identifier,uint64_t generation,uint64_t call){@autoreleasepool{
 void (^resolve)(void)=^{@autoreleasepool{
  OttoNativeAttachment *state=attachments[key(owner,identifier)];
  WKWebView *view=state.view;NSWindow *window=view.window;
  if(!state||state.closed||state.generation!=generation||!state.token||![state local]||!window){
   ottoAdapterTelemetry(owner,call,0,NULL,NULL,0);return;
  }
  NSBundle *main=NSBundle.mainBundle;NSURL *exe=main.executableURL;NSURL *bundle=main.bundleURL;
  BOOL app=bundle&&[bundle.pathExtension.lowercaseString isEqualToString:@"app"];
  ottoAdapterTelemetry(owner,call,1,(char *)exe.path.UTF8String,(char *)bundle.path.UTF8String,app?1:0);
 }};
 if(NSThread.isMainThread)resolve();else dispatch_async(dispatch_get_main_queue(),resolve);
}}
