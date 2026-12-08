//go:build darwin && cgo && otto_native_shortcuts_probe
#import <Cocoa/Cocoa.h>
#import <WebKit/WebKit.h>
#import <Carbon/Carbon.h>
#include <stdlib.h>
#include <stdio.h>
extern void ottoShortcutsProbeReport(char*,int);
extern char *ottoShortcutsProbeSnapshot(void);
extern int ottoShortcutsProbeAction(int);
static BOOL check(NSString *name,BOOL passed){ottoShortcutsProbeReport((char*)name.UTF8String,passed);return passed;}
static NSDictionary *snapshot(void){char *raw=ottoShortcutsProbeSnapshot();if(!raw)return nil;NSData *data=[[NSString stringWithUTF8String:raw]dataUsingEncoding:NSUTF8StringEncoding];free(raw);id value=[NSJSONSerialization JSONObjectWithData:data options:0 error:nil];return [value isKindOfClass:NSDictionary.class]?value:nil;}
static NSArray *registrations(NSDictionary *state){id records=state[@"Registrations"];return [records isKindOfClass:NSArray.class]?records:@[];}
static NSDictionary *registration(NSDictionary *state,NSString *key){for(NSDictionary *entry in registrations(state))if([entry[@"Key"][@"Key"]isEqual:key])return entry;return nil;}
static OSStatus carbonEvent(uint32_t signature,uint32_t identifier,BOOL pressed){
 EventRef event=NULL;OSStatus status=CreateEvent(NULL,kEventClassKeyboard,pressed?kEventHotKeyPressed:kEventHotKeyReleased,GetCurrentEventTime(),kEventAttributeUserEvent,&event);if(status!=noErr)return status;
 EventHotKeyID hotkey={signature,identifier};status=SetEventParameter(event,kEventParamDirectObject,typeEventHotKeyID,sizeof(hotkey),&hotkey);if(status==noErr)status=SendEventToEventTarget(event,GetApplicationEventTarget());ReleaseEvent(event);return status;
}
static BOOL tryOwnChord(UInt32 scan,BOOL shouldSucceed){
 EventHotKeyRef reference=NULL;EventHotKeyID id={0x50726f62,scan};OSStatus result=RegisterEventHotKey(scan,cmdKey|controlKey|optionKey|shiftKey,id,GetApplicationEventTarget(),0,&reference);
 if(reference)UnregisterEventHotKey(reference);return shouldSucceed?result==noErr:result!=noErr;
}
@interface OttoShortcutProviderProbe:NSObject
@property(strong)WKWebView *view;
@property NSUInteger attempts;
@property BOOL finished;
@property uint32_t signature;
@property uint32_t assistantIdentity;
@property uint32_t voiceIdentity;
@property uint32_t snipIdentity;
-(void)start;
@end
static OttoShortcutProviderProbe *probe;
@implementation OttoShortcutProviderProbe
-(void)later:(void(^)(void))block{@autoreleasepool{dispatch_after(dispatch_time(DISPATCH_TIME_NOW,100*NSEC_PER_MSEC),dispatch_get_main_queue(),^{@autoreleasepool{block();}});}}
-(void)finish{@autoreleasepool{if(self.finished)return;self.finished=YES;ottoShortcutsProbeReport("complete",1);}}
-(void)expect:(NSString*)script name:(NSString*)name then:(void(^)(void))next{@autoreleasepool{
 [self.view evaluateJavaScript:script completionHandler:^(id value,NSError *error){@autoreleasepool{
  if(!error&&[value boolValue]){check(name,YES);self.attempts=0;next();return;}
  if(++self.attempts>100){fprintf(stderr,"shortcut assertion %s: %s\n",name.UTF8String,error.localizedDescription.UTF8String?:"condition false");fflush(stderr);check(name,NO);[self finish];return;}
  [self later:^{@autoreleasepool{[self expect:script name:name then:next];}}];
 }}];
}}
-(void)start{@autoreleasepool{
 [self expect:@"shortcutFirstBridge===true&&shortcutContext?.label==='main'" name:@"actual-shortcut-fixture-document-start-native-context" then:^{@autoreleasepool{
  NSDictionary *initial=snapshot(),*state=initial[@"State"];NSArray *rows=initial[@"Rows"];
  BOOL disabled=[initial[@"Error"]isEqual:@""]&&[state[@"Handler"]boolValue]&&registrations(state).count==0&&rows.count==3;
  for(NSDictionary *row in rows)if([row[@"active"]boolValue]||![row[@"accel"]isEqual:@""])disabled=NO;
  if(!check(@"actual-source-default-chords-disabled-in-owned-private-profile",disabled)){[self finish];return;}
  if(!check(@"actual-controlled-nondefault-Carbon-chords-registered",ottoShortcutsProbeAction(0)!=0)){[self finish];return;}
  NSDictionary *current=snapshot();state=current[@"State"];
  self.signature=[state[@"Owner"]unsignedIntValue];self.assistantIdentity=[registration(state,@"F18")[@"Identity"]unsignedIntValue];self.snipIdentity=[registration(state,@"F19")[@"Identity"]unsignedIntValue];self.voiceIdentity=[registration(state,@"F20")[@"Identity"]unsignedIntValue];
  BOOL owned=[state[@"Handler"]boolValue]&&registrations(state).count==3&&self.assistantIdentity&&self.snipIdentity&&self.voiceIdentity;
  for(NSDictionary *record in registrations(state))if(![record[@"Kind"]isEqual:@"carbon"]||![record[@"ReferenceLive"]boolValue])owned=NO;
  if(!check(@"actual-native-registrar-owns-three-live-Carbon-references",owned)){[self finish];return;}
  if(!check(@"independent-Carbon-registration-confirms-owned-chords-occupied",tryOwnChord(0x4f,NO)&&tryOwnChord(0x50,NO)&&tryOwnChord(0x5a,NO))){[self finish];return;}
  [self bridgeCommands];
 }}];
}}
-(void)bridgeCommands{@autoreleasepool{
 NSString *script=@"window.shortcutCommands=false;(async()=>{const rows=await __OTTO_NATIVE__.invoke('shortcuts_list');if(rows.length!==3||rows.map(x=>x.id).join(',')!=='snip,assistant,assistant.voice'||!rows.every(x=>x.active))throw Error('real native list mismatch');if(await __OTTO_NATIVE__.invoke('snip_get_shortcut')!=='Cmd+Ctrl+Alt+Shift+F19')throw Error('shared snip registry absent');await __OTTO_NATIVE__.invoke('snip_set_shortcut',{accel:'Cmd+Ctrl+Alt+Shift+F19'});await __OTTO_NATIVE__.invoke('shortcuts_set',{id:'assistant.voice',accel:'Cmd+Ctrl+Alt+Shift+F20'});let rejected=false;try{await __OTTO_NATIVE__.invoke('shortcuts_set',{id:'assistant',accel:'Cmd+Ctrl+Alt+Shift+F19'})}catch(e){rejected=String(e)==='Cmd+Ctrl+Alt+Shift+F19 is already used by \"Take a snip\"'}if(!rejected)throw Error('cross-id conflict not preserved');let bad=false,missing=false;try{await __OTTO_NATIVE__.invoke('open_snip_window',{snipId:'bad'})}catch(e){bad=String(e)==='invalid snip id'}try{await __OTTO_NATIVE__.invoke('open_snip_window',{snipId:'0123456789ABCDEF'})}catch(e){missing=String(e).includes('not implemented')}if(!bad||!missing)throw Error('snip missing actual window provider hidden');window.shortcutCommands=true})().catch(e=>window.shortcutError=String(e));void 0";
 [self.view evaluateJavaScript:script completionHandler:^(id value,NSError *error){@autoreleasepool{
  [self expect:@"shortcutCommands===true&&!window.shortcutError" name:@"actual-native-shortcut-list-set-and-shared-snip-alias-commands" then:^{@autoreleasepool{
   NSDictionary *state=snapshot()[@"State"];
   check(@"same-chord-and-cross-id-conflict-preserve-real-native-identities",[registration(state,@"F18")[@"Identity"]unsignedIntValue]==self.assistantIdentity&&[registration(state,@"F19")[@"Identity"]unsignedIntValue]==self.snipIdentity&&[registration(state,@"F20")[@"Identity"]unsignedIntValue]==self.voiceIdentity);
   [self eventDispatch];
  }}];
 }}];
}}
-(void)eventDispatch{@autoreleasepool{
 BOOL delivered=carbonEvent(self.signature,self.snipIdentity,YES)==noErr&&carbonEvent(self.signature,self.snipIdentity,NO)==noErr&&carbonEvent(self.signature,self.assistantIdentity,YES)==noErr&&carbonEvent(self.signature,self.assistantIdentity,NO)==noErr&&carbonEvent(self.signature,self.voiceIdentity,YES)==noErr&&carbonEvent(self.signature,self.voiceIdentity,NO)==noErr;
 if(!check(@"real-installed-Carbon-handler-accepts-owned-press-and-release-events",delivered)){[self finish];return;}
 [self waitEvents:@[@"snip",@"assistant",@"voice-pressed",@"voice-released"] then:^{@autoreleasepool{
  check(@"source-callback-routing-preserves-press-release-and-ignores-other-releases",YES);[self resetVoice];
 }}];
}}
-(void)waitEvents:(NSArray*)expected then:(void(^)(void))next{@autoreleasepool{
 NSArray *events=snapshot()[@"Events"];if([events isEqual:expected]){self.attempts=0;next();return;}
 if(++self.attempts>100){fprintf(stderr,"shortcut callback events: %s\n",events.description.UTF8String);fflush(stderr);check(@"actual-native-event-dispatch-owned-timeout",NO);[self finish];return;}
 [self later:^{@autoreleasepool{[self waitEvents:expected then:next];}}];
}}
-(void)resetVoice{@autoreleasepool{
 [self.view evaluateJavaScript:@"window.voiceReset=false;__OTTO_NATIVE__.invoke('shortcuts_reset',{id:'assistant.voice'}).then(()=>voiceReset=true);void 0" completionHandler:^(id value,NSError *error){@autoreleasepool{
  [self expect:@"voiceReset===true" name:@"actual-native-shortcuts-reset-restores-disabled-voice-default" then:^{@autoreleasepool{
   NSDictionary *state=snapshot()[@"State"];
   check(@"source-reset-unregisters-only-that-native-chord",registrations(state).count==2&&!registration(state,@"F20")&&tryOwnChord(0x5a,YES));
   check(@"unregistered-native-identity-rejects-stale-Carbon-event",carbonEvent(self.signature,self.voiceIdentity,YES)!=noErr);
   if(!check(@"actual-controlled-voice-chord-can-be-registered-again",ottoShortcutsProbeAction(9)!=0)){[self finish];return;}
   state=snapshot()[@"State"];uint32_t fresh=[registration(state,@"F20")[@"Identity"]unsignedIntValue];
   check(@"recreated-chord-has-fresh-native-dispatch-identity",fresh&&fresh!=self.voiceIdentity);self.voiceIdentity=fresh;
   [self rollback];
  }}];
 }}];
}}
-(void)rollback{@autoreleasepool{
 uint32_t old=self.assistantIdentity;
 if(!check(@"real-independent-OS-collision-rolls-back-old-chord-with-config-unchanged",ottoShortcutsProbeAction(1)!=0)){[self finish];return;}
 NSDictionary *current=snapshot(),*state=current[@"State"];NSArray *rows=current[@"Rows"];
 NSString *expected=@"could not register \"Cmd+Ctrl+Alt+Shift+F17\": Unable to register hotkey: RegisterEventHotKey failed for F17";
 check(@"source-native-registration-error-and-active-configured-state-preserved",rows.count==3&&[rows[1][@"error"]isEqual:expected]&&[rows[1][@"active"]boolValue]&&[rows[1][@"accel"]isEqual:@"Cmd+Ctrl+Alt+Shift+F18"]);
 self.assistantIdentity=[registration(state,@"F18")[@"Identity"]unsignedIntValue];
 check(@"rollback-owns-new-live-old-chord-reference-and-revokes-old-identity",self.assistantIdentity&&self.assistantIdentity!=old&&tryOwnChord(0x4f,NO)&&carbonEvent(self.signature,old,YES)!=noErr);
 check(@"blocker-cleanup-releases-only-its-own-native-chord",ottoShortcutsProbeAction(4)!=0&&tryOwnChord(0x40,YES));
 [self media];
}}
-(void)media{@autoreleasepool{
 if(!check(@"source-media-registration-reports-real-existing-permission-or-error",ottoShortcutsProbeAction(7)!=0)){[self finish];return;}
 NSDictionary *value=snapshot(),*state=value[@"State"];NSString *outcome=value[@"MediaOutcome"];
 if([outcome isEqual:@"registered"]){check(@"actual-media-tap-and-main-runloop-source-created-with-existing-permission",[state[@"MediaTap"]boolValue]&&[state[@"MediaSource"]boolValue]&&[registration(state,@"MediaPlayPause")[@"ReferenceLive"]boolValue]);}
 else if([outcome isEqual:@"permission-unavailable"]){check(@"actual-media-permission-failure-preserves-source-orphan-membership-and-rollback",![state[@"MediaTap"]boolValue]&&![state[@"MediaSource"]boolValue]&&registration(state,@"MediaPlayPause")&&![registration(state,@"MediaPlayPause")[@"ReferenceLive"]boolValue]&&registration(state,@"F20"));}
 else{check(@"actual-media-permission-outcome-is-explicit",NO);[self finish];return;}
 check(@"source-media-duplicate-error-keeps-pinned-keyboard-types-debug-identity",ottoShortcutsProbeAction(10)!=0);
 check(@"media-owned-cleanup-and-controlled-voice-registration-restored",ottoShortcutsProbeAction(8)!=0);
 state=snapshot()[@"State"];check(@"media-tap-and-source-unregistered-without-affecting-Carbon-chords",![state[@"MediaTap"]boolValue]&&![state[@"MediaSource"]boolValue]&&registrations(state).count==3&&registration(state,@"F20"));
 [self close];
}}
-(void)close{@autoreleasepool{
 check(@"actual-native-source-registry-close",ottoShortcutsProbeAction(5)!=0);
 check(@"closed-native-owner-rejects-state-and-later-operations",ottoShortcutsProbeAction(6)!=0);
 check(@"independent-OS-registration-proves-all-owned-chords-released",tryOwnChord(0x4f,YES)&&tryOwnChord(0x50,YES)&&tryOwnChord(0x5a,YES));
 check(@"removed-Carbon-handler-rejects-former-owner-event",carbonEvent(self.signature,self.assistantIdentity,YES)!=noErr);
 [self later:^{@autoreleasepool{
  check(@"no-native-callback-after-registry-close",[snapshot()[@"Events"]isEqual:@[@"snip",@"assistant",@"voice-pressed",@"voice-released"]]);
  [self expect:@"shortcutContext?.label==='main'&&typeof __OTTO_NATIVE__==='object'" name:@"primary-native-bridge-survives-owned-shortcut-cleanup" then:^{@autoreleasepool{[self finish];}}];
 }}];
}}
@end
void otto_shortcuts_probe_start(void *window,void *view){@autoreleasepool{
 probe=[OttoShortcutProviderProbe new];probe.view=(__bridge WKWebView*)view;[probe later:^{@autoreleasepool{[probe start];}}];
}}
