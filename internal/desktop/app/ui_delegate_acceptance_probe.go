//go:build darwin && cgo && otto_desktop_ui_delegate_probe

package app

/*
#cgo CFLAGS: -x objective-c -fobjc-arc -fblocks
#cgo LDFLAGS: -framework Cocoa -framework WebKit
#import <Cocoa/Cocoa.h>
#import <WebKit/WebKit.h>
#import <objc/runtime.h>
#import "../nativebridge/ui_delegate_darwin.h"
#include <stdio.h>

@interface OttoUIProbeParameters:NSObject
@property BOOL allowsMultipleSelection;
@property BOOL allowsDirectories;
@end
@implementation OttoUIProbeParameters @end
@interface OttoUIProbePanel:NSObject
@property BOOL canChooseFiles;
@property BOOL allowsMultipleSelection;
@property BOOL canChooseDirectories;
@property NSInteger modalResult;
@property NSUInteger modalCalls;
@property(weak)WKWebView *detachDuringModal;
@end
@implementation OttoUIProbePanel
-(NSInteger)runModal{self.modalCalls++;[self.detachDuringModal removeFromSuperview];return self.modalResult;}
-(NSArray<NSURL*>*)URLs{return @[[NSURL URLWithString:@"file:///otto-owned-UI-probe-selection"]];}
@end
@interface OttoUIProbeOriginal:NSObject<WKUIDelegate>
@property NSUInteger pickerCalls;
@end
@implementation OttoUIProbeOriginal
-(void)webView:(WKWebView*)view runOpenPanelWithParameters:(WKOpenPanelParameters*)parameters initiatedByFrame:(WKFrameInfo*)frame completionHandler:(void(^)(NSArray<NSURL*>*))handler{self.pickerCalls++;handler(nil);}
@end
static OttoUIProbePanel *ottoUIControlledPanel;
static id ottoUIProbeOpenPanel(id cls,SEL command){return ottoUIControlledPanel;}
static int ottoUIFailures;
static void ottoUICheck(const char *name,BOOL ok){printf("%s %s\n",ok?"PASS":"FAIL",name);fflush(stdout);if(!ok)ottoUIFailures++;}
static int ottoRunUIDelegateProbe(void *primaryView){@autoreleasepool{
 if(!NSThread.isMainThread)return -1;
 ottoUIFailures=0;
 WKWebView *primary=(__bridge WKWebView*)primaryView;
 ottoUICheck("actual-primary-Wails-UI-delegate-has-source-media-callback",primary&&[primary.UIDelegate isKindOfClass:OttoSourceUIDelegate.class]&&[primary.UIDelegate respondsToSelector:@selector(webView:requestMediaCapturePermissionForOrigin:initiatedByFrame:type:decisionHandler:)]);
 NSWindow *window=[[NSWindow alloc]initWithContentRect:NSMakeRect(0,0,200,150) styleMask:NSWindowStyleMaskTitled backing:NSBackingStoreBuffered defer:NO];window.releasedWhenClosed=NO;
 WKWebViewConfiguration *configuration=[WKWebViewConfiguration new];configuration.websiteDataStore=WKWebsiteDataStore.nonPersistentDataStore;
 WKWebView *view=[[WKWebView alloc]initWithFrame:window.contentView.bounds configuration:configuration];[window.contentView addSubview:view];
 OttoUIProbeParameters *parameters=[OttoUIProbeParameters new];parameters.allowsMultipleSelection=YES;parameters.allowsDirectories=YES;
 Method factory=class_getClassMethod(NSOpenPanel.class,@selector(openPanel));IMP previous=method_getImplementation(factory);
 ottoUIControlledPanel=[OttoUIProbePanel new];method_setImplementation(factory,(IMP)ottoUIProbeOpenPanel);
 @try{
  for(NSString *name in @[@"OttoSourceUIDelegate",@"OttoHostDocument",@"OttoPaneDocument"]){
   Class cls=NSClassFromString(name);id<WKUIDelegate> delegate=cls?[[cls alloc]init]:nil;
   __block BOOL media=NO,picked=NO,options=NO,canceled=NO,stale=NO;
   if([delegate isKindOfClass:OttoSourceUIDelegate.class]){
    [delegate webView:view requestMediaCapturePermissionForOrigin:nil initiatedByFrame:nil type:WKMediaCaptureTypeCameraAndMicrophone decisionHandler:^(WKPermissionDecision decision){media=decision==WKPermissionDecisionGrant;}];
    ottoUIControlledPanel.modalResult=NSModalResponseOK;
    [delegate webView:view runOpenPanelWithParameters:(WKOpenPanelParameters*)parameters initiatedByFrame:nil completionHandler:^(NSArray<NSURL*> *urls){picked=urls.count==1&&[urls[0].absoluteString isEqual:@"file:///otto-owned-UI-probe-selection"];}];
    options=ottoUIControlledPanel.canChooseFiles&&ottoUIControlledPanel.allowsMultipleSelection&&ottoUIControlledPanel.canChooseDirectories;
    ottoUIControlledPanel.modalResult=NSModalResponseCancel;
    [delegate webView:view runOpenPanelWithParameters:(WKOpenPanelParameters*)parameters initiatedByFrame:nil completionHandler:^(NSArray<NSURL*> *urls){canceled=urls==nil;}];
    ottoUIControlledPanel.modalResult=NSModalResponseOK;ottoUIControlledPanel.detachDuringModal=view;
    [delegate webView:view runOpenPanelWithParameters:(WKOpenPanelParameters*)parameters initiatedByFrame:nil completionHandler:^(NSArray<NSURL*> *urls){stale=urls==nil;}];
    ottoUIControlledPanel.detachDuringModal=nil;[window.contentView addSubview:view];
   }
   NSString *prefix=[@"source-UI-callbacks-" stringByAppendingString:name];
   ottoUICheck([prefix stringByAppendingString:@"-media-default-grant"].UTF8String,media);
   ottoUICheck([prefix stringByAppendingString:@"-picker-real-selected-URLs"].UTF8String,picked);
   ottoUICheck([prefix stringByAppendingString:@"-picker-multiple-and-directory-flags"].UTF8String,options);
   ottoUICheck([prefix stringByAppendingString:@"-picker-cancel-completes"].UTF8String,canceled);
   ottoUICheck([prefix stringByAppendingString:@"-detached-picker-cancels-stale-result"].UTF8String,stale);
  }
  __weak OttoUIProbeOriginal *weakOriginal=nil;
  @autoreleasepool{
  OttoUIProbeOriginal *original=[OttoUIProbeOriginal new];view.UIDelegate=original;
  BOOL installed=OttoInstallSourceUIDelegate(view);id<WKUIDelegate> proxy=view.UIDelegate;
  BOOL idempotent=OttoInstallSourceUIDelegate(view)&&view.UIDelegate==proxy;
  __block BOOL pickerForwarded=NO;
  [proxy webView:view runOpenPanelWithParameters:(WKOpenPanelParameters*)parameters initiatedByFrame:nil completionHandler:^(NSArray<NSURL*> *urls){pickerForwarded=urls==nil;}];
  ottoUICheck("source-primary-UI-proxy-preserves-existing-Wails-upload-delegate",installed&&original.pickerCalls==1&&pickerForwarded);
  ottoUICheck("source-primary-UI-proxy-install-is-idempotent",idempotent);
  weakOriginal=original;original=nil;
  }
  ottoUICheck("source-primary-UI-proxy-does-not-retain-Wails-context-cycle",weakOriginal==nil);
 }@finally{
  method_setImplementation(factory,previous);ottoUIControlledPanel=nil;
  view.UIDelegate=nil;[view removeFromSuperview];[window close];
 }
 return ottoUIFailures;
}}
*/
import "C"

import (
	"fmt"
	"unsafe"
)

// RunNativeUIDelegateProbe is a root-only, explicit main-thread fixture. It
// never starts capture, loads an URL, opens a real picker, requests TCC, or
// installs global hooks. No fixture success substitutes for physical media use.
func RunNativeUIDelegateProbe(primaryView unsafe.Pointer) error {
	failures := int(C.ottoRunUIDelegateProbe(primaryView))
	if failures != 0 {
		return fmt.Errorf("native source UI callback assertions failed: %d", failures)
	}
	return nil
}
