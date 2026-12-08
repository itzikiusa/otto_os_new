//go:build darwin
//
//  Application.m
//
//  Created by Lea Anthony on 10/10/21.
//

#import <Foundation/Foundation.h>
#include <string.h>
#import <Cocoa/Cocoa.h>
#import "WailsContext.h"
#import "Application.h"
#import "AppDelegate.h"
#import "WindowDelegate.h"
#import "WailsMenu.h"
#import "WailsMenuItem.h"

// Go calls these C entrypoints without a caller-owned Cocoa autorelease pool.
// Each queued main-thread operation must drain its own temporary references;
// NSApp's event pool does not cover arbitrary GCD/cgo work between events.
#undef ON_MAIN_THREAD
#define ON_MAIN_THREAD(str) dispatch_async(dispatch_get_main_queue(), ^{ @autoreleasepool { str; } });

WailsContext* Create(const char* title, int width, int height, int frameless, int resizable, int zoomable, int fullscreen, int fullSizeContent, int hideTitleBar, int titlebarAppearsTransparent, int hideTitle, int useToolbar, int hideToolbarSeparator, int webviewIsTransparent, int alwaysOnTop, int hideWindowOnClose, const char *appearance, int windowIsTranslucent, int contentProtection, int devtoolsEnabled, int defaultContextMenuEnabled, int windowStartState, int startsHidden, int minWidth, int minHeight, int maxWidth, int maxHeight, bool fraudulentWebsiteWarningEnabled, struct Preferences preferences, int singleInstanceLockEnabled, const char* singleInstanceUniqueId, bool enableDragAndDrop, bool disableWebViewDragAndDrop, int disableEscapeExitsFullscreen) {
    @autoreleasepool {

    [NSApplication sharedApplication];

    WailsContext *result = [WailsContext new];

    result.devtoolsEnabled = devtoolsEnabled;
    result.defaultContextMenuEnabled = defaultContextMenuEnabled;

    if ( windowStartState == WindowStartsFullscreen ) {
        fullscreen = 1;
    }

    [result CreateWindow:width :height :frameless :resizable :zoomable :fullscreen :fullSizeContent :hideTitleBar :titlebarAppearsTransparent :hideTitle :useToolbar :hideToolbarSeparator :webviewIsTransparent :hideWindowOnClose :safeInit(appearance) :windowIsTranslucent :minWidth :minHeight :maxWidth :maxHeight :fraudulentWebsiteWarningEnabled :preferences :enableDragAndDrop :disableWebViewDragAndDrop :disableEscapeExitsFullscreen];
    if (result.websiteDataStoreSelectionFailed) {
        [result release];
        return NULL;
    }
    [result SetTitle:safeInit(title)];
    [result Center];

    if (contentProtection == 1 &&
        [result.mainWindow respondsToSelector:@selector(setSharingType:)]) {
        [result.mainWindow setSharingType:NSWindowSharingNone];
    }

    switch( windowStartState ) {
        case WindowStartsMaximised:
            [result.mainWindow zoom:nil];
            break;
        case WindowStartsMinimised:
            //TODO: Can you start a mac app minimised?
            break;
    }

    if ( startsHidden == 1 ) {
        result.startHidden = true;
    }

    if ( fullscreen == 1 ) {
        result.startFullscreen = true;
    }

    if ( singleInstanceLockEnabled == 1 ) {
        result.singleInstanceLockEnabled = true;
        result.singleInstanceUniqueId = safeInit(singleInstanceUniqueId);
    }

    result.alwaysOnTop = alwaysOnTop;
    result.hideOnClose = hideWindowOnClose;

    return result;
    }
}

void ExecJS(void* inctx, const char *script) {
    @autoreleasepool {
        WailsContext *ctx = (__bridge WailsContext*) inctx;
        // safeInit returns +0. dispatch_async copies the block and retains its
        // captured string until execution; no explicit string release is owed.
        NSString *nsscript = safeInit(script);
        ON_MAIN_THREAD(
           [ctx ExecJS:nsscript];
        );
    }
}

void SetTitle(void* inctx, const char *title) {
    WailsContext *ctx = (__bridge WailsContext*) inctx;
    NSString *_title = safeInit(title);
    ON_MAIN_THREAD(
       [ctx SetTitle:_title];
    );
}


