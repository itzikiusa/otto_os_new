//go:build darwin && cgo

package secrets

/*
#cgo LDFLAGS: -framework Security -framework CoreFoundation
#include <Security/Security.h>
#include <CoreFoundation/CoreFoundation.h>
#include <stdlib.h>
#include <stdbool.h>
static CFMutableDictionaryRef otto_query(const void *s,int sn,const void *a,int an) {
 CFMutableDictionaryRef q=CFDictionaryCreateMutable(NULL,0,&kCFTypeDictionaryKeyCallBacks,&kCFTypeDictionaryValueCallBacks);
 CFStringRef svc=CFStringCreateWithBytes(NULL,s,sn,kCFStringEncodingUTF8,false);
 CFStringRef acct=CFStringCreateWithBytes(NULL,a,an,kCFStringEncodingUTF8,false);
 if(!svc||!acct){if(svc)CFRelease(svc);if(acct)CFRelease(acct);CFRelease(q);return NULL;}
 CFDictionarySetValue(q,kSecClass,kSecClassGenericPassword);CFDictionarySetValue(q,kSecAttrService,svc);CFDictionarySetValue(q,kSecAttrAccount,acct);CFRelease(svc);CFRelease(acct);return q;
}
static OSStatus otto_get(const void*s,int sn,const void*a,int an,void**out,int*n) {
 CFMutableDictionaryRef q=otto_query(s,sn,a,an);if(!q)return errSecParam;
 CFDictionarySetValue(q,kSecReturnData,kCFBooleanTrue);CFDictionarySetValue(q,kSecMatchLimit,kSecMatchLimitOne);
 CFTypeRef result=NULL;OSStatus st=SecItemCopyMatching(q,&result);CFRelease(q);
 if(st==errSecSuccess){if(!result||CFGetTypeID(result)!=CFDataGetTypeID()){if(result)CFRelease(result);return errSecDecode;}
 CFDataRef data=(CFDataRef)result;*n=(int)CFDataGetLength(data);*out=malloc(*n?*n:1);if(!*out){CFRelease(result);return errSecAllocate;}if(*n)CFDataGetBytes(data,CFRangeMake(0,*n),*out);CFRelease(result);}return st;
}
static OSStatus otto_write(const void*s,int sn,const void*a,int an,const void*v,int vn,int add) {
 CFMutableDictionaryRef q=otto_query(s,sn,a,an);if(!q)return errSecParam;CFDataRef value=CFDataCreate(NULL,v,vn);OSStatus st;
 if(add){CFDictionarySetValue(q,kSecValueData,value);st=SecItemAdd(q,NULL);}else{CFMutableDictionaryRef attrs=CFDictionaryCreateMutable(NULL,0,&kCFTypeDictionaryKeyCallBacks,&kCFTypeDictionaryValueCallBacks);CFDictionarySetValue(attrs,kSecValueData,value);st=SecItemUpdate(q,attrs);CFRelease(attrs);}
 CFRelease(value);CFRelease(q);return st;
}
static OSStatus otto_delete(const void*s,int sn,const void*a,int an){CFMutableDictionaryRef q=otto_query(s,sn,a,an);if(!q)return errSecParam;OSStatus st=SecItemDelete(q);CFRelease(q);return st;}
static void otto_wipefree(void*p,int n){volatile unsigned char*b=p;for(int i=0;i<n;i++)b[i]=0;free(p);}
*/
import "C"
import (
	"fmt"
	"unicode/utf8"
	"unsafe"
)

type nativeBackend struct{}

func NewNativeBackend() Backend { return nativeBackend{} }
func nativeArgs(s, a string) (unsafe.Pointer, unsafe.Pointer, func()) {
	sp := C.CBytes([]byte(s))
	ap := C.CBytes([]byte(a))
	return sp, ap, func() { C.free(sp); C.free(ap) }
}
func (nativeBackend) Get(s, a string) (string, bool, error) {
	sp, ap, free := nativeArgs(s, a)
	defer free()
	var out unsafe.Pointer
	var n C.int
	st := C.otto_get(sp, C.int(len(s)), ap, C.int(len(a)), &out, &n)
	if st == C.errSecItemNotFound {
		return "", false, nil
	}
	if st != C.errSecSuccess {
		return "", false, fmt.Errorf("Keychain read OSStatus %d", int(st))
	}
	defer C.otto_wipefree(out, n)
	b := C.GoBytes(out, n)
	defer clear(b)
	if !utf8.Valid(b) {
		return "", false, fmt.Errorf("Keychain value is not UTF-8")
	}
	return string(b), true, nil
}
func (nativeBackend) Add(s, a, v string) (bool, error) {
	sp, ap, free := nativeArgs(s, a)
	defer free()
	vp := C.CBytes([]byte(v))
	defer C.otto_wipefree(vp, C.int(len(v)))
	st := C.otto_write(sp, C.int(len(s)), ap, C.int(len(a)), vp, C.int(len(v)), 1)
	if st == C.errSecDuplicateItem {
		return false, nil
	}
	if st != C.errSecSuccess {
		return false, fmt.Errorf("Keychain add OSStatus %d", int(st))
	}
	return true, nil
}
func (n nativeBackend) Set(s, a, v string) error {
	sp, ap, free := nativeArgs(s, a)
	defer free()
	vp := C.CBytes([]byte(v))
	defer C.otto_wipefree(vp, C.int(len(v)))
	st := C.otto_write(sp, C.int(len(s)), ap, C.int(len(a)), vp, C.int(len(v)), 0)
	if st == C.errSecItemNotFound {
		added, e := n.Add(s, a, v)
		if e != nil {
			return e
		}
		if added {
			return nil
		}
		st = C.otto_write(sp, C.int(len(s)), ap, C.int(len(a)), vp, C.int(len(v)), 0)
	}
	if st != C.errSecSuccess {
		return fmt.Errorf("Keychain update OSStatus %d", int(st))
	}
	return nil
}
func (nativeBackend) Delete(s, a string) error {
	sp, ap, free := nativeArgs(s, a)
	defer free()
	st := C.otto_delete(sp, C.int(len(s)), ap, C.int(len(a)))
	if st == C.errSecSuccess || st == C.errSecItemNotFound {
		return nil
	}
	return fmt.Errorf("Keychain delete OSStatus %d", int(st))
}
