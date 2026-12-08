//go:build darwin && cgo
#import <Cocoa/Cocoa.h>
#import <WebKit/WebKit.h>
#include <stdint.h>
#include <string.h>
#include <stdlib.h>
extern int ottoTrayAllowed(uint64_t owner,uint64_t call);
extern void ottoTrayComplete(uint64_t owner,uint64_t call,char *raw,char *failure);
extern void ottoTrayEvent(uint64_t owner,char *kind,char *menu);
extern char *ottoTrayObserve(uint64_t owner,uint64_t call,void *item,void *menu,void *window,void *view);

@interface OttoTrayOwner:NSObject
@property uint64_t owner;
@property(strong)NSStatusItem *item;
@property(strong)NSMenu *menu;
@property(weak)NSPanel *panel;
@property(weak)WKWebView *view;
@property(strong)id blurObserver;
@property NSInteger currentGlyph;
-(void)clicked:(id)sender;
-(void)menuAction:(NSMenuItem*)item;
@end
@implementation OttoTrayOwner
-(void)clicked:(id)sender{@autoreleasepool{
 if(!self.owner||!self.item)return;
 if(NSApp.currentEvent.type==NSEventTypeRightMouseUp){[self.item popUpStatusItemMenu:self.menu];return;}
 if(NSApp.currentEvent.type==NSEventTypeLeftMouseUp)ottoTrayEvent(self.owner,"left","");
}}
-(void)menuAction:(NSMenuItem*)item{@autoreleasepool{
 if(self.owner&&[item.representedObject isKindOfClass:NSString.class])ottoTrayEvent(self.owner,"menu",(char*)[item.representedObject UTF8String]);
}}
@end

