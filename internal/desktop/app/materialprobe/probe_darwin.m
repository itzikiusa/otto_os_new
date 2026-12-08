//go:build darwin && cgo && otto_material_probe

// Compile the exact adjacent production hook, not a copied test implementation.
// Include the exact callback implementation now required by that hook.
#include "../../nativebridge/ui_delegate_darwin.m"
#include "../shell_darwin.m"

static NSUInteger materialCount(NSWindow *window){
 NSUInteger count=0;
 for(NSView *child in window.contentView.subviews)if([child isKindOfClass:NSVisualEffectView.class])count++;
 return count;
}
static NSVisualEffectView *firstMaterial(NSWindow *window){
 for(NSView *child in window.contentView.subviews)if([child isKindOfClass:NSVisualEffectView.class])return (NSVisualEffectView*)child;
 return nil;
}
int otto_primary_material_probe(void){@autoreleasepool{
 if(!NSThread.isMainThread)return 0;
 [NSApplication sharedApplication];
 NSWindow *window=[[NSWindow alloc]initWithContentRect:NSMakeRect(0,0,160,100) styleMask:NSWindowStyleMaskTitled backing:NSBackingStoreBuffered defer:NO];
 window.releasedWhenClosed=NO;
 WKWebViewConfiguration *configuration=[WKWebViewConfiguration new];
 WKUserScript *script=[[WKUserScript alloc]initWithSource:@"window.__privateMaterialProbe=true;" injectionTime:WKUserScriptInjectionTimeAtDocumentStart forMainFrameOnly:YES];
 [configuration.userContentController addUserScript:script];
 WKWebView *view=[[WKWebView alloc]initWithFrame:window.contentView.bounds configuration:configuration];
 [window.contentView addSubview:view];
 NSVisualEffectView *wails=[[NSVisualEffectView alloc]initWithFrame:window.contentView.bounds];
 wails.blendingMode=NSVisualEffectBlendingModeBehindWindow;wails.state=NSVisualEffectStateActive;
 [window.contentView addSubview:wails positioned:NSWindowBelow relativeTo:view];
 NSArray *scripts=[view.configuration.userContentController.userScripts copy];
 int mask=0;
 if(otto_app_prepare_native((__bridge void*)window,(__bridge void*)view)&&materialCount(window)==1&&firstMaterial(window)==wails)mask|=1;
 if(wails.material==NSVisualEffectMaterialSidebar&&wails.blendingMode==NSVisualEffectBlendingModeBehindWindow&&wails.state==NSVisualEffectStateFollowsWindowActiveState)mask|=2;
 if(otto_app_prepare_native((__bridge void*)window,(__bridge void*)view)&&materialCount(window)==1&&firstMaterial(window)==wails)mask|=4;
 [wails removeFromSuperview];
 if(otto_app_prepare_native((__bridge void*)window,(__bridge void*)view)&&materialCount(window)==1&&firstMaterial(window)!=wails)mask|=8;
 if(view.window==window&&[window.contentView.subviews containsObject:view])mask|=16;
 if(otto_app_prepare_native((__bridge void*)window,NULL)==0&&otto_app_prepare_native(NULL,(__bridge void*)view)==0)mask|=32;
 if(NSEqualRects(firstMaterial(window).frame,window.contentView.bounds))mask|=64;
 if([scripts isEqualToArray:view.configuration.userContentController.userScripts])mask|=128;
 [view stopLoading];[view removeFromSuperview];[window close];
 return mask;
}}
