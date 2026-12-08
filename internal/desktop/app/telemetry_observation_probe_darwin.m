//go:build darwin && cgo && otto_desktop_probe && otto_desktop_roles_probe && otto_desktop_bar_probe && otto_desktop_snips_probe && otto_desktop_browser_probe && otto_desktop_telemetry_probe
#import <Cocoa/Cocoa.h>
#include <stdio.h>
extern void otto_desktop_role_check(const char*,int);
extern void otto_desktop_roles_finish(void);
extern void ottoDesktopTelemetryBegin(void);
static BOOL telemetryActive=NO;

void otto_desktop_telemetry_begin(void){@autoreleasepool{
 if(!NSThread.isMainThread||telemetryActive){otto_desktop_role_check("actual-telemetry-native-driver-mainqueue-single-start",0);otto_desktop_roles_finish();return;}
 telemetryActive=YES;
 dispatch_after(dispatch_time(DISPATCH_TIME_NOW,45*NSEC_PER_SEC),dispatch_get_main_queue(),^{@autoreleasepool{
  if(!telemetryActive)return;telemetryActive=NO;
  otto_desktop_role_check("actual-telemetry-owned-native-watchdog",0);
  otto_desktop_roles_finish();
 }});
 // Go begins an owned bounded worker. It borrows the accepted real registration
 // and actual native Host; this call never waits on main-queue native capture.
 ottoDesktopTelemetryBegin();
}}
void otto_desktop_telemetry_complete(const char *raw){@autoreleasepool{
 // Copy before the Cgo caller frees its temporary UTF-8 buffer. Only diagnostic
 // data crosses here: no receipt, selected PID input, or native handle.
 NSString *report=[NSString stringWithUTF8String:raw?:""];
 dispatch_async(dispatch_get_main_queue(),^{@autoreleasepool{
  if(!telemetryActive)return;telemetryActive=NO;
  NSError *error=nil;
  id decoded=[NSJSONSerialization JSONObjectWithData:[report dataUsingEncoding:NSUTF8StringEncoding] options:0 error:&error];
  NSArray *checks=[decoded isKindOfClass:NSDictionary.class]?decoded[@"checks"]:nil;
  if(error||![checks isKindOfClass:NSArray.class]||checks.count==0){
   fprintf(stderr,"actual native telemetry malformed result: %s\n",report.UTF8String?:"nil");
   otto_desktop_role_check("actual-telemetry-native-result-decoded",0);
  }else{
   for(id entry in checks){
    NSString *name=[entry isKindOfClass:NSDictionary.class]?entry[@"name"]:nil;
    id passed=[entry isKindOfClass:NSDictionary.class]?entry[@"passed"]:nil;
    if(![name isKindOfClass:NSString.class]||![name hasPrefix:@"actual-telemetry-"]||![passed isKindOfClass:NSNumber.class]){
     otto_desktop_role_check("actual-telemetry-native-result-check-shape",0);continue;
    }
    otto_desktop_role_check(name.UTF8String,[passed boolValue]?1:0);
   }
  }
  otto_desktop_roles_finish();
 }});
}}
