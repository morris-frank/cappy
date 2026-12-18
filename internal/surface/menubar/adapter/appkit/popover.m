//go:build darwin && cgo

// The popover and its web view, in a file of their own because appkit.go
// exports Go functions, and cgo copies that file's preamble into two
// translation units: a class defined there would be defined twice.
//
// A left click on the status button toggles a transient NSPopover whose
// content is one WKWebView, transparent over the popover's own material. It
// activates the app as it opens so the page's fields take the keyboard, and
// the hidden Edit menu (appkit.go) gives them ⌘V and the rest. The page posts
// to the "cappy" handler, which hands Go the JSON as it came (goPageMessage),
// and its view's natural height to "size", which the popover takes as its
// own, capped to the screen: no Go rule is in a height.
// A file dragged over the web view shows the page's drop zone and a drop
// hands Go its path, or a web drop's URL where it has no path (goDropped, drop.go),
// rather than letting WebKit navigate to it; what the page then says of the
// drop is Go's to report, never assumed here.

#import <AppKit/AppKit.h>
#import <WebKit/WebKit.h>
#include "_cgo_export.h"

uintptr_t cappyHandle;

static NSPopover *gPopover;
static WKWebView *gWeb;
static NSStatusBarButton *gButton;
static id gToggle, gPage, gSize;

// The popover's size: the Figma board's 380-point width, and a first height
// until the page reports its own (CappySize).
static const CGFloat popoverWidth = 380, popoverHeight = 620;

// popoverMargin is what a capped popover leaves of the screen's visible
// height, for the arrow and the menu bar's gap.
static const CGFloat popoverMargin = 24, popoverMinHeight = 160;

static void showPopover(void) {
	if (gPopover.shown) return;
	[NSApp activateIgnoringOtherApps:YES];
	[gPopover showRelativeToRect:gButton.bounds ofView:gButton preferredEdge:NSRectEdgeMinY];
	[gWeb.window makeKeyWindow];
	[gWeb.window makeFirstResponder:gWeb];
}

static void evalPage(NSString *js) {
	[gWeb evaluateJavaScript:js completionHandler:nil];
}

@interface CappyToggle : NSObject
@end

@implementation CappyToggle
- (void)toggle:(id)sender {
	if (gPopover.shown) [gPopover performClose:sender];
	else showPopover();
}
@end

@interface CappyPage : NSObject <WKScriptMessageHandler>
@end

@implementation CappyPage
- (void)userContentController:(WKUserContentController *)c didReceiveScriptMessage:(WKScriptMessage *)m {
	if (![m.body isKindOfClass:NSString.class]) return;
	goPageMessage(cappyHandle, (char *)[(NSString *)m.body UTF8String]);
}
@end

@interface CappySize : NSObject <WKScriptMessageHandler>
@end

@implementation CappySize
- (void)userContentController:(WKUserContentController *)c didReceiveScriptMessage:(WKScriptMessage *)m {
	if (![m.body isKindOfClass:NSNumber.class]) return;
	NSScreen *screen = gButton.window.screen ?: NSScreen.mainScreen;
	CGFloat cap = screen.visibleFrame.size.height - popoverMargin;
	CGFloat h = MAX(popoverMinHeight, MIN([(NSNumber *)m.body doubleValue], cap));
	if (fabs(gPopover.contentSize.height - h) < 1) return;
	gPopover.contentSize = NSMakeSize(popoverWidth, h);
}
@end

// droppable is what a drag carries that the drop zone takes: file paths,
// else web URLs, else nothing.
static NSArray<NSString *> *droppable(id<NSDraggingInfo> info) {
	NSArray<NSURL *> *urls = [info.draggingPasteboard readObjectsForClasses:@[NSURL.class] options:nil];
	NSMutableArray<NSString *> *out = [NSMutableArray array];
	for (NSURL *u in urls) {
		if (u.isFileURL) [out addObject:u.path];
		else if ([u.scheme isEqualToString:@"https"] || [u.scheme isEqualToString:@"http"]) [out addObject:u.absoluteString];
	}
	return out;
}

@interface CappyWebView : WKWebView
@end

@implementation CappyWebView
- (NSDragOperation)draggingEntered:(id<NSDraggingInfo>)info {
	if (droppable(info).count == 0) return [super draggingEntered:info];
	evalPage(@"cappy.dropping(true)");
	return NSDragOperationCopy;
}
- (NSDragOperation)draggingUpdated:(id<NSDraggingInfo>)info {
	if (droppable(info).count == 0) return [super draggingUpdated:info];
	return NSDragOperationCopy;
}
- (void)draggingExited:(id<NSDraggingInfo>)info {
	evalPage(@"cappy.dropping(false)");
	[super draggingExited:info];
}
- (BOOL)prepareForDragOperation:(id<NSDraggingInfo>)info {
	return droppable(info).count > 0 ? YES : [super prepareForDragOperation:info];
}
- (BOOL)performDragOperation:(id<NSDraggingInfo>)info {
	NSArray<NSString *> *targets = droppable(info);
	if (targets.count == 0) return [super performDragOperation:info];
	for (NSString *t in targets) goDropped(cappyHandle, (char *)t.UTF8String);
	evalPage(@"cappy.dropping(false)");
	return YES;
}
- (void)concludeDragOperation:(id<NSDraggingInfo>)info {
	if (droppable(info).count == 0) [super concludeDragOperation:info];
}
@end

void cappyPopoverInstall(NSStatusBarButton *button, NSString *html) {
	gButton = button;
	WKWebViewConfiguration *config = [[WKWebViewConfiguration alloc] init];
	gPage = [CappyPage new];
	[config.userContentController addScriptMessageHandler:gPage name:@"cappy"];
	gSize = [CappySize new];
	[config.userContentController addScriptMessageHandler:gSize name:@"size"];
	gWeb = [[CappyWebView alloc] initWithFrame:NSMakeRect(0, 0, popoverWidth, popoverHeight) configuration:config];
	// drawsBackground is WebKit's own key for a transparent web view, the
	// popover's material showing through; macOS has no public setter.
	[gWeb setValue:@NO forKey:@"drawsBackground"];
	[gWeb loadHTMLString:html baseURL:nil];
	NSViewController *content = [[NSViewController alloc] init];
	content.view = gWeb;
	gPopover = [[NSPopover alloc] init];
	gPopover.contentViewController = content;
	gPopover.contentSize = NSMakeSize(popoverWidth, popoverHeight);
	gPopover.behavior = NSPopoverBehaviorTransient;
	gToggle = [CappyToggle new];
	button.target = gToggle;
	button.action = @selector(toggle:);
	// A file dragged over the icon springs the popover open on its drop zone;
	// leaving the icon hides the zone until the drag enters the popover.
	cappyDragHover = ^(BOOL entered) {
		if (entered) showPopover();
		evalPage(entered ? @"cappy.dropping(true)" : @"cappy.dropping(false)");
	};
}

// cappyPopoverEval runs js in the page on the main queue, opening the popover
// first where show; it copies js before it returns.
void cappyPopoverEval(const char *js, int show) {
	NSString *s = [NSString stringWithUTF8String:js];
	dispatch_async(dispatch_get_main_queue(), ^{
		if (!gWeb) return;
		if (show) showPopover();
		evalPage(s);
	});
}
