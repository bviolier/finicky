package browser

/*
#cgo CFLAGS: -x objective-c
#cgo LDFLAGS: -framework AppKit
#import <AppKit/AppKit.h>
#include <stdlib.h>
#include <string.h>

// isLikelyBrowser returns YES if the app at appURL registers for http or https
// with LSHandlerRank "Default" or "Alternate". Apps that set LSHandlerRank "None"
// are using deep-link / download-interception tricks, not acting as browsers.
// Absent LSHandlerRank defaults to "Default" per Apple docs.
static BOOL isLikelyBrowser(NSURL *appURL) {
	NSBundle *bundle = [NSBundle bundleWithURL:appURL];
	NSDictionary *info = bundle.infoDictionary;
	if (!info) return NO;

	NSArray *urlTypes = info[@"CFBundleURLTypes"];
	if (!urlTypes) return NO;

	for (NSDictionary *urlType in urlTypes) {
		NSArray *schemes = urlType[@"CFBundleURLSchemes"] ?: @[];
		if (![schemes containsObject:@"http"] && ![schemes containsObject:@"https"]) continue;

		NSString *rank = urlType[@"LSHandlerRank"] ?: @"Default";
		if ([rank isEqualToString:@"Default"] || [rank isEqualToString:@"Alternate"]) {
			return YES;
		}
	}
	return NO;
}

static char **getAllHttpsHandlerNames(int *count) {
	@autoreleasepool {
		NSURL *url = [NSURL URLWithString:@"https://example.com"];
		NSArray<NSURL *> *appURLs = [[NSWorkspace sharedWorkspace] URLsForApplicationsToOpenURL:url];
		if (!appURLs || appURLs.count == 0) {
			*count = 0;
			return NULL;
		}

		NSMutableSet<NSString *> *seen = [NSMutableSet set];
		NSMutableArray<NSString *> *names = [NSMutableArray array];
		NSSet *excludedBundleIDs = [NSSet setWithObjects:
			@"se.johnste.finicky",
			@"net.kassett.finicky",
			nil];

		for (NSURL *appURL in appURLs) {
			NSBundle *bundle = [NSBundle bundleWithURL:appURL];
			if ([excludedBundleIDs containsObject:bundle.bundleIdentifier]) continue;
			if (!isLikelyBrowser(appURL)) continue;

			NSString *name = [[NSFileManager defaultManager] displayNameAtPath:[appURL path]];
			if ([name hasSuffix:@".app"]) {
				name = [name substringToIndex:[name length] - 4];
			}
			if (![seen containsObject:name]) {
				[seen addObject:name];
				[names addObject:name];
			}
		}

		*count = (int)names.count;
		char **result = (char **)malloc(names.count * sizeof(char *));
		for (NSInteger i = 0; i < (NSInteger)names.count; i++) {
			result[i] = strdup([names[i] UTF8String]);
		}
		return result;
	}
}

static void freeNames(char **names, int count) {
	for (int i = 0; i < count; i++) {
		free(names[i]);
	}
	free(names);
}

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
import (
	"sort"
	"unsafe"
)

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

// GetInstalledBrowsers returns the display names of all apps registered to
// handle https:// URLs, as reported by the macOS Launch Services framework.
func GetInstalledBrowsers() []string {
	var count C.int
	names := C.getAllHttpsHandlerNames(&count)
	if names == nil {
		return []string{}
	}
	defer C.freeNames(names, count)

	n := int(count)
	nameSlice := unsafe.Slice(names, n)
	result := make([]string, n)
	for i, s := range nameSlice {
		result[i] = C.GoString(s)
	}
	sort.Strings(result)
	return result
}