void SetBackgroundColour(void *inctx, int r, int g, int b, int a) {
    WailsContext *ctx = (__bridge WailsContext*) inctx;
    ON_MAIN_THREAD(
       [ctx SetBackgroundColour:r :g :b :a];
    );
}

void SetSize(void* inctx, int width, int height) {
    WailsContext *ctx = (__bridge WailsContext*) inctx;
    ON_MAIN_THREAD(
       [ctx SetSize:width :height];
    );
}

void SetAlwaysOnTop(void* inctx, int onTop) {
    WailsContext *ctx = (__bridge WailsContext*) inctx;
    ON_MAIN_THREAD(
       [ctx SetAlwaysOnTop:onTop];
    );
}

void SetMinSize(void* inctx, int width, int height) {
    WailsContext *ctx = (__bridge WailsContext*) inctx;
    ON_MAIN_THREAD(
       [ctx SetMinSize:width :height];
    );
}

void SetMaxSize(void* inctx, int width, int height) {
    WailsContext *ctx = (__bridge WailsContext*) inctx;
    ON_MAIN_THREAD(
       [ctx SetMaxSize:width :height];
    );
}

void SetPosition(void* inctx, int x, int y) {
    WailsContext *ctx = (__bridge WailsContext*) inctx;
    ON_MAIN_THREAD(
       [ctx SetPosition:x :y];
    );
}

void Center(void* inctx) {
    WailsContext *ctx = (__bridge WailsContext*) inctx;
    // Startup restores the imported physical frame synchronously in
    // OnNativeReady. Do not queue an earlier Center behind that restore.
    if ([NSThread isMainThread]) {
        [ctx Center];
    } else {
        ON_MAIN_THREAD(
           [ctx Center];
        );
    }
}

void Fullscreen(void* inctx) {
    WailsContext *ctx = (__bridge WailsContext*) inctx;
    ON_MAIN_THREAD(
       [ctx Fullscreen];
    );
}

void UnFullscreen(void* inctx) {
    WailsContext *ctx = (__bridge WailsContext*) inctx;
    ON_MAIN_THREAD(
       [ctx UnFullscreen];
    );
}

void Minimise(void* inctx) {
    WailsContext *ctx = (__bridge WailsContext*) inctx;
    ON_MAIN_THREAD(
       [ctx Minimise];
    );
}

void UnMinimise(void* inctx) {
    WailsContext *ctx = (__bridge WailsContext*) inctx;
    ON_MAIN_THREAD(
       [ctx UnMinimise];
    );
}

void Maximise(void* inctx) {
    WailsContext *ctx = (__bridge WailsContext*) inctx;
    ON_MAIN_THREAD(
       [ctx Maximise];
    );
}

void ToggleMaximise(void* inctx) {
    WailsContext *ctx = (__bridge WailsContext*) inctx;
    ON_MAIN_THREAD(
       [ctx ToggleMaximise];
    );
}

const char* GetSize(void *inctx) {
    WailsContext *ctx = (__bridge WailsContext*) inctx;
    NSRect frame = [ctx.mainWindow frame];
    NSString *result = [NSString stringWithFormat:@"%d,%d", (int)frame.size.width, (int)frame.size.height];
    return [result UTF8String];
}

const char* GetPosition(void *inctx) {
    WailsContext *ctx = (__bridge WailsContext*) inctx;
    NSScreen* screen = [ctx getCurrentScreen];
    NSRect windowFrame = [ctx.mainWindow frame];
    NSRect screenFrame = [screen visibleFrame];
    int x = windowFrame.origin.x - screenFrame.origin.x;
    int y = windowFrame.origin.y - screenFrame.origin.y;
    y = screenFrame.size.height - y - windowFrame.size.height;
    NSString *result = [NSString stringWithFormat:@"%d,%d",x,y];
    return [result UTF8String];
}

const bool IsFullScreen(void *inctx) {
    WailsContext *ctx = (__bridge WailsContext*) inctx;
    return [ctx IsFullScreen];
}

const bool IsMinimised(void *inctx) {
    WailsContext *ctx = (__bridge WailsContext*) inctx;
    return [ctx IsMinimised];
}

