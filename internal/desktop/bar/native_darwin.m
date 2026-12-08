//go:build darwin && cgo
#import <Cocoa/Cocoa.h>
#import <WebKit/WebKit.h>
#include <stdint.h>
#include <stdlib.h>
extern int ottoBarAllowed(uint64_t,uint64_t);
extern void ottoBarComplete(uint64_t,uint64_t,char*,char*);
extern char *ottoBarObserve(uint64_t,uint64_t,void*,void*);

@interface OttoBarOwner:NSObject
@property uint64_t owner;
@property(weak)NSPanel *panel;
@property(weak)WKWebView *view;
@end
@implementation OttoBarOwner @end
static NSMutableDictionary<NSNumber*,OttoBarOwner*> *owners;
static OttoBarOwner *stateFor(uint64_t owner,BOOL create){
 if(!owners&&create)owners=[NSMutableDictionary dictionary];
 OttoBarOwner *state=owners[@(owner)];if(!state&&create){state=[OttoBarOwner new];state.owner=owner;owners[@(owner)]=state;}return state;
}
static double desktopTop(void){return NSScreen.screens.count?NSMaxY(NSScreen.screens.firstObject.frame):0;}
static BOOL validPanel(OttoBarOwner *state){
 NSPanel *panel=state.panel;WKWebView *view=state.view;
 return state.owner&&panel&&view&&[panel isKindOfClass:NSPanel.class]&&[view isKindOfClass:WKWebView.class]&&view.window==panel&&(panel.styleMask&NSWindowStyleMaskNonactivatingPanel);
}
static void glass(OttoBarOwner *state,double radius){
 NSView *content=state.panel.contentView;NSVisualEffectView *effect=nil;
 for(NSView *child in content.subviews)if([child isKindOfClass:NSVisualEffectView.class]){effect=(NSVisualEffectView*)child;break;}
 if(!effect){effect=[[NSVisualEffectView alloc]initWithFrame:content.bounds];effect.autoresizingMask=NSViewWidthSizable|NSViewHeightSizable;[content addSubview:effect positioned:NSWindowBelow relativeTo:state.view];}
 effect.material=NSVisualEffectMaterialHUDWindow;effect.blendingMode=NSVisualEffectBlendingModeBehindWindow;effect.state=NSVisualEffectStateActive;
 content.wantsLayer=YES;content.layer.cornerRadius=radius;content.layer.masksToBounds=YES;
}
int otto_bar_bind(uint64_t owner,void *rawWindow,void *rawView){@autoreleasepool{
 if(!NSThread.isMainThread||!rawWindow||!rawView)return 0;
 NSPanel *panel=(__bridge NSPanel*)rawWindow;WKWebView *view=(__bridge WKWebView*)rawView;
 if(![panel isKindOfClass:NSPanel.class]||![view isKindOfClass:WKWebView.class]||view.window!=panel||!(panel.styleMask&NSWindowStyleMaskNonactivatingPanel))return 0;
 OttoBarOwner *state=stateFor(owner,YES);state.panel=panel;state.view=view;glass(state,28);return 1;
}}
void otto_bar_execute(uint64_t owner,uint64_t call,const char *operation,const char *arguments){@autoreleasepool{
 NSString *op=[NSString stringWithUTF8String:operation?:""];NSData *data=[[NSString stringWithUTF8String:arguments?:"null"]dataUsingEncoding:NSUTF8StringEncoding];
 id args=[NSJSONSerialization JSONObjectWithData:data options:NSJSONReadingFragmentsAllowed error:nil];
 void(^work)(void)=^{@autoreleasepool{
  if(!ottoBarAllowed(owner,call)){ottoBarComplete(owner,call,"null","native bar operation canceled");return;}
  OttoBarOwner *state=stateFor(owner,![op isEqual:@"close"]&&![op isEqual:@"observe"]);id value=NSNull.null;NSString *failure=nil;
  if([op isEqual:@"exists"]){value=validPanel(state)?@YES:@NO;
  }else if([op isEqual:@"visible"]){value=state.panel.visible?@YES:@NO;
  }else if([op isEqual:@"anchor"]){
   NSPoint cursor=NSEvent.mouseLocation;NSScreen *chosen=nil;
   for(NSScreen *screen in NSScreen.screens)if(NSPointInRect(cursor,screen.frame)){chosen=screen;break;}
   if(!chosen)chosen=NSScreen.screens.firstObject;
   if(chosen){NSRect area=chosen.visibleFrame;double top=desktopTop()-NSMaxY(area);value=@{@"CenterX":@(NSMidX(area)),@"Bottom":@(top+area.size.height-96),@"Top":@(top),@"Left":@(area.origin.x),@"Right":@(NSMaxX(area))};}
  }else if([op isEqual:@"place"]){
   if(!validPanel(state))failure=@"native bar panel is unavailable";
   else{
    // Source sets content size before top-left position, preserving the
    // bottom anchor after the ordered native updates.
    [state.panel setContentSize:NSMakeSize([args[@"Width"]doubleValue],[args[@"Height"]doubleValue])];
    [state.panel setFrameTopLeftPoint:NSMakePoint([args[@"X"]doubleValue],desktopTop()-[args[@"Y"]doubleValue])];
   }
  }else if([op isEqual:@"glass"]){if(!validPanel(state))failure=@"native bar panel is unavailable";else glass(state,[args doubleValue]);
  }else if([op isEqual:@"show"]){
   if(!validPanel(state))failure=@"native bar panel is unavailable";
   else{[state.panel orderFrontRegardless];[state.panel makeKeyWindow];[state.panel makeFirstResponder:state.view];}
  }else if([op isEqual:@"hide"]){[state.panel orderOut:nil];
  }else if([op isEqual:@"observe"]){
   NSURL *url=state.view.URL;
   if(!validPanel(state)||![url.scheme isEqual:@"wails"]||![url.host isEqual:@"wails"]||url.port||url.user||url.password)failure=@"native bar observation is unavailable";
   else{char *message=ottoBarObserve(owner,call,(__bridge void*)state.panel,(__bridge void*)state.view);if(message){failure=[NSString stringWithUTF8String:message];free(message);}}
  }else if([op isEqual:@"close"]){state.owner=0;state.panel=nil;state.view=nil;[owners removeObjectForKey:@(owner)];
  }else failure=@"unknown native bar operation";
  NSData *json=[NSJSONSerialization dataWithJSONObject:value?:NSNull.null options:NSJSONWritingFragmentsAllowed error:nil];NSString *raw=[[NSString alloc]initWithData:json encoding:NSUTF8StringEncoding];
  ottoBarComplete(owner,call,(char*)(raw.UTF8String?:"null"),(char*)failure.UTF8String);
 }};
 if(NSThread.isMainThread)work();else dispatch_async(dispatch_get_main_queue(),work);
}}
