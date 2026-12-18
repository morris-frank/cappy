//go:build darwin && cgo

// The icon's drop target: a clear view laid over the status button that
// takes file URLs dragged onto it and hands each dropped path to Go
// (goDropped, drop.go). It answers no click, its hitTest nil, so a press
// still reaches the button beneath it.
//
// cappyDragHover is the seam the popover springs open on: called with YES
// when a file drag enters the icon and NO when it leaves or drops, on the
// main thread; nil until something sets it.

#import "views.h"
#include "_cgo_export.h"

void (^cappyDragHover)(BOOL entered);

@interface CappyDropView : NSView
@end

@implementation CappyDropView
- (NSView *)hitTest:(NSPoint)point {
	return nil;
}

static BOOL cappyHasFiles(id<NSDraggingInfo> info) {
	return [info.draggingPasteboard canReadObjectForClasses:@[NSURL.class] options:@{NSPasteboardURLReadingFileURLsOnlyKey: @YES}];
}

- (NSDragOperation)draggingEntered:(id<NSDraggingInfo>)info {
	if (!cappyHasFiles(info)) return NSDragOperationNone;
	if (cappyDragHover) cappyDragHover(YES);
	return NSDragOperationCopy;
}

- (void)draggingExited:(id<NSDraggingInfo>)info {
	if (cappyDragHover) cappyDragHover(NO);
}

- (BOOL)performDragOperation:(id<NSDraggingInfo>)info {
	if (cappyDragHover) cappyDragHover(NO);
	NSArray<NSURL *> *urls = [info.draggingPasteboard readObjectsForClasses:@[NSURL.class] options:@{NSPasteboardURLReadingFileURLsOnlyKey: @YES}];
	for (NSURL *url in urls) {
		goDropped(cappyHandle, (char *)url.path.fileSystemRepresentation);
	}
	return urls.count > 0;
}
@end

void cappyInstallDrop(NSStatusBarButton *button) {
	CappyDropView *v = [[CappyDropView alloc] initWithFrame:button.bounds];
	v.autoresizingMask = NSViewWidthSizable | NSViewHeightSizable;
	[v registerForDraggedTypes:@[NSPasteboardTypeFileURL]];
	[button addSubview:v];
}