const bool IsMaximised(void *inctx) {
    WailsContext *ctx = (__bridge WailsContext*) inctx;
    return [ctx IsMaximised];
}

void UnMaximise(void* inctx) {
    WailsContext *ctx = (__bridge WailsContext*) inctx;
    ON_MAIN_THREAD(
       [ctx UnMaximise];
    );
}

void Quit(void *inctx) {
    WailsContext *ctx = (__bridge WailsContext*) inctx;
    [NSApp stop:ctx];
    [NSApp abortModal];
}

void Hide(void *inctx) {
    WailsContext *ctx = (__bridge WailsContext*) inctx;
    ON_MAIN_THREAD(
       [ctx Hide];
    );
}

void Show(void *inctx) {
    WailsContext *ctx = (__bridge WailsContext*) inctx;
    ON_MAIN_THREAD(
       [ctx Show];
    );
}


void HideApplication(void *inctx) {
    WailsContext *ctx = (__bridge WailsContext*) inctx;
    ON_MAIN_THREAD(
       [ctx HideApplication];
    );
}

void ShowApplication(void *inctx) {
    WailsContext *ctx = (__bridge WailsContext*) inctx;
    ON_MAIN_THREAD(
       [ctx ShowApplication];
    );
}

NSString* safeInit(const char* input) {
    NSString *result = nil;
    if (input != nil) {
        result = [NSString stringWithUTF8String:input];
    }
    return result;
}

void MessageDialog(void *inctx, const char* dialogType, const char* title, const char* message, const char* button1, const char* button2, const char* button3, const char* button4, const char* defaultButton, const char* cancelButton, void* iconData, int iconDataLength) {
    WailsContext *ctx = (__bridge WailsContext*) inctx;

    NSString *_dialogType = safeInit(dialogType);
    NSString *_title = safeInit(title);
    NSString *_message = safeInit(message);
    NSString *_button1 = safeInit(button1);
    NSString *_button2 = safeInit(button2);
    NSString *_button3 = safeInit(button3);
    NSString *_button4 = safeInit(button4);
    NSString *_defaultButton = safeInit(defaultButton);
    NSString *_cancelButton = safeInit(cancelButton);

    ON_MAIN_THREAD(
                   [ctx MessageDialog:_dialogType :_title :_message :_button1 :_button2 :_button3 :_button4 :_defaultButton :_cancelButton :iconData :iconDataLength];
    )
}

void OpenFileDialog(void *inctx, const char* title, const char* defaultFilename, const char* defaultDirectory, int allowDirectories, int allowFiles, int canCreateDirectories, int treatPackagesAsDirectories, int resolveAliases, int showHiddenFiles, int allowMultipleSelection, const char* filters) {

    WailsContext *ctx = (__bridge WailsContext*) inctx;
    NSString *_title = safeInit(title);
    NSString *_defaultFilename = safeInit(defaultFilename);
    NSString *_defaultDirectory = safeInit(defaultDirectory);
    NSString *_filters = safeInit(filters);

    ON_MAIN_THREAD(
                   [ctx OpenFileDialog:_title :_defaultFilename :_defaultDirectory :allowDirectories :allowFiles :canCreateDirectories :treatPackagesAsDirectories :resolveAliases :showHiddenFiles :allowMultipleSelection :_filters];
    )
}

void SaveFileDialog(void *inctx, const char* title, const char* defaultFilename, const char* defaultDirectory, int canCreateDirectories, int treatPackagesAsDirectories, int showHiddenFiles, const char* filters) {

    WailsContext *ctx = (__bridge WailsContext*) inctx;
    NSString *_title = safeInit(title);
    NSString *_defaultFilename = safeInit(defaultFilename);
    NSString *_defaultDirectory = safeInit(defaultDirectory);
    NSString *_filters = safeInit(filters);

    ON_MAIN_THREAD(
                   [ctx SaveFileDialog:_title :_defaultFilename :_defaultDirectory :canCreateDirectories :treatPackagesAsDirectories :showHiddenFiles :_filters];
    )
}

void AppendRole(void *inctx, void *inMenu, int role) {
    WailsContext *ctx = (__bridge WailsContext*) inctx;
    WailsMenu *menu = (__bridge WailsMenu*) inMenu;
    [menu appendRole :ctx :role];
}

