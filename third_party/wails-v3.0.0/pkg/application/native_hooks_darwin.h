//go:build darwin && !ios && !server
#ifndef WAILS_OTTO_NATIVE_HOOKS_H
#define WAILS_OTTO_NATIVE_HOOKS_H
#include <stdbool.h>
int wailsOttoOnMainThread(void);
int wailsOttoConfigureStore(void *configuration, const char *identifier);
void *wailsOttoNativeView(void *window);
char *wailsOttoStoreIdentifier(void *view);
void *wailsOttoClaimNative(void *window, void *view);
int wailsOttoVerifyStore(void *state, const char *expected);
int wailsOttoNativeLive(void *state);
void wailsOttoMarkClosed(void *window);
int wailsOttoReleaseClosed(void *state);
#endif
