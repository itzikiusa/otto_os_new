//go:build darwin && cgo

package wailsruntime

import (
 "encoding/json"
 "errors"
 "testing"
 "otto/internal/desktop/bridge"
)
func controlArgs(message string) bridge.FrameworkRuntimeArgs {raw,_:=json.Marshal(map[string]string{"message":message});return bridge.FrameworkRuntimeArgs{Object:-1,Method:0,Args:raw}}
func TestFrameworkNativeControlsPreserveExactTaggedMessages(t *testing.T){
 for _,message:=range []string{"wails:runtime:ready","wails:drag","wails:drag:doubleclick","wails:resize:n-resize","wails:resize:ne-resize","wails:resize:e-resize","wails:resize:se-resize","wails:resize:s-resize","wails:resize:sw-resize","wails:resize:w-resize","wails:resize:nw-resize",`wails:non-client-region:{"version":1,"regions":[{"kind":"caption","left":0,"top":0,"right":120,"bottom":40}]}`,`wails:non-client-region:{"version":1,"regions":[]}`} {
  actual,err:=nativeControlMessage(controlArgs(message));if err!=nil || actual!=message {t.Fatalf("original implicit control changed: %q %q %v",message,actual,err)}
 }
}
func TestFrameworkNativeControlsRejectUnknownSideChannels(t *testing.T){
 for _,message:=range []string{"wails:event:emit:approved","wails:resize:arbitrary","wails:drag:evil","wails:runtime:ready:evil",`{"type":"call","methodName":"foreign"}`,"",`wails:non-client-region:{"version":1,"regions":[{"kind":"evil","left":0,"top":0,"right":120,"bottom":40}]}`,`wails:non-client-region:{"version":1,"regions":[{"kind":"caption","left":0,"top":0,"right":0,"bottom":40}]}`,`wails:non-client-region:not-json`} {
  if _,err:=nativeControlMessage(controlArgs(message));!errors.Is(err,bridge.ErrUnauthorized){t.Fatalf("unrequested native control accepted %q: %v",message,err)}
 }
 for _,args:=range []bridge.FrameworkRuntimeArgs{{Object:0,Method:0,Args:controlArgs("wails:drag").Args},{Object:-1,Method:1,Args:controlArgs("wails:drag").Args},{Object:-1,Method:0,Args:json.RawMessage(`{"message":4}`)}} {
  if _,err:=nativeControlMessage(args);!errors.Is(err,bridge.ErrUnauthorized){t.Fatalf("forged control shape accepted: %v",err)}
 }
}
