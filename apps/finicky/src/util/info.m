#import "info.h"
#import <Cocoa/Cocoa.h>
#import <ApplicationServices/ApplicationServices.h>
#import <IOKit/ps/IOPSKeys.h>
#import <IOKit/ps/IOPowerSources.h>
#import <SystemConfiguration/SystemConfiguration.h>
#import <stdlib.h>
#import <string.h>
#import <unistd.h>

ModifierKeys getModifierKeys() {
    NSEventModifierFlags flags = [NSEvent modifierFlags];
    ModifierKeys keys = {
        .shift = (flags & NSEventModifierFlagShift) != 0,
        .option = (flags & NSEventModifierFlagOption) != 0,
        .command = (flags & NSEventModifierFlagCommand) != 0,
        .control = (flags & NSEventModifierFlagControl) != 0,
        .capsLock = (flags & NSEventModifierFlagCapsLock) != 0,
        .fn = (flags & NSEventModifierFlagFunction) != 0
    };
    return keys;
}

SystemInfo getSystemInfo() {
    @autoreleasepool {
        // Use POSIX gethostname() + SCDynamicStoreCopyComputerName() instead of
        // [[NSHost currentHost] name], which does blocking reverse-DNS lookups.
        char hostBuf[256] = {0};
        NSString *nameStr = @"";
        if (gethostname(hostBuf, sizeof(hostBuf) - 1) == 0 && hostBuf[0] != '\0') {
            nameStr = [NSString stringWithUTF8String:hostBuf] ?: @"";
        }
        NSString *localizedNameStr = nil;
        CFStringRef computerName = SCDynamicStoreCopyComputerName(NULL, NULL);
        if (computerName) {
            localizedNameStr = [[(NSString *)computerName copy] autorelease];
            CFRelease(computerName);
        }
        if (!localizedNameStr || localizedNameStr.length == 0) {
            localizedNameStr = nameStr;
        }

        SystemInfo info = {
            .localizedName = strdup([localizedNameStr UTF8String]),
            .name = strdup([nameStr UTF8String])
        };
        return info;
    }
}

PowerInfo getPowerInfo() {
    PowerInfo info = {
        .isConnected = false,
        .isCharging = false,
        .percentage = -1
    };

    CFTypeRef powerSourcesInfo = IOPSCopyPowerSourcesInfo();
    if (!powerSourcesInfo) {
        return info;
    }

    CFArrayRef powerSources = IOPSCopyPowerSourcesList(powerSourcesInfo);
    if (!powerSources) {
        CFRelease(powerSourcesInfo);
        return info;
    }

    CFIndex count = CFArrayGetCount(powerSources);
    if (count == 0) {
        CFRelease(powerSources);
        CFRelease(powerSourcesInfo);
        return info;
    }

    // Get the first power source (usually the internal battery)
    CFDictionaryRef powerSource = CFArrayGetValueAtIndex(powerSources, 0);
    if (!powerSource) {
        CFRelease(powerSources);
        CFRelease(powerSourcesInfo);
        return info;
    }

    // Check if it's a battery
    CFStringRef powerSourceType = CFDictionaryGetValue(powerSource, CFSTR(kIOPSTypeKey));
    if (!powerSourceType || !CFEqual(powerSourceType, CFSTR(kIOPSInternalBatteryType))) {
        CFRelease(powerSources);
        CFRelease(powerSourcesInfo);
        return info;
    }

    // Get battery information
    CFBooleanRef isChargingRef = CFDictionaryGetValue(powerSource, CFSTR(kIOPSIsChargingKey));
    if (isChargingRef) {
        info.isCharging = CFBooleanGetValue(isChargingRef);
    }

    CFStringRef powerSourceStateRef = CFDictionaryGetValue(powerSource, CFSTR(kIOPSPowerSourceStateKey));
    if (powerSourceStateRef) {
        info.isConnected = CFEqual(powerSourceStateRef, CFSTR(kIOPSACPowerValue));
    }

    CFNumberRef percentageRef = CFDictionaryGetValue(powerSource, CFSTR(kIOPSCurrentCapacityKey));
    if (percentageRef) {
        CFNumberGetValue(percentageRef, kCFNumberIntType, &info.percentage);
    }

    CFRelease(powerSources);
    CFRelease(powerSourcesInfo);

    return info;
}

_Bool isAppRunning(const char* identifier) {
    @autoreleasepool {
        if (!identifier) {
            return 0;
        }

        NSString *identifierStr = [NSString stringWithUTF8String:identifier];
        if (!identifierStr) {
            return 0;
        }

        // Fast path for bundle identifiers
        NSArray<NSRunningApplication *> *byBundle = [NSRunningApplication runningApplicationsWithBundleIdentifier:identifierStr];
        for (NSRunningApplication *app in byBundle) {
            if (![app isTerminated]) {
                return 1;
            }
        }

        NSArray<NSRunningApplication *> *runningApps = [[NSWorkspace sharedWorkspace] runningApplications];
        for (NSRunningApplication *app in runningApps) {
            if ([app isTerminated]) continue;
            if ([[app localizedName] isEqualToString:identifierStr] ||
                [[[app bundleURL] path] isEqualToString:identifierStr]) {
                return 1;
            }
        }

        return 0;
    }
}

char* getWindowTitleForPID(int32_t pid) {
    @autoreleasepool {
        if (pid <= 0 || !AXIsProcessTrusted()) {
            return NULL;
        }

        AXUIElementRef appElement = AXUIElementCreateApplication(pid);
        if (!appElement) {
            return NULL;
        }

        // Cap AX IPC at 50ms (default is 6.0s per call) so busy Electron/Chromium
        // opener apps cannot stall URL routing for seconds.
        AXUIElementSetMessagingTimeout(appElement, 0.05f);

        char *windowTitle = NULL;
        AXUIElementRef focusedWindow = NULL;
        AXError err = AXUIElementCopyAttributeValue(appElement, kAXFocusedWindowAttribute, (CFTypeRef *)&focusedWindow);
        if (err == kAXErrorSuccess && focusedWindow) {
            AXUIElementSetMessagingTimeout(focusedWindow, 0.05f);
            CFTypeRef titleValue = NULL;
            AXError titleErr = AXUIElementCopyAttributeValue(focusedWindow, kAXTitleAttribute, &titleValue);
            if (titleErr == kAXErrorSuccess && titleValue && CFGetTypeID(titleValue) == CFStringGetTypeID()) {
                const char *utf8 = [(NSString *)titleValue UTF8String];
                if (utf8) {
                    windowTitle = strdup(utf8);
                }
            }
            if (titleValue) CFRelease(titleValue);
            CFRelease(focusedWindow);
        }
        CFRelease(appElement);
        return windowTitle;
    }
}

const char* getNSHomeDirectory(void) {
    NSString *homeDirString = NSHomeDirectory();
    return strdup([homeDirString UTF8String]);
}

const char* getNSCacheDirectory(void) {
    NSArray *paths = NSSearchPathForDirectoriesInDomains(NSCachesDirectory, NSUserDomainMask, true);
    if (paths.count > 0) {
        NSString *cacheDirString = [paths objectAtIndex:0];
        return strdup([cacheDirString UTF8String]);
    }
    return NULL;
}
