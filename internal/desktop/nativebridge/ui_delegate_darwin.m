//go:build darwin && cgo

// Callbacks follow Wry0.57 class/wry_web_view_ui_delegate.rs100-167.
// Copyright 2020-2024 Tauri Programme within The Commons Conservancy.
// SPDX-License-Identifier: Apache-2.0 OR MIT
#import "ui_delegate_darwin.h"
#import <objc/runtime.h>

@implementation OttoSourceUIDelegate
-(void)webView:(WKWebView*)view requestMediaCapturePermissionForOrigin:(WKSecurityOrigin*)origin initiatedByFrame:(WKFrameInfo*)frame type:(WKMediaCaptureType)type decisionHandler:(void(^)(WKPermissionDecision))handler{@autoreleasepool{
 // Source builders install no permission handler, so WebKit's decision is
 // Grant for all capture kinds. This does not grant macOS microphone/camera
 // permission, start capture or bypass a user's platform privacy decision.
 handler(NSThread.isMainThread&&view.window?WKPermissionDecisionGrant:WKPermissionDecisionDeny);
}}
-(void)webView:(WKWebView*)view runOpenPanelWithParameters:(WKOpenPanelParameters*)parameters initiatedByFrame:(WKFrameInfo*)frame completionHandler:(void(^)(NSArray<NSURL*>*))handler{@autoreleasepool{
 if(!NSThread.isMainThread||!view.window){handler(nil);return;}
 // Preserve the delegate across the nested modal loop. Closing the owned
 // view during that loop must cancel rather than publish stale selections.
 __attribute__((objc_precise_lifetime)) OttoSourceUIDelegate *live=self;
 NSOpenPanel *panel=[NSOpenPanel openPanel];panel.canChooseFiles=YES;
 panel.allowsMultipleSelection=parameters.allowsMultipleSelection;
 panel.canChooseDirectories=parameters.allowsDirectories;
 NSModalResponse result=[panel runModal];
 handler(live&&view.window&&result==NSModalResponseOK?panel.URLs:nil);
}}
@end

@interface OttoPrimarySourceUIDelegate : OttoSourceUIDelegate
@property(weak)id<WKUIDelegate> original;
@property(weak)WKWebView *view;
@end
@implementation OttoPrimarySourceUIDelegate
-(BOOL)respondsToSelector:(SEL)selector{return [super respondsToSelector:selector]||[self.original respondsToSelector:selector];}
-(id)forwardingTargetForSelector:(SEL)selector{return [self.original respondsToSelector:selector]?self.original:[super forwardingTargetForSelector:selector];}
-(void)webView:(WKWebView*)view requestMediaCapturePermissionForOrigin:(WKSecurityOrigin*)origin initiatedByFrame:(WKFrameInfo*)frame type:(WKMediaCaptureType)type decisionHandler:(void(^)(WKPermissionDecision))handler{
 if(view!=self.view){handler(WKPermissionDecisionDeny);return;}
 [super webView:view requestMediaCapturePermissionForOrigin:origin initiatedByFrame:frame type:type decisionHandler:handler];
}
-(void)webView:(WKWebView*)view runOpenPanelWithParameters:(WKOpenPanelParameters*)parameters initiatedByFrame:(WKFrameInfo*)frame completionHandler:(void(^)(NSArray<NSURL*>*))handler{
 id<WKUIDelegate> original=self.original;
 if([original respondsToSelector:_cmd]){[original webView:view runOpenPanelWithParameters:parameters initiatedByFrame:frame completionHandler:handler];return;}
 [super webView:view runOpenPanelWithParameters:parameters initiatedByFrame:frame completionHandler:handler];
}
@end
static const void *ottoPrimarySourceUIDelegateKey=&ottoPrimarySourceUIDelegateKey;
BOOL OttoInstallSourceUIDelegate(WKWebView *view){@autoreleasepool{
 if(!NSThread.isMainThread||!view||!view.window)return NO;
 OttoPrimarySourceUIDelegate *proxy=objc_getAssociatedObject(view,ottoPrimarySourceUIDelegateKey);
 if(!proxy){proxy=[OttoPrimarySourceUIDelegate new];proxy.view=view;objc_setAssociatedObject(view,ottoPrimarySourceUIDelegateKey,proxy,OBJC_ASSOCIATION_RETAIN_NONATOMIC);}
 if(view.UIDelegate!=proxy)proxy.original=view.UIDelegate;
 view.UIDelegate=proxy;
 return YES;
}}