static NSMutableDictionary<NSNumber*,OttoTrayOwner*> *owners;
static OttoTrayOwner *stateFor(uint64_t owner,BOOL create){
 if(!owners&&create)owners=[NSMutableDictionary dictionary];
 OttoTrayOwner *state=owners[@(owner)];
 if(!state&&create){state=[OttoTrayOwner new];state.owner=owner;state.currentGlyph=-1;owners[@(owner)]=state;}
 return state;
}
static double desktopTop(void){return NSScreen.screens.count?NSMaxY(NSScreen.screens.firstObject.frame):0;}
static NSDictionary *rectValue(NSRect frame){return @{@"X":@(frame.origin.x),@"Y":@(frame.origin.y),@"W":@(frame.size.width),@"H":@(frame.size.height)};}
static BOOL validPanel(OttoTrayOwner *state){
 NSPanel *panel=state.panel;WKWebView *view=state.view;
 return panel&&view&&view.window==panel&&[panel isKindOfClass:NSPanel.class]&&[view isKindOfClass:WKWebView.class]&&(panel.styleMask&NSWindowStyleMaskNonactivatingPanel);
}
static NSImage *imageFor(NSDictionary *args){
 NSString *encoded=args[@"RGBA"];
 if(![encoded isKindOfClass:NSString.class])return nil;
 NSData *pixels=[[NSData alloc]initWithBase64EncodedString:encoded options:0];
 if(pixels.length!=36*36*4)return nil;
 NSBitmapImageRep *bitmap=[[NSBitmapImageRep alloc]initWithBitmapDataPlanes:NULL pixelsWide:36 pixelsHigh:36 bitsPerSample:8 samplesPerPixel:4 hasAlpha:YES isPlanar:NO colorSpaceName:NSDeviceRGBColorSpace bitmapFormat:NSBitmapFormatAlphaNonpremultiplied bytesPerRow:36*4 bitsPerPixel:32];
 if(!bitmap.bitmapData)return nil;
 memcpy(bitmap.bitmapData,pixels.bytes,pixels.length);
 NSImage *image=[[NSImage alloc]initWithSize:NSMakeSize(18,18)];[image addRepresentation:bitmap];image.size=NSMakeSize(18,18);image.template=[args[@"Template"]boolValue];return image;
}
static BOOL updateStatus(OttoTrayOwner *state,NSDictionary *args){
 if(!state.item)return YES;
 if(![args[@"Tooltip"]isKindOfClass:NSString.class])return NO;
 state.item.button.toolTip=args[@"Tooltip"];
 NSInteger glyph=[args[@"Glyph"]integerValue];
 if(state.currentGlyph==glyph)return YES;
 NSImage *image=imageFor(args);if(!image)return NO;
 // Image and template state are prepared together, then replaced on AppKit.
 state.item.button.image=image;state.currentGlyph=glyph;return YES;
}
static NSMenu *makeMenu(OttoTrayOwner *state){
 NSMenu *menu=[[NSMenu alloc]initWithTitle:@"Otto"];
 for(NSArray *entry in @[@[@"Open Otto",@"tray-open"],@[@"Ask Otto…",@"tray-ask"],@[],@[@"Settings…",@"tray-settings"],@[@"Restart Daemon",@"tray-restart-daemon"],@[],@[@"Quit Otto",@"quit"]]){
  if(!entry.count){[menu addItem:NSMenuItem.separatorItem];continue;}
  NSMenuItem *item=[[NSMenuItem alloc]initWithTitle:entry[0] action:@selector(menuAction:) keyEquivalent:@""];item.target=state;item.representedObject=entry[1];[menu addItem:item];
 }
 return menu;
}
static void destroyState(OttoTrayOwner *state){
 // Revoke callback ownership before releasing observers/status objects. Any
 // already queued Go callback also checks the Go owner's closed flag.
 state.owner=0;
 if(state.blurObserver){[NSNotificationCenter.defaultCenter removeObserver:state.blurObserver];state.blurObserver=nil;}
 [state.menu cancelTracking];state.menu=nil;
 if(state.item){state.item.button.target=nil;state.item.button.action=NULL;[NSStatusBar.systemStatusBar removeStatusItem:state.item];state.item=nil;}
 state.panel=nil;state.view=nil;
}
int otto_tray_bind(uint64_t owner,void *rawWindow,void *rawView){@autoreleasepool{
 if(!NSThread.isMainThread||!rawWindow||!rawView)return 0;
 NSPanel *panel=(__bridge NSPanel*)rawWindow;WKWebView *view=(__bridge WKWebView*)rawView;
 if(![panel isKindOfClass:NSPanel.class]||![view isKindOfClass:WKWebView.class]||view.window!=panel||!(panel.styleMask&NSWindowStyleMaskNonactivatingPanel))return 0;
 OttoTrayOwner *state=stateFor(owner,YES);
 if(state.blurObserver)[NSNotificationCenter.defaultCenter removeObserver:state.blurObserver];
 state.panel=panel;state.view=view;
 __weak OttoTrayOwner *weakState=state;
 state.blurObserver=[NSNotificationCenter.defaultCenter addObserverForName:NSWindowDidResignKeyNotification object:panel queue:NSOperationQueue.mainQueue usingBlock:^(NSNotification *notification){@autoreleasepool{
  OttoTrayOwner *live=weakState;if(live.owner&&live.panel.visible)ottoTrayEvent(live.owner,"blur","");
 }}];
 return 1;
}}
void otto_tray_execute(uint64_t owner,uint64_t call,const char *operation,const char *arguments){@autoreleasepool{
 NSString *op=[NSString stringWithUTF8String:operation?:""];NSData *data=[[NSString stringWithUTF8String:arguments?:"null"]dataUsingEncoding:NSUTF8StringEncoding];
 id args=[NSJSONSerialization JSONObjectWithData:data options:NSJSONReadingFragmentsAllowed error:nil];
 void(^work)(void)=^{@autoreleasepool{
  if(!ottoTrayAllowed(owner,call)){ottoTrayComplete(owner,call,"null","native tray operation canceled");return;}
  OttoTrayOwner *state=stateFor(owner,![op isEqual:@"close"]&&![op isEqual:@"observe"]);id value=NSNull.null;NSString *failure=nil;
  if([op isEqual:@"start"]){
   if(!state.item){state.item=[NSStatusBar.systemStatusBar statusItemWithLength:NSVariableStatusItemLength];state.menu=makeMenu(state);state.item.button.target=state;state.item.button.action=@selector(clicked:);[state.item.button sendActionOn:NSEventMaskLeftMouseUp|NSEventMaskRightMouseUp];}
   if(!state.item||!updateStatus(state,args))failure=@"native status item creation failed";
  }else if([op isEqual:@"has-tray"]){value=state.item?@YES:@NO;
  }else if([op isEqual:@"status"]){if(!updateStatus(state,args))failure=@"native status image update failed";
  }else if([op isEqual:@"visible"]){value=state.panel.visible?@YES:@NO;
  }else if([op isEqual:@"icon-rect"]){
   NSStatusBarButton *button=state.item.button;
   if(button.window){NSRect rect=[button.window convertRectToScreen:[button convertRect:button.bounds toView:nil]];rect.origin.y=desktopTop()-NSMaxY(rect);value=rectValue(rect);}
  }else if([op isEqual:@"monitors"]){
   NSMutableArray *monitors=[NSMutableArray array];double top=desktopTop();
   for(NSScreen *screen in NSScreen.screens){NSRect rect=screen.frame;double scale=screen.backingScaleFactor;rect.origin.y=top-NSMaxY(rect);rect.origin.x*=scale;rect.origin.y*=scale;rect.size.width*=scale;rect.size.height*=scale;[monitors addObject:@{@"Rect":rectValue(rect),@"Scale":@(scale)}];}value=monitors;
  }else if([op isEqual:@"show"]){
   if(!validPanel(state))failure=@"native tray panel is unavailable";
   else{NSPanel *panel=state.panel;if([args isKindOfClass:NSDictionary.class])[panel setFrameTopLeftPoint:NSMakePoint([args[@"X"]doubleValue],desktopTop()-[args[@"Y"]doubleValue])];[panel orderFrontRegardless];[panel makeKeyWindow];[panel makeFirstResponder:state.view];}
  }else if([op isEqual:@"hide"]){[state.panel orderOut:nil];
  }else if([op isEqual:@"observe"]){
   NSURL *url=state.view.URL;
   if(!state.item||!validPanel(state)||![url.scheme isEqual:@"wails"]||![url.host isEqual:@"wails"]||url.port||url.user||url.password)failure=@"native tray observation is unavailable";
   else{char *message=ottoTrayObserve(owner,call,(__bridge void*)state.item,(__bridge void*)state.menu,(__bridge void*)state.panel,(__bridge void*)state.view);if(message){failure=[NSString stringWithUTF8String:message];free(message);}}
  }else if([op isEqual:@"next-turn"]){
   // Dispatch below always queues this operation, including on AppKit itself.
  }else if([op isEqual:@"close"]){destroyState(state);[owners removeObjectForKey:@(owner)];
  }else failure=@"unknown native tray operation";
  NSData *json=[NSJSONSerialization dataWithJSONObject:value?:NSNull.null options:NSJSONWritingFragmentsAllowed error:nil];NSString *raw=[[NSString alloc]initWithData:json encoding:NSUTF8StringEncoding];
  ottoTrayComplete(owner,call,(char*)(raw.UTF8String?:"null"),(char*)failure.UTF8String);
 }};
 if(NSThread.isMainThread&&![op isEqual:@"next-turn"])work();else dispatch_async(dispatch_get_main_queue(),work);
}}
