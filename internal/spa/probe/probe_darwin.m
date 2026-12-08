//go:build darwin && cgo && otto_native_csp_probe
#import <Cocoa/Cocoa.h>
#import <WebKit/WebKit.h>
extern void ottoCSPProbeComplete(char *);
static void poll(WKWebView *view){
 [view evaluateJavaScript:@"window.cspFixture?.done===true?JSON.stringify(window.cspFixture):null" completionHandler:^(id value,NSError *error){
  if(!error&&[value isKindOfClass:NSString.class]){ottoCSPProbeComplete((char *)[(NSString *)value UTF8String]);return;}
  dispatch_after(dispatch_time(DISPATCH_TIME_NOW,20*NSEC_PER_MSEC),dispatch_get_main_queue(),^{poll(view);});
 }];
}
void otto_csp_probe_start(void *raw){WKWebView *view=(__bridge WKWebView *)raw;dispatch_async(dispatch_get_main_queue(),^{poll(view);});}
