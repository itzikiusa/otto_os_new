//go:build darwin && cgo

package app

/*
#cgo CFLAGS: -x objective-c -fobjc-arc -fblocks
#import <Cocoa/Cocoa.h>
#import <objc/runtime.h>
#import <objc/message.h>
#include <stdatomic.h>
#include <stdint.h>
#include <stdio.h>

extern void ottoAppKitLogException(char*,char*,uint64_t);
typedef void (*OttoSendEvent)(id,SEL,id);
static OttoSendEvent originalAppEvent;
static OttoSendEvent originalWindowEvent;
static _Atomic(uint64_t) contained;

static BOOL ineligible(id self,SEL command){return NO;}
static void disableWritingTools(void){
 Class cls=NSClassFromString(@"NSCampoLightweightUIController");if(!cls)return;
 for(NSString *name in @[@"isEligible",@"isHostProcessEligible",@"_isLightweightUIEnabledForWritingTools"]){
  Method method=class_getClassMethod(cls,NSSelectorFromString(name));
  if(method)method_setImplementation(method,(IMP)ineligible);
 }
}
static BOOL guarded(const char *what,OttoSendEvent original,id receiver,SEL command,id event){
 @try{original(receiver,command,event);return NO;}
 @catch(id exception){
  uint64_t n=atomic_fetch_add_explicit(&contained,1,memory_order_relaxed);
  if(n<20||n%100==0){
   NSString *detail=exception?[exception description]:@"nil exception";
   ottoAppKitLogException((char*)what,(char*)detail.UTF8String,n+1);
  }
  return YES;
 }
}
static void appEvent(id receiver,SEL command,id event){if(originalAppEvent)guarded("NSApplication sendEvent:",originalAppEvent,receiver,command,event);}
static void windowEvent(id receiver,SEL command,id event){if(originalWindowEvent)guarded("NSWindow sendEvent:",originalWindowEvent,receiver,command,event);}
static void install(Class cls,OttoSendEvent *slot,OttoSendEvent replacement){
 if(*slot||!cls)return;
 Method method=class_getInstanceMethod(cls,@selector(sendEvent:));if(!method)return;
 *slot=(OttoSendEvent)method_getImplementation(method);
 method_setImplementation(method,(IMP)replacement);
}
int otto_appkit_guard_install(void){@autoreleasepool{
 if(!NSThread.isMainThread)return 0;
 disableWritingTools();install(NSApplication.class,&originalAppEvent,appEvent);install(NSWindow.class,&originalWindowEvent,windowEvent);
 return 1;
}}

#ifdef OTTO_APPKIT_GUARD_PROBE
static void fine(id receiver,SEL command,id event){}
static void raises(id receiver,SEL command,id event){[receiver doesNotRecognizeSelector:@selector(copyWithZone:)];}
static int check(const char *name,BOOL passed){printf("%s %s\n",passed?"PASS":"FAIL",name);fflush(stdout);return passed?0:1;}
int otto_appkit_guard_probe(void){@autoreleasepool{
 int failures=0;
 failures+=check("appkit-install-on-owned-main-thread",otto_appkit_guard_install()!=0);
 IMP app=class_getMethodImplementation(NSApplication.class,@selector(sendEvent:));IMP window=class_getMethodImplementation(NSWindow.class,@selector(sendEvent:));
 failures+=check("appkit-actual-superclass-sendEvent-guards",app==(IMP)appEvent&&window==(IMP)windowEvent);
 failures+=check("appkit-install-idempotent",otto_appkit_guard_install()!=0&&app==class_getMethodImplementation(NSApplication.class,@selector(sendEvent:))&&window==class_getMethodImplementation(NSWindow.class,@selector(sendEvent:)));
 NSObject *obj=[NSObject new];
 failures+=check("appkit-exception-contained",guarded("test",raises,obj,@selector(sendEvent:),nil));
 failures+=check("appkit-normal-callback-passes",!guarded("test",fine,obj,@selector(sendEvent:),nil));
 for(int i=0;i<100;i++)guarded("test",raises,obj,@selector(sendEvent:),nil);
 failures+=check("appkit-source-suppression-counter",atomic_load_explicit(&contained,memory_order_relaxed)==101);
 Class cls=NSClassFromString(@"NSCampoLightweightUIController");BOOL eligible=NO;
 if(cls){for(NSString *name in @[@"isEligible",@"isHostProcessEligible",@"_isLightweightUIEnabledForWritingTools"]){SEL selector=NSSelectorFromString(name);if(class_getClassMethod(cls,selector))eligible|=((BOOL(*)(id,SEL))objc_msgSend)(cls,selector);}}
 failures+=check("appkit-available-writing-tools-selectors-ineligible",!eligible);
 printf("RESULT appkit-callback-probe failures=%d\n",failures);fflush(stdout);return failures;
}}
#endif

*/
import "C"

// This non-export translation unit keeps native definitions separate from
// the exported Go log callback, so Cgo cannot duplicate function definitions.
