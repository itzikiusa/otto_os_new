//go:build darwin && cgo

#import <Cocoa/Cocoa.h>
#import <WebKit/WebKit.h>
#import <objc/runtime.h>
#import "../nativebridge/delegate_darwin.h"
#include <stdint.h>
#include <stdlib.h>
#include <string.h>

extern int ottoHostopsShouldClose(uintptr_t token);
extern void ottoHostopsRelease(uintptr_t token);
static char *failure(NSString *message){return strdup((message?:@"native host operation failed").UTF8String);}
static void closeApproved(NSWindow *window,WKWebView *view);
static BOOL validView(NSWindow *window,WKWebView *view){return NSThread.isMainThread&&window&&view&&view.window==window;}
char *otto_hostops_window(void *rawWindow,void *rawView,int action){@autoreleasepool{@try{NSWindow *window=(__bridge NSWindow *)rawWindow;WKWebView *view=(__bridge WKWebView *)rawView;if(!validView(window,view))return failure(@"native caller window unavailable");switch(action){case 0:[window performClose:nil];break;case 1:{NSEvent *event=NSApp.currentEvent;if(!event)return failure(@"no native pointer event for dragging");[window performWindowDragWithEvent:event];break;}case 2:[window zoom:nil];break;case 3:[window makeKeyAndOrderFront:nil];[NSApp activateIgnoringOtherApps:YES];break;case 4:closeApproved(window,view);break;default:return failure(@"unknown native window action");}return NULL;}@catch(NSException *e){return failure(e.reason);}}}
char *otto_hostops_zoom(void *rawView,double scale){@autoreleasepool{@try{WKWebView *view=(__bridge WKWebView *)rawView;if(!NSThread.isMainThread||!view||!view.window)return failure(@"native caller webview unavailable");view.pageZoom=scale;return NULL;}@catch(NSException *e){return failure(e.reason);}}}

@interface OttoHostopsGuard:NSObject
@property(nonatomic,weak)WKWebView *view;
@property(nonatomic,assign)uintptr_t token;
@end
@implementation OttoHostopsGuard
-(void)dealloc{if(_token)ottoHostopsRelease(_token);}
@end
@interface OttoHostopsDelegate:NSObject<NSWindowDelegate,OttoNativeDelegateLayer>
@property(nonatomic,strong)id<NSWindowDelegate> original;
@property(nonatomic,strong)NSMapTable<WKWebView *,OttoHostopsGuard *> *guards;
@property(nonatomic,weak)WKWebView *approvedView;
@end
@implementation OttoHostopsDelegate
-(id<NSWindowDelegate>)ottoPreviousDelegate{return self.original;}
-(BOOL)ottoDelegateActive{return self.guards.count>0;}
-(instancetype)init{self=[super init];if(self)self.guards=[NSMapTable weakToStrongObjectsMapTable];return self;}
-(BOOL)respondsToSelector:(SEL)selector{return [super respondsToSelector:selector]||[self.original respondsToSelector:selector];}
-(id)forwardingTargetForSelector:(SEL)selector{if([self.original respondsToSelector:selector])return self.original;return [super forwardingTargetForSelector:selector];}
-(BOOL)windowShouldClose:(NSWindow *)sender{BOOL prevented=NO;NSArray<WKWebView *> *views=self.guards.keyEnumerator.allObjects;for(WKWebView *view in views){if(view==self.approvedView)continue;OttoHostopsGuard *guard=[self.guards objectForKey:view];if(view.window!=sender||!guard||!guard.token||!ottoHostopsShouldClose(guard.token)){[self.guards removeObjectForKey:view];continue;}prevented=YES;}if(prevented)return NO;if([self.original respondsToSelector:@selector(windowShouldClose:)])return [self.original windowShouldClose:sender];return YES;}
-(void)windowWillClose:(NSNotification *)notification{[self.guards removeAllObjects];if([self.original respondsToSelector:@selector(windowWillClose:)])[self.original windowWillClose:notification];}
@end
static const void *delegateKey=&delegateKey;
// Source approval repeats Window.close(), so the pane/window lifecycle still
// gets CloseRequested. Bypass only this view's approved JS listener for this
// synchronous native request; other guards and the underlying delegate retain
// their veto. NSWindow.close would skip all of them and leave windows.json stale.
static void closeApproved(NSWindow *window,WKWebView *view){
 OttoHostopsDelegate *proxy=objc_getAssociatedObject(window,delegateKey);
 WKWebView *previous=proxy.approvedView;
 proxy.approvedView=view;
 @try{[window performClose:nil];}@finally{proxy.approvedView=previous;}
}
int otto_hostops_close_guard(void *rawWindow,void *rawView,uintptr_t token){@autoreleasepool{@try{NSWindow *window=(__bridge NSWindow *)rawWindow;WKWebView *view=(__bridge WKWebView *)rawView;if(!validView(window,view))return 0;OttoHostopsDelegate *proxy=objc_getAssociatedObject(window,delegateKey);if(!proxy){if(!token)return 1;proxy=[OttoHostopsDelegate new];proxy.original=window.delegate;objc_setAssociatedObject(window,delegateKey,proxy,OBJC_ASSOCIATION_RETAIN_NONATOMIC);window.delegate=proxy;}if(token){OttoHostopsGuard *guard=[OttoHostopsGuard new];guard.view=view;guard.token=token;[proxy.guards setObject:guard forKey:view];}else{[proxy.guards removeObjectForKey:view];if(proxy.guards.count==0){if(window.delegate==proxy)window.delegate=OttoLiveDelegate(proxy.original);objc_setAssociatedObject(window,delegateKey,nil,OBJC_ASSOCIATION_RETAIN_NONATOMIC);}}return 1;}@catch(NSException *e){return 0;}}}

char *otto_hostops_notify(const char *title,const char *body,const char *icon,const char *sound){@autoreleasepool{@try{if(!NSThread.isMainThread)return failure(@"notification attempted outside native main queue");NSUserNotification *notification=[NSUserNotification new];if(title)notification.title=[NSString stringWithUTF8String:title];if(body)notification.informativeText=[NSString stringWithUTF8String:body];if(icon){NSString *path=[NSString stringWithUTF8String:icon];notification.contentImage=[[NSImage alloc]initWithContentsOfFile:path];}if(sound)notification.soundName=[NSString stringWithUTF8String:sound];[[NSUserNotificationCenter defaultUserNotificationCenter]deliverNotification:notification];return NULL;}@catch(NSException *e){return failure(e.reason);}}}