void* NewMenu(const char *name) {
    NSString *title = @"";
    if (name != nil) {
        title = [NSString stringWithUTF8String:name];
    }
    WailsMenu *result = [[WailsMenu new] initWithNSTitle:title];
    return result;
}

void AppendSubmenu(void* inparent, void* inchild) {
    WailsMenu *parent = (__bridge WailsMenu*) inparent;
    WailsMenu *child = (__bridge WailsMenu*) inchild;
    [parent appendSubmenu:child];
}

void SetAsApplicationMenu(void *inctx, void *inMenu) {
    WailsContext *ctx = (__bridge WailsContext*) inctx;
    WailsMenu *menu = (__bridge WailsMenu*) inMenu;
    ctx.applicationMenu = menu;
}

void UpdateApplicationMenu(void *inctx) {
    WailsContext *ctx = (__bridge WailsContext*) inctx;
    ON_MAIN_THREAD(
                   NSApplication *app = [NSApplication sharedApplication];
                   [app setMainMenu:ctx.applicationMenu];
    )
}

void SetAbout(void *inctx, const char* title, const char* description, void* imagedata, int datalen) {
    WailsContext *ctx = (__bridge WailsContext*) inctx;
    NSString *_title = safeInit(title);
    NSString *_description = safeInit(description);

    [ctx SetAbout :_title :_description :imagedata :datalen];
}

void* AppendMenuItem(void* inctx, void* inMenu, const char* label, const char* shortcutKey, int modifiers, int disabled, int checked, int menuItemID) {
    WailsContext *ctx = (__bridge WailsContext*) inctx;
    WailsMenu *menu = (__bridge WailsMenu*) inMenu;
    NSString *_label = safeInit(label);
    NSString *_shortcutKey = safeInit(shortcutKey);

    return [menu AppendMenuItem:ctx :_label :_shortcutKey :modifiers :disabled :checked :menuItemID];
}

void UpdateMenuItem(void* nsmenuitem, int checked) {
    ON_MAIN_THREAD(
        WailsMenuItem *menuItem = (__bridge WailsMenuItem*) nsmenuitem;
        [menuItem setState:(checked == 1?NSControlStateValueOn:NSControlStateValueOff)];
                   )
}


void AppendSeparator(void* inMenu) {
    WailsMenu *menu = (__bridge WailsMenu*) inMenu;
    [menu AppendSeparator];
}


bool IsNotificationAvailable(void *inctx) {
    WailsContext *ctx = (__bridge WailsContext*)inctx;
    return [ctx IsNotificationAvailable];
}

bool CheckBundleIdentifier(void *inctx) {
    WailsContext *ctx = (__bridge WailsContext*)inctx;
    return [ctx CheckBundleIdentifier];
}

bool EnsureDelegateInitialized(void *inctx) {
    WailsContext *ctx = (__bridge WailsContext*)inctx;
    return [ctx EnsureDelegateInitialized];
}

void RequestNotificationAuthorization(void *inctx, int channelID) {
    WailsContext *ctx = (__bridge WailsContext*)inctx;
    [ctx RequestNotificationAuthorization:channelID];
}

void CheckNotificationAuthorization(void *inctx, int channelID) {
    WailsContext *ctx = (__bridge WailsContext*)inctx;
    [ctx CheckNotificationAuthorization:channelID];
}

void SendNotification(void *inctx, int channelID, const char *identifier, const char *title, const char *subtitle, const char *body, const char *data_json) {
    WailsContext *ctx = (__bridge WailsContext*)inctx;
    [ctx SendNotification:channelID :identifier :title :subtitle :body :data_json];
}

void SendNotificationWithActions(void *inctx, int channelID, const char *identifier, const char *title, const char *subtitle, const char *body, const char *categoryId, const char *actions_json) {
    WailsContext *ctx = (__bridge WailsContext*)inctx;

    [ctx SendNotificationWithActions:channelID :identifier :title :subtitle :body :categoryId :actions_json];
}

