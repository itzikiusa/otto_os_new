//go:build darwin && cgo

#import <Cocoa/Cocoa.h>

int otto_bridge_set_badge(unsigned int count) {
    if (NSApp == nil) return 0;
    // Match Tauri's asynchronous native window update. The transport enforces
    // main as the one writer before reaching this platform function.
    dispatch_async(dispatch_get_main_queue(), ^{
        NSApplication *app = NSApp;
        if (app != nil) app.dockTile.badgeLabel = count == 0 ? @"" : [NSString stringWithFormat:@"%u", count];
    });
    return 1;
}
