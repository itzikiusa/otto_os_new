#ifndef OTTO_BACKGROUND_STATE_H
#define OTTO_BACKGROUND_STATE_H
#include <stdbool.h>
#include <stdint.h>

typedef struct {
  bool visible;
  bool occluded;
  bool batteryConserve;
  uint64_t revision;
} OttoBackgroundSnapshot;
typedef void (*OttoBackgroundCallback)(void *, OttoBackgroundSnapshot);

// Native-only NSWindow/WKWebView pointers; all AppKit operations are marshalled
// synchronously to its main queue. stop closes observer admission before return.
void *otto_background_start(void *window, void *webview, void *context,
  OttoBackgroundCallback callback, OttoBackgroundSnapshot *initial);
void otto_background_stop(void *observer);
#endif