void RegisterNotificationCategory(void *inctx, int channelID, const char *categoryId, const char *actions_json, bool hasReplyField, const char *replyPlaceholder, const char *replyButtonTitle) {
    WailsContext *ctx = (__bridge WailsContext*)inctx;

    [ctx RegisterNotificationCategory:channelID :categoryId :actions_json :hasReplyField :replyPlaceholder :replyButtonTitle];
}

void RemoveNotificationCategory(void *inctx, int channelID, const char *categoryId) {
    WailsContext *ctx = (__bridge WailsContext*)inctx;

    [ctx RemoveNotificationCategory:channelID :categoryId];
}

void RemoveAllPendingNotifications(void *inctx) {
    WailsContext *ctx = (__bridge WailsContext*)inctx;
    [ctx RemoveAllPendingNotifications];
}

void RemovePendingNotification(void *inctx, const char *identifier) {
    WailsContext *ctx = (__bridge WailsContext*)inctx;
    [ctx RemovePendingNotification:identifier];
}

void RemoveAllDeliveredNotifications(void *inctx) {
    WailsContext *ctx = (__bridge WailsContext*)inctx;
    [ctx RemoveAllDeliveredNotifications];
}

void RemoveDeliveredNotification(void *inctx, const char *identifier) {
    WailsContext *ctx = (__bridge WailsContext*)inctx;
    [ctx RemoveDeliveredNotification:identifier];
}


void Run(void *inctx, const char* url) {
    @autoreleasepool {
    WailsContext *ctx = (__bridge WailsContext*) inctx;
    NSApplication *app = [NSApplication sharedApplication];
    AppDelegate* delegate = [AppDelegate new];
    [app setDelegate:(id)delegate];
    ctx.appdelegate = delegate;
    delegate.mainWindow = ctx.mainWindow;
    delegate.alwaysOnTop = ctx.alwaysOnTop;
    delegate.startHidden = ctx.startHidden;
    delegate.singleInstanceLockEnabled = ctx.singleInstanceLockEnabled;
    delegate.singleInstanceUniqueId = ctx.singleInstanceUniqueId;
    delegate.startFullscreen = ctx.startFullscreen;

    // safeInit returns an autoreleased (+0) string owned by this pool.
    NSString *_url = safeInit(url);
    [ctx loadRequest:_url];

    [app setMainMenu:ctx.applicationMenu];
    }
}

void* OttoNativeWindow(void* inctx) {
    @autoreleasepool {
    if (![NSThread isMainThread]) return NULL;
    WailsContext *ctx = (__bridge WailsContext*)inctx;
    return (__bridge void*)ctx.mainWindow;
    }
}

void* OttoNativeWebView(void* inctx) {
    @autoreleasepool {
    if (![NSThread isMainThread]) return NULL;
    WailsContext *ctx = (__bridge WailsContext*)inctx;
    return (__bridge void*)ctx.webview;
    }
}

// Return observations only for the exact original primary native objects.
char* OttoWebsiteDataStoreIdentifier(void* inctx, void* expectedWindow, void* expectedView) {
    @autoreleasepool {
        if (![NSThread isMainThread] || !inctx || !expectedWindow || !expectedView) return NULL;
        WailsContext *ctx = (__bridge WailsContext*)inctx;
        if ((__bridge void*)ctx.mainWindow != expectedWindow || (__bridge void*)ctx.webview != expectedView) return NULL;
        if (@available(macOS 14.0, *)) {
            NSUUID *identifier = ctx.webview.configuration.websiteDataStore.identifier;
            if (identifier) return strdup(identifier.UUIDString.lowercaseString.UTF8String);
        }
        return NULL;
    }
}
int OttoVerifyWebsiteDataStoreIdentifier(void* inctx, void* expectedWindow, void* expectedView, const char* expected) {
    @autoreleasepool {
        if (![NSThread isMainThread] || !inctx || !expectedWindow || !expectedView || !expected) return 0;
        WailsContext *ctx = (__bridge WailsContext*)inctx;
        if ((__bridge void*)ctx.mainWindow != expectedWindow || (__bridge void*)ctx.webview != expectedView) return 0;
        if (@available(macOS 14.0, *)) {
            NSString *text = [NSString stringWithUTF8String:expected];
            if (!text) return 0;
            NSUUID *wanted = [[[NSUUID alloc] initWithUUIDString:text] autorelease];
            return wanted && [ctx.webview.configuration.websiteDataStore.identifier isEqual:wanted];
        }
        return 0;
    }
}

