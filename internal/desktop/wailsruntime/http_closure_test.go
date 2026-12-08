//go:build darwin && cgo

package wailsruntime

import (
 "io"
 "net/http"
 "net/http/httptest"
 "testing"
)

// These tagged-framework endpoints are handled before Transport.Handler, so
// the app's OUTERMOST Assets.Middleware must fence them as well as raw RPC.
func TestFrameworkOuterMiddlewareClosesOtherImplicitHTTPStateSurfaces(t *testing.T) {
 tr:=New()
 calls:=0
 next:=http.HandlerFunc(func(w http.ResponseWriter,r *http.Request){calls++;io.WriteString(w,"implicit-framework-handler")})
 for _,path:=range []string{"/wails/stream/poll","/wails/stream/send","/wails/stream/unknown","/wails/eventpayload/known-id","/wails/%73tream/poll","/wails/%65ventpayload/known-id"} {
  for _,method:=range []string{"GET","POST","HEAD"} {
   before:=calls
   rec:=httptest.NewRecorder()
   tr.Middleware(next).ServeHTTP(rec,httptest.NewRequest(method,path,nil))
   if rec.Code!=http.StatusForbidden || calls!=before {t.Fatalf("implicit endpoint escaped native authority: %s %s status%d",method,path,rec.Code)}
  }
 }
}
