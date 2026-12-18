//go:build darwin && cgo

package usernotifications

/*
#cgo CFLAGS: -x objective-c
#cgo LDFLAGS: -framework Foundation -framework UserNotifications -framework AppKit
#import <AppKit/AppKit.h>
#import <UserNotifications/UserNotifications.h>
#include <stdlib.h>
#include <string.h>

static int cBundled(void) {
	@autoreleasepool {
		return [[NSBundle mainBundle] bundleIdentifier] != nil;
	}
}

// CappyReveal is the centre's delegate, set at the first post and held for
// the process: a click on a card carrying a "reveal" path shows that file in
// Finder, and a card posted while Cappy is frontmost, as after a press in its
// own window, is still drawn as a banner rather than swallowed.
@interface CappyReveal : NSObject <UNUserNotificationCenterDelegate>
@end

@implementation CappyReveal
- (void)userNotificationCenter:(UNUserNotificationCenter *)centre willPresentNotification:(UNNotification *)n
	withCompletionHandler:(void (^)(UNNotificationPresentationOptions))done {
	if (@available(macOS 11.0, *)) done(UNNotificationPresentationOptionBanner | UNNotificationPresentationOptionSound);
	else done(UNNotificationPresentationOptionNone);
}

- (void)userNotificationCenter:(UNUserNotificationCenter *)centre didReceiveNotificationResponse:(UNNotificationResponse *)r
	withCompletionHandler:(void (^)(void))done {
	NSString *path = r.notification.request.content.userInfo[@"reveal"];
	if ([path isKindOfClass:NSString.class] && path.length) {
		NSURL *url = [NSURL fileURLWithPath:path];
		dispatch_async(dispatch_get_main_queue(), ^{
			[[NSWorkspace sharedWorkspace] activateFileViewerSelectingURLs:@[url]];
		});
	}
	done();
}
@end

static CappyReveal *gReveal;

// cPost asks for permission (a no-op once answered) and adds one request,
// waiting for each completion. It answers NULL or what went wrong, which the
// caller frees. Waits are bounded: a centre that never calls back is an error,
// not a desk stuck on a banner.
static char *cPost(const char *title, const char *subtitle, const char *body, const char *reveal) {
	@autoreleasepool {
		UNUserNotificationCenter *centre = [UNUserNotificationCenter currentNotificationCenter];
		if (gReveal == nil) gReveal = [[CappyReveal alloc] init];
		centre.delegate = gReveal;
		dispatch_semaphore_t done = dispatch_semaphore_create(0);
		__block char *failure = NULL;
		[centre requestAuthorizationWithOptions:(UNAuthorizationOptionAlert | UNAuthorizationOptionSound)
			completionHandler:^(BOOL granted, NSError *err) {
				if (err != nil) failure = strdup([[err localizedDescription] UTF8String]);
				else if (!granted) failure = strdup("notifications are off for Cappy in System Settings › Notifications");
				dispatch_semaphore_signal(done);
			}];
		if (dispatch_semaphore_wait(done, dispatch_time(DISPATCH_TIME_NOW, 10 * NSEC_PER_SEC)) != 0)
			return strdup("the notification centre did not answer the permission request");
		if (failure != NULL) return failure;

		UNMutableNotificationContent *content = [[[UNMutableNotificationContent alloc] init] autorelease];
		content.title = [NSString stringWithUTF8String:title];
		content.subtitle = [NSString stringWithUTF8String:subtitle];
		content.body = [NSString stringWithUTF8String:body];
		if (reveal[0] != 0) content.userInfo = @{@"reveal": [NSString stringWithUTF8String:reveal]};
		UNNotificationRequest *request = [UNNotificationRequest requestWithIdentifier:[[NSUUID UUID] UUIDString]
			content:content trigger:nil];
		[centre addNotificationRequest:request withCompletionHandler:^(NSError *err) {
			if (err != nil) failure = strdup([[err localizedDescription] UTF8String]);
			dispatch_semaphore_signal(done);
		}];
		if (dispatch_semaphore_wait(done, dispatch_time(DISPATCH_TIME_NOW, 10 * NSEC_PER_SEC)) != 0)
			return strdup("the notification centre did not answer");
		return failure;
	}
}
*/
import "C"

import (
	"context"
	"errors"
	"unsafe"

	"github.com/morris-frank/cappy/internal/surface/notification/app"
)

const nativeBuilt = true

func bundled() bool { return C.cBundled() != 0 }

func post(_ context.Context, c app.Card) error {
	title, subtitle, body, reveal := C.CString(c.Title), C.CString(c.Subtitle), C.CString(c.Body), C.CString(c.Reveal)
	defer C.free(unsafe.Pointer(reveal))
	defer C.free(unsafe.Pointer(title))
	defer C.free(unsafe.Pointer(subtitle))
	defer C.free(unsafe.Pointer(body))
	if failure := C.cPost(title, subtitle, body, reveal); failure != nil {
		defer C.free(unsafe.Pointer(failure))
		return errors.New("usernotifications: " + C.GoString(failure))
	}
	return nil
}