// Explicitly own the original +alloc across actual close; never combine an
// owner release with NSWindow's implicit release-on-close behavior.
int OttoOwnPrimaryClose(void* inctx, void* expectedWindow) {
    @autoreleasepool {
        if (![NSThread isMainThread] || !inctx || !expectedWindow) return 0;
        WailsContext *ctx = (__bridge WailsContext*)inctx;
        if ((__bridge void*)ctx.mainWindow != expectedWindow) return 0;
        ctx.mainWindow.releasedWhenClosed = NO;
        return 1;
    }
}

// Opt-in owner boundary for an actual primary NSWindowWillClose event. The
// menu/application/asset context remains live for secondary windows. Pinned
// v2.17.0 CreateWindow assigns +alloc/+new objects to retaining properties
// before adding them to the native view graph (manual reference counting).
int OttoReleaseClosedPrimary(void* inctx, void* expectedWindow, void* expectedView) {
    @autoreleasepool {
    if (![NSThread isMainThread] || !inctx) return 0;
    WailsContext *ctx = (__bridge WailsContext*)inctx;
    if (!ctx.mainWindow && !ctx.webview) return 1;
    if ((__bridge void*)ctx.mainWindow != expectedWindow ||
        (__bridge void*)ctx.webview != expectedView) return 0;
    WailsWindow *window = [ctx.mainWindow retain];
    WailsWebView *webview = [ctx.webview retain];
    WKUserContentController *controller = [ctx.userContentController retain];
    [webview stopLoading];
    webview.navigationDelegate = nil;
    webview.UIDelegate = nil;
    [controller removeScriptMessageHandlerForName:@"external"];
    [webview removeFromSuperview];
    ctx.webview = nil;
    [webview release]; // Balance CreateWindow's [WailsWebView alloc].
    ctx.userContentController = nil;
    [controller release]; // Balance CreateWindow's [WKUserContentController new].
    AppDelegate *delegate = (AppDelegate*)ctx.appdelegate;
    if (delegate.mainWindow == window) delegate.mainWindow = nil;
    ctx.mainWindow = nil;
    // OttoOwnPrimaryClose disabled implicit close release before navigation.
    // Balance only CreateWindow's original WailsWindow allocation here, once.
    [window release];
    // Release the temporary guards; other owners' references are untouched.
    [webview release];
    [controller release];
    [window release];
    return 1;
    }
}

void RunMainLoop(void) {
    NSApplication *app = [NSApplication sharedApplication];
    [app run];
}

void ReleaseContext(void *inctx) {
    WailsContext *ctx = (__bridge WailsContext*) inctx;
    [ctx release];
}

// Credit: https://stackoverflow.com/q/33319295
void WindowPrint(void *inctx) {

#if MAC_OS_X_VERSION_MAX_ALLOWED >= 110000
	if (@available(macOS 11.0, *)) {
        ON_MAIN_THREAD(
            WailsContext *ctx = (__bridge WailsContext*) inctx;
            WKWebView* webView = ctx.webview;

            // I think this should be exposed as a config
            // It directly affects the printed output/PDF
            NSPrintInfo *pInfo = [NSPrintInfo sharedPrintInfo];
            pInfo.horizontalPagination = NSPrintingPaginationModeAutomatic;
            pInfo.verticalPagination = NSPrintingPaginationModeAutomatic;
            pInfo.verticallyCentered = YES;
            pInfo.horizontallyCentered = YES;
            pInfo.orientation = NSPaperOrientationLandscape;
            pInfo.leftMargin = 0;
            pInfo.rightMargin = 0;
            pInfo.topMargin = 0;
            pInfo.bottomMargin = 0;

            NSPrintOperation *po = [webView printOperationWithPrintInfo:pInfo];
            po.showsPrintPanel = YES;
            po.showsProgressPanel = YES;

            po.view.frame = webView.bounds;

            [po runOperationModalForWindow:ctx.mainWindow delegate:ctx.mainWindow.delegate didRunSelector:nil contextInfo:nil];
        )
	}
#endif
}
