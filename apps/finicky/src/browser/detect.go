package browser

/*
#cgo CFLAGS: -x objective-c
#cgo LDFLAGS: -framework AppKit
#import <AppKit/AppKit.h>
#include <stdlib.h>

static int activateAppInstance(NSRunningApplication *app) {
	if (!app || [app isTerminated]) return 0;
	if (@available(macOS 14.0, *)) {
		if (NSApp) {
			[NSApp yieldActivationToApplication:app];
		}
		return [app activateWithOptions:0] ? 1 : 0;
	}
#pragma clang diagnostic push
#pragma clang diagnostic ignored "-Wdeprecated-declarations"
	return [app activateWithOptions:NSApplicationActivateIgnoringOtherApps] ? 1 : 0;
#pragma clang diagnostic pop
}

static int activateRunningApp(const char *identifier, int isBundleId) {
	@autoreleasepool {
		if (!identifier) return 0;
		NSString *idStr = [NSString stringWithUTF8String:identifier];
		if (!idStr) return 0;

		if (isBundleId) {
			NSArray<NSRunningApplication *> *apps = [NSRunningApplication runningApplicationsWithBundleIdentifier:idStr];
			for (NSRunningApplication *app in apps) {
				if (![app isTerminated]) {
					return activateAppInstance(app);
				}
			}
			return 0;
		}

		NSArray<NSRunningApplication *> *runningApps = [[NSWorkspace sharedWorkspace] runningApplications];
		for (NSRunningApplication *app in runningApps) {
			if ([app isTerminated]) continue;
			if ([[app localizedName] isEqualToString:idStr] ||
				[[app bundleIdentifier] isEqualToString:idStr] ||
				[[[app bundleURL] path] isEqualToString:idStr]) {
				return activateAppInstance(app);
			}
		}
		return 0;
	}
}
*/
import "C"
import "unsafe"

// ActivateRunningApp brings an already-running application to the foreground.
func ActivateRunningApp(identifier string, isBundleId bool) bool {
	cID := C.CString(identifier)
	defer C.free(unsafe.Pointer(cID))
	var cIsBundle C.int
	if isBundleId {
		cIsBundle = 1
	}
	return C.activateRunningApp(cID, cIsBundle) != 0
}
