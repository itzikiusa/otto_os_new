#ifndef OTTO_NATIVE_DELEGATE_LAYER_H
#define OTTO_NATIVE_DELEGATE_LAYER_H
#import <Cocoa/Cocoa.h>

// Native provider layers own their predecessor strongly and revoke their own
// callbacks before releasing a Go owner. A surviving upper layer can continue
// forwarding through an inert layer; final cleanup skips such inactive layers
// and restores the exact original delegate in either teardown order.
@protocol OttoNativeDelegateLayer <NSObject>
- (id<NSWindowDelegate>)ottoPreviousDelegate;
- (BOOL)ottoDelegateActive;
@end

static inline id<NSWindowDelegate> OttoLiveDelegate(id<NSWindowDelegate> delegate) {
    while ([delegate conformsToProtocol:@protocol(OttoNativeDelegateLayer)]) {
        id<OttoNativeDelegateLayer> layer = (id<OttoNativeDelegateLayer>)delegate;
        if ([layer ottoDelegateActive]) break;
        delegate = [layer ottoPreviousDelegate];
    }
    return delegate;
}
#endif
