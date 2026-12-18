// What the adapter's Objective-C files share: the bar's handle for a press.

#import <AppKit/AppKit.h>

extern uintptr_t cappyHandle;

// cappyDragHover is called YES when a file drag enters the icon and NO when it
// leaves or drops (drop.m); nil until a view that springs open on it sets it.
extern void (^cappyDragHover)(BOOL entered);
