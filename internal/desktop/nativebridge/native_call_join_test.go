//go:build darwin && cgo

package nativebridge

import (
 "context"
 "errors"
 "testing"
 "time"
)

func TestJoinedNativeCallbackWaitsForActualRunningReturnAfterCancellation(t *testing.T){
 ctx,cancel:=context.WithCancel(context.Background());defer cancel()
 callbackEntered:=make(chan struct{});releaseCallback:=make(chan struct{});actualDone:=make(chan error,1)
 go func(){close(callbackEntered);<-releaseCallback;actualDone<-nil}()
 <-callbackEntered
 waited:=make(chan error,1);go func(){waited<-waitNativeCall(ctx,actualDone,true)}()
 cancel()
 select {case err:=<-waited:t.Fatalf("cancellation falsely joined running callback: %v",err);case <-time.After(20*time.Millisecond):}
 close(releaseCallback)
 select {case err:=<-waited:if err!=nil{t.Fatal(err)};case <-time.After(time.Second):t.Fatal("actual callback return did not complete joined owner")}
}
func TestJoinedNativeCallbackCanceledBeforeEntryStillRequiresDispatchAcknowledgment(t *testing.T){
 ctx,cancel:=context.WithCancel(context.Background());cancel()
 actualDone:=make(chan error,1);waited:=make(chan error,1)
 go func(){waited<-waitNativeCall(ctx,actualDone,true)}()
 select {case err:=<-waited:t.Fatalf("canceled queue inferred callback absence: %v",err);case <-time.After(20*time.Millisecond):}
 // The actual dispatcher performs its existing ctx check and reports rejection
 // instead of entering the effect. Cancellation itself is never the join.
 actualDone<-ctx.Err()
 select {case err:=<-waited:if !errors.Is(err,context.Canceled){t.Fatal(err)};case <-time.After(time.Second):t.Fatal("dispatch rejection not acknowledged")}
}
func TestOrdinaryNativeCallerKeepsOriginalCancellationSemantics(t *testing.T){
 ctx,cancel:=context.WithCancel(context.Background());cancel()
 done:=make(chan error,1)
 if err:=waitNativeCall(ctx,done,false);!errors.Is(err,context.Canceled){t.Fatalf("ordinary native context changed: %v",err)}
}
func TestJoinedNativeCallerCannotUseUnjoinedPlatformFallback(t *testing.T){
 host,caller:=captured(t,&callerDriver{})
 effect:=func(NativeView)error{t.Fatal("unjoined platform fallback executed");return nil}
 if err:=host.WithNativeCallerJoined(context.Background(),caller,effect);!errors.Is(err,ErrPlatform){t.Fatalf("missing actual joined platform accepted: %v",err)}
 ctx,cancel:=context.WithCancel(context.Background());cancel()
 if err:=host.WithNativeCallerJoined(ctx,caller,effect);!errors.Is(err,context.Canceled){t.Fatal(err)}
}
