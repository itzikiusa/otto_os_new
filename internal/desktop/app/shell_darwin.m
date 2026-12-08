//go:build darwin && cgo

#import <Cocoa/Cocoa.h>
#import <WebKit/WebKit.h>
#import "../nativebridge/ui_delegate_darwin.h"

int otto_app_prepare_native(void *window,void *view){@autoreleasepool{
 if(!NSThread.isMainThread||!window||!view)return 0;
 NSWindow *nativeWindow=(__bridge NSWindow*)window;
 WKWebView *web=(__bridge WKWebView*)view;
 if(![nativeWindow isKindOfClass:NSWindow.class]||![web isKindOfClass:WKWebView.class]||web.window!=nativeWindow)return 0;
 @try{
  if(!OttoInstallSourceUIDelegate(web))return 0;
  // Source config applies sidebar vibrancy behind the window; the actual SPA
  // keeps content opaque and exposes the material only on its chrome.
  // Wails WindowIsTranslucent has already installed a full-window effect
  // below this WebView. Configure that surface instead of adding a second
  // backdrop compositor. The fallback also supports a non-translucent host.
  NSVisualEffectView *material=nil;
  for(NSView *child in nativeWindow.contentView.subviews){
   if([child isKindOfClass:NSVisualEffectView.class]){material=(NSVisualEffectView*)child;break;}
  }
  if(!material){
   material=[[NSVisualEffectView alloc]initWithFrame:nativeWindow.contentView.bounds];
   [nativeWindow.contentView addSubview:material positioned:NSWindowBelow relativeTo:web];
  }
  material.material=NSVisualEffectMaterialSidebar;material.blendingMode=NSVisualEffectBlendingModeBehindWindow;material.state=NSVisualEffectStateFollowsWindowActiveState;
  material.autoresizingMask=NSViewWidthSizable|NSViewHeightSizable;
  if(@available(macOS 14.0,*))web.configuration.preferences.inactiveSchedulingPolicy=WKInactiveSchedulingPolicyNone;
  return 1;
 }@catch(NSException *exception){return 0;}
}}
