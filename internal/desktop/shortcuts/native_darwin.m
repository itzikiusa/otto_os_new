//go:build darwin && cgo
// Key/scancode data follows global-hotkey 0.8.0 and keyboard-types 0.7.0
// (Tauri contributors, MIT OR Apache-2.0). Native ownership is local to Otto.
#import <Cocoa/Cocoa.h>
#import <Carbon/Carbon.h>
#import <ApplicationServices/ApplicationServices.h>
#include <stdint.h>
#include <errno.h>
#include <string.h>
#include <stdlib.h>
extern int ottoShortcutsAllowed(uint64_t,uint64_t);
extern void ottoShortcutsComplete(uint64_t,uint64_t,char*,char*);
extern void ottoShortcutsEvent(uint64_t,uint64_t,int);
static NSDictionary<NSString*,NSNumber*> *scancodes(void){static NSDictionary *value;static dispatch_once_t once;dispatch_once(&once,^{value=@{
 @"KeyA":@(0x00),
 @"KeyS":@(0x01),
 @"KeyD":@(0x02),
 @"KeyF":@(0x03),
 @"KeyH":@(0x04),
 @"KeyG":@(0x05),
 @"KeyZ":@(0x06),
 @"KeyX":@(0x07),
 @"KeyC":@(0x08),
 @"KeyV":@(0x09),
 @"KeyB":@(0x0b),
 @"KeyQ":@(0x0c),
 @"KeyW":@(0x0d),
 @"KeyE":@(0x0e),
 @"KeyR":@(0x0f),
 @"KeyY":@(0x10),
 @"KeyT":@(0x11),
 @"Digit1":@(0x12),
 @"Digit2":@(0x13),
 @"Digit3":@(0x14),
 @"Digit4":@(0x15),
 @"Digit6":@(0x16),
 @"Digit5":@(0x17),
 @"Equal":@(0x18),
 @"Digit9":@(0x19),
 @"Digit7":@(0x1a),
 @"Minus":@(0x1b),
 @"Digit8":@(0x1c),
 @"Digit0":@(0x1d),
 @"BracketRight":@(0x1e),
 @"KeyO":@(0x1f),
 @"KeyU":@(0x20),
 @"BracketLeft":@(0x21),
 @"KeyI":@(0x22),
 @"KeyP":@(0x23),
 @"Enter":@(0x24),
 @"KeyL":@(0x25),
 @"KeyJ":@(0x26),
 @"Quote":@(0x27),
 @"KeyK":@(0x28),
 @"Semicolon":@(0x29),
 @"Backslash":@(0x2a),
 @"Comma":@(0x2b),
 @"Slash":@(0x2c),
 @"KeyN":@(0x2d),
 @"KeyM":@(0x2e),
 @"Period":@(0x2f),
 @"Tab":@(0x30),
 @"Space":@(0x31),
 @"Backquote":@(0x32),
 @"Backspace":@(0x33),
 @"Escape":@(0x35),
 @"F17":@(0x40),
 @"NumpadDecimal":@(0x41),
 @"NumpadMultiply":@(0x43),
 @"NumpadAdd":@(0x45),
 @"NumLock":@(0x47),
 @"AudioVolumeUp":@(0x48),
 @"AudioVolumeDown":@(0x49),
 @"AudioVolumeMute":@(0x4a),
 @"NumpadDivide":@(0x4b),
 @"NumpadEnter":@(0x4c),
 @"NumpadSubtract":@(0x4e),
 @"F18":@(0x4f),
 @"F19":@(0x50),
 @"NumpadEqual":@(0x51),
 @"Numpad0":@(0x52),
 @"Numpad1":@(0x53),
 @"Numpad2":@(0x54),
 @"Numpad3":@(0x55),
 @"Numpad4":@(0x56),
 @"Numpad5":@(0x57),
 @"Numpad6":@(0x58),
 @"Numpad7":@(0x59),
 @"F20":@(0x5a),
 @"Numpad8":@(0x5b),
 @"Numpad9":@(0x5c),
 @"F5":@(0x60),
 @"F6":@(0x61),
 @"F7":@(0x62),
 @"F3":@(0x63),
 @"F8":@(0x64),
 @"F9":@(0x65),
 @"F11":@(0x67),
 @"F13":@(0x69),
 @"F16":@(0x6a),
 @"F14":@(0x6b),
 @"F10":@(0x6d),
 @"F12":@(0x6f),
 @"F15":@(0x71),
 @"Insert":@(0x72),
 @"Home":@(0x73),
 @"PageUp":@(0x74),
 @"Delete":@(0x75),
 @"F4":@(0x76),
 @"End":@(0x77),
 @"F2":@(0x78),
 @"PageDown":@(0x79),
 @"F1":@(0x7a),
 @"ArrowLeft":@(0x7b),
 @"ArrowRight":@(0x7c),
 @"ArrowDown":@(0x7d),
 @"ArrowUp":@(0x7e),
 @"CapsLock":@(0x39),
 @"PrintScreen":@(0x46)
};});return value;}
static NSDictionary<NSString*,NSNumber*> *codeIndices(void){static NSDictionary *value;static dispatch_once_t once;dispatch_once(&once,^{value=@{
 @"Backquote":@(0),
 @"Backslash":@(1),
 @"BracketLeft":@(2),
 @"BracketRight":@(3),
 @"Comma":@(4),
 @"Digit0":@(5),
 @"Digit1":@(6),
 @"Digit2":@(7),
 @"Digit3":@(8),
 @"Digit4":@(9),
 @"Digit5":@(10),
 @"Digit6":@(11),
 @"Digit7":@(12),
 @"Digit8":@(13),
 @"Digit9":@(14),
 @"Equal":@(15),
 @"IntlBackslash":@(16),
 @"IntlRo":@(17),
 @"IntlYen":@(18),
 @"KeyA":@(19),
 @"KeyB":@(20),
 @"KeyC":@(21),
 @"KeyD":@(22),
 @"KeyE":@(23),
 @"KeyF":@(24),
 @"KeyG":@(25),
 @"KeyH":@(26),
 @"KeyI":@(27),
 @"KeyJ":@(28),
 @"KeyK":@(29),
 @"KeyL":@(30),
 @"KeyM":@(31),
 @"KeyN":@(32),
 @"KeyO":@(33),
 @"KeyP":@(34),
 @"KeyQ":@(35),
 @"KeyR":@(36),
 @"KeyS":@(37),
 @"KeyT":@(38),
 @"KeyU":@(39),
 @"KeyV":@(40),
 @"KeyW":@(41),
 @"KeyX":@(42),
 @"KeyY":@(43),
 @"KeyZ":@(44),
 @"Minus":@(45),
 @"Period":@(46),
 @"Quote":@(47),
 @"Semicolon":@(48),
 @"Slash":@(49),
 @"AltLeft":@(50),
 @"AltRight":@(51),
 @"Backspace":@(52),
 @"CapsLock":@(53),
 @"ContextMenu":@(54),
 @"ControlLeft":@(55),
 @"ControlRight":@(56),
 @"Enter":@(57),
 @"MetaLeft":@(58),
 @"MetaRight":@(59),
 @"ShiftLeft":@(60),
 @"ShiftRight":@(61),
 @"Space":@(62),
 @"Tab":@(63),
 @"Convert":@(64),
 @"KanaMode":@(65),
 @"Lang1":@(66),
 @"Lang2":@(67),
 @"Lang3":@(68),
 @"Lang4":@(69),
 @"Lang5":@(70),
 @"NonConvert":@(71),
 @"Delete":@(72),
 @"End":@(73),
 @"Help":@(74),
 @"Home":@(75),
 @"Insert":@(76),
 @"PageDown":@(77),
 @"PageUp":@(78),
 @"ArrowDown":@(79),
 @"ArrowLeft":@(80),
 @"ArrowRight":@(81),
 @"ArrowUp":@(82),
 @"NumLock":@(83),
 @"Numpad0":@(84),
 @"Numpad1":@(85),
 @"Numpad2":@(86),
 @"Numpad3":@(87),
 @"Numpad4":@(88),
 @"Numpad5":@(89),
 @"Numpad6":@(90),
 @"Numpad7":@(91),
 @"Numpad8":@(92),
 @"Numpad9":@(93),
 @"NumpadAdd":@(94),
 @"NumpadBackspace":@(95),
 @"NumpadClear":@(96),
 @"NumpadClearEntry":@(97),
 @"NumpadComma":@(98),
 @"NumpadDecimal":@(99),
 @"NumpadDivide":@(100),
 @"NumpadEnter":@(101),
 @"NumpadEqual":@(102),
 @"NumpadHash":@(103),
 @"NumpadMemoryAdd":@(104),
 @"NumpadMemoryClear":@(105),
 @"NumpadMemoryRecall":@(106),
 @"NumpadMemoryStore":@(107),
 @"NumpadMemorySubtract":@(108),
 @"NumpadMultiply":@(109),
 @"NumpadParenLeft":@(110),
 @"NumpadParenRight":@(111),
 @"NumpadStar":@(112),
 @"NumpadSubtract":@(113),
 @"Escape":@(114),
 @"Fn":@(115),
 @"FnLock":@(116),
 @"PrintScreen":@(117),
 @"ScrollLock":@(118),
 @"Pause":@(119),
 @"BrowserBack":@(120),
 @"BrowserFavorites":@(121),
 @"BrowserForward":@(122),
 @"BrowserHome":@(123),
 @"BrowserRefresh":@(124),
 @"BrowserSearch":@(125),
 @"BrowserStop":@(126),
 @"Eject":@(127),
 @"LaunchApp1":@(128),
 @"LaunchApp2":@(129),
 @"LaunchMail":@(130),
 @"MediaPlayPause":@(131),
 @"MediaSelect":@(132),
 @"MediaStop":@(133),
 @"MediaTrackNext":@(134),
 @"MediaTrackPrevious":@(135),
 @"Power":@(136),
 @"Sleep":@(137),
 @"AudioVolumeDown":@(138),
 @"AudioVolumeMute":@(139),
 @"AudioVolumeUp":@(140),
 @"WakeUp":@(141),
 @"Hyper":@(142),
 @"Super":@(143),
 @"Turbo":@(144),
 @"Abort":@(145),
 @"Resume":@(146),
 @"Suspend":@(147),
 @"Again":@(148),
 @"Copy":@(149),
 @"Cut":@(150),
 @"Find":@(151),
 @"Open":@(152),
 @"Paste":@(153),
 @"Props":@(154),
 @"Select":@(155),
 @"Undo":@(156),
 @"Hiragana":@(157),
 @"Katakana":@(158),
 @"Unidentified":@(159),
 @"F1":@(160),
 @"F2":@(161),
 @"F3":@(162),
 @"F4":@(163),
 @"F5":@(164),
 @"F6":@(165),
 @"F7":@(166),
 @"F8":@(167),
 @"F9":@(168),
 @"F10":@(169),
 @"F11":@(170),
 @"F12":@(171),
 @"F13":@(172),
 @"F14":@(173),
 @"F15":@(174),
 @"F16":@(175),
 @"F17":@(176),
 @"F18":@(177),
 @"F19":@(178),
 @"F20":@(179),
 @"F21":@(180),
 @"F22":@(181),
 @"F23":@(182),
 @"F24":@(183),
 @"F25":@(184),
 @"F26":@(185),
 @"F27":@(186),
 @"F28":@(187),
 @"F29":@(188),
 @"F30":@(189),
 @"F31":@(190),
 @"F32":@(191),
 @"F33":@(192),
 @"F34":@(193),
 @"F35":@(194),
 @"BrightnessDown":@(195),
 @"BrightnessUp":@(196),
 @"DisplayToggleIntExt":@(197),
 @"KeyboardLayoutSelect":@(198),
 @"LaunchAssistant":@(199),
 @"LaunchControlPanel":@(200),
 @"LaunchScreenSaver":@(201),
 @"MailForward":@(202),
 @"MailReply":@(203),
 @"MailSend":@(204),
 @"MediaFastForward":@(205),
 @"MediaPause":@(206),
 @"MediaPlay":@(207),
 @"MediaRecord":@(208),
 @"MediaRewind":@(209),
 @"MicrophoneMuteToggle":@(210),
 @"PrivacyScreenToggle":@(211),
 @"SelectTask":@(212),
 @"ShowAllWindows":@(213),
 @"ZoomToggle":@(214)
};});return value;}
static uint32_t carbonModifiers(NSUInteger mods){uint32_t flags=0;if(mods&1)flags|=shiftKey;if(mods&2)flags|=controlKey;if(mods&4)flags|=optionKey;if(mods&8)flags|=cmdKey;return flags;}
static uint32_t rustModifiers(NSUInteger mods){uint32_t flags=0;if(mods&1)flags|=0x200;if(mods&2)flags|=0x8;if(mods&4)flags|=0x1;if(mods&8)flags|=0x2000;return flags;}
static NSString *debugHotkey(NSString *key,NSUInteger mods){
 NSMutableArray *parts=[NSMutableArray array];if(mods&4)[parts addObject:@"ALT"];if(mods&2)[parts addObject:@"CONTROL"];if(mods&1)[parts addObject:@"SHIFT"];if(mods&8)[parts addObject:@"SUPER"];
 NSString *flags=parts.count?[parts componentsJoinedByString:@" | "]:@"0x0";uint32_t identifier=(rustModifiers(mods)<<16)|[codeIndices()[key]unsignedIntValue];
 return [NSString stringWithFormat:@"HotKey { mods: Modifiers(%@), key: %@, id: %u }",flags,key,identifier];
}
static NSNumber *mediaCode(NSString *key){return @{@"MediaPlayPause":@16,@"MediaTrackNext":@17,@"MediaTrackPrevious":@18,@"MediaFastForward":@19,@"MediaRewind":@20}[key];}
static NSString *chordKey(NSString *key,NSUInteger mods){return [NSString stringWithFormat:@"%lu:%@",(unsigned long)mods,key];}
@interface OttoShortcutRegistration:NSObject
@property uint32_t identity;
@property(copy)NSString *key;
@property NSUInteger modifiers;
@property(assign)EventHotKeyRef reference;
@property BOOL media;
@end
@implementation OttoShortcutRegistration @end
@interface OttoShortcutOwner:NSObject
@property uint64_t owner;
@property uint32_t signature;
@property uint32_t nextIdentity;
@property(assign)EventHandlerRef handler;
@property(assign)CFMachPortRef tap;
@property(assign)CFRunLoopSourceRef source;
@property(strong)NSMutableDictionary<NSString*,OttoShortcutRegistration*> *registrations;
@end
@implementation OttoShortcutOwner @end
static NSMutableDictionary<NSNumber*,OttoShortcutOwner*> *owners;
static uint32_t nextSignature=0x4f740000;
static OttoShortcutOwner *stateFor(uint64_t owner,BOOL create){
 if(!owners&&create)owners=[NSMutableDictionary dictionary];OttoShortcutOwner *state=owners[@(owner)];
 if(!state&&create){state=[OttoShortcutOwner new];state.owner=owner;state.signature=++nextSignature;state.registrations=[NSMutableDictionary dictionary];owners[@(owner)]=state;}
 return state;
}
static OSStatus hotkeyHandler(EventHandlerCallRef next,EventRef event,void *context){@autoreleasepool{
 OttoShortcutOwner *state=(__bridge OttoShortcutOwner*)context;if(!state.owner)return eventNotHandledErr;
 EventHotKeyID hotkey={0};OSStatus status=GetEventParameter(event,kEventParamDirectObject,typeEventHotKeyID,NULL,sizeof(hotkey),NULL,&hotkey);
 if(status!=noErr||hotkey.signature!=state.signature)return eventNotHandledErr;
 UInt32 kind=GetEventKind(event);if(kind!=kEventHotKeyPressed&&kind!=kEventHotKeyReleased)return eventNotHandledErr;
 for(OttoShortcutRegistration *registration in state.registrations.allValues){if(!registration.media&&registration.reference&&registration.identity==hotkey.id){ottoShortcutsEvent(state.owner,registration.identity,kind==kEventHotKeyPressed);return noErr;}}
 return eventNotHandledErr;
}}
static CGEventRef mediaHandler(CGEventTapProxy proxy,CGEventType type,CGEventRef event,void *context){@autoreleasepool{
 OttoShortcutOwner *state=(__bridge OttoShortcutOwner*)context;if(!state.owner||type!=(CGEventType)14)return event;
 NSEvent *native=[NSEvent eventWithCGEvent:event];if(native.type!=NSEventTypeSystemDefined||native.subtype!=8)return event;
 NSInteger data=native.data1;NSInteger code=(data&0xffff0000)>>16;NSUInteger mods=0;NSEventModifierFlags flags=native.modifierFlags;
 if(flags&NSEventModifierFlagShift)mods|=1;if(flags&NSEventModifierFlagControl)mods|=2;if(flags&NSEventModifierFlagOption)mods|=4;if(flags&NSEventModifierFlagCommand)mods|=8;
 for(OttoShortcutRegistration *registration in state.registrations.allValues){NSNumber *number=mediaCode(registration.key);if(registration.media&&number&&number.integerValue==code&&registration.modifiers==mods){ottoShortcutsEvent(state.owner,registration.identity,((data&0xff00)>>8)==0xa);return NULL;}}
 return event;
}}
static NSString *start(OttoShortcutOwner *state){
 if(state.handler)return nil;EventTypeSpec types[]={{kEventClassKeyboard,kEventHotKeyPressed},{kEventClassKeyboard,kEventHotKeyReleased}};
 EventHandlerRef handler=NULL;OSStatus status=InstallEventHandler(GetApplicationEventTarget(),hotkeyHandler,2,types,(__bridge void*)state,&handler);state.handler=handler;
 if(status!=noErr){int code=errno;return [NSString stringWithFormat:@"%s (os error %d)",strerror(code),code];}return nil;
}
static void stopMedia(OttoShortcutOwner *state){
 if(state.source){CFRunLoopRemoveSource(CFRunLoopGetMain(),state.source,kCFRunLoopCommonModes);CFRelease(state.source);state.source=NULL;}
 if(state.tap){CFMachPortInvalidate(state.tap);CFRelease(state.tap);state.tap=NULL;}
}
static NSString *startMedia(OttoShortcutOwner *state){
 if(state.tap||state.source)return nil;
 state.tap=CGEventTapCreate(kCGSessionEventTap,kCGHeadInsertEventTap,kCGEventTapOptionDefault,(CGEventMask)1<<14,mediaHandler,(__bridge void*)state);
 if(!state.tap)return @"Failed to watch media key event";
 state.source=CFMachPortCreateRunLoopSource(kCFAllocatorDefault,state.tap,0);
 if(!state.source){CFMachPortInvalidate(state.tap);CFRelease(state.tap);state.tap=NULL;return @"Failed to watch media key event";}
 CFRunLoopAddSource(CFRunLoopGetMain(),state.source,kCFRunLoopCommonModes);CGEventTapEnable(state.tap,true);return nil;
}
static NSString *registerChord(OttoShortcutOwner *state,NSDictionary *args,id *value){
 NSString *key=args[@"Key"];NSUInteger mods=[args[@"Modifiers"]unsignedIntegerValue];if(![key isKindOfClass:NSString.class])return @"native shortcut key is unavailable";
 NSNumber *scan=scancodes()[key],*media=mediaCode(key);NSString *lookup=chordKey(key,mods);
 if(!scan&&!media)return [NSString stringWithFormat:@"Unable to register hotkey: Unknown scancode for %@",key];
 NSString *failure=start(state);if(failure)return failure;
 if(media&&state.registrations[lookup])return [NSString stringWithFormat:@"HotKey already registered: %@",debugHotkey(key,mods)];
 OttoShortcutRegistration *registration=[OttoShortcutRegistration new];registration.identity=++state.nextIdentity;registration.key=key;registration.modifiers=mods;
 if(scan){
  EventHotKeyID identity={state.signature,registration.identity};EventHotKeyRef reference=NULL;OSStatus status=RegisterEventHotKey(scan.unsignedIntValue,carbonModifiers(mods),identity,GetApplicationEventTarget(),0,&reference);registration.reference=reference;
  if(status!=noErr)return [NSString stringWithFormat:@"Unable to register hotkey: RegisterEventHotKey failed for %@",key];
  state.registrations[lookup]=registration;
 }else{
  // Pinned source inserts media membership BEFORE attempting tap creation.
  // Preserve failed-tap membership/duplicate behavior and expose no fake ref.
  registration.media=YES;state.registrations[lookup]=registration;failure=startMedia(state);if(failure)return failure;
 }
 *value=@(registration.identity);return nil;
}
static NSString *unregisterChord(OttoShortcutOwner *state,NSDictionary *args){
 NSString *key=args[@"Key"];NSUInteger mods=[args[@"Modifiers"]unsignedIntegerValue];NSString *lookup=chordKey(key,mods);OttoShortcutRegistration *registration=state.registrations[lookup];
 if(!registration)return nil;
 // Revoke native dispatch identity before an OS unregistration can deliver a
 // pending event. Failed OS refs stay owned separately for teardown retry.
 [state.registrations removeObjectForKey:lookup];
 if(registration.media){BOOL any=NO;for(OttoShortcutRegistration *other in state.registrations.allValues)if(other.media){any=YES;break;}if(!any)stopMedia(state);return nil;}
 if(registration.reference&&UnregisterEventHotKey(registration.reference)!=noErr){
  // Keep the inaccessible reference owned for final cleanup, without reporting
  // a live registration or letting its stale id dispatch another callback.
  state.registrations[[NSString stringWithFormat:@"revoked:%u",registration.identity]]=registration;registration.identity=0;
  return [NSString stringWithFormat:@"Failed to unregister hotkey: %@",debugHotkey(key,mods)];
 }
 registration.reference=NULL;return nil;
}
static NSDictionary *snapshot(OttoShortcutOwner *state){
 NSMutableArray *records=[NSMutableArray array];for(OttoShortcutRegistration *item in state.registrations.allValues){if(!item.identity)continue;[records addObject:@{@"Identity":@(item.identity),@"Key":@{@"Key":item.key,@"Modifiers":@(item.modifiers)},@"Kind":item.media?@"media":@"carbon",@"ReferenceLive":item.media?@((BOOL)(state.tap&&state.source)):@((BOOL)(item.reference!=NULL))}];}
 return @{@"Owner":@(state.signature),@"Handler":@((BOOL)(state.handler!=NULL)),@"MediaTap":@((BOOL)(state.tap!=NULL)),@"MediaSource":@((BOOL)(state.source!=NULL)),@"Registrations":records};
}
static NSString *destroy(OttoShortcutOwner *state){
 if(!state)return nil;state.owner=0;NSString *failure=nil;
 for(NSString *lookup in state.registrations.allKeys){OttoShortcutRegistration *item=state.registrations[lookup];if(item.reference&&UnregisterEventHotKey(item.reference)!=noErr){if(!failure)failure=[NSString stringWithFormat:@"Failed to unregister hotkey: %@",debugHotkey(item.key,item.modifiers)];}else{item.reference=NULL;[state.registrations removeObjectForKey:lookup];}}
 if(state.handler){RemoveEventHandler(state.handler);state.handler=NULL;}stopMedia(state);return failure;
}
void otto_shortcuts_execute(uint64_t owner,uint64_t call,const char *operation,const char *arguments){@autoreleasepool{
 NSString *op=[NSString stringWithUTF8String:operation?:""];NSData *data=[[NSString stringWithUTF8String:arguments?:"null"]dataUsingEncoding:NSUTF8StringEncoding];id args=[NSJSONSerialization JSONObjectWithData:data options:NSJSONReadingFragmentsAllowed error:nil];
 void(^work)(void)=^{@autoreleasepool{
  if(!ottoShortcutsAllowed(owner,call)){ottoShortcutsComplete(owner,call,"null","native shortcut operation canceled");return;}
  OttoShortcutOwner *state=stateFor(owner,![op isEqual:@"close"]);NSString *failure=nil;id value=NSNull.null;
  if([op isEqual:@"start"]){failure=start(state);}
  else if([op isEqual:@"register"]){failure=registerChord(state,args,&value);}
  else if([op isEqual:@"unregister"]){failure=unregisterChord(state,args);}
  else if([op isEqual:@"state"]){value=snapshot(state);}
  else if([op isEqual:@"close"]){failure=destroy(state);if(!failure)[owners removeObjectForKey:@(owner)];}
  else failure=@"unknown native shortcut operation";
  NSData *encoded=[NSJSONSerialization dataWithJSONObject:value?:NSNull.null options:NSJSONWritingFragmentsAllowed error:nil];NSString *raw=[[NSString alloc]initWithData:encoded encoding:NSUTF8StringEncoding];ottoShortcutsComplete(owner,call,(char*)(raw.UTF8String?:"null"),(char*)failure.UTF8String);
 }};
 if(NSThread.isMainThread)work();else dispatch_async(dispatch_get_main_queue(),work);
}}
