#include "main.h"
#include "util/info.h"
#import <Cocoa/Cocoa.h>
#import <stdlib.h>
#import <unistd.h>

@interface BrowseAppDelegate ()
@property (nonatomic, strong) NSStatusItem *statusItem;
@end

@implementation BrowseAppDelegate

- (instancetype)initWithShow:(bool)showMenuItem keepRunning:(bool)keepRunning {
    self = [super init];
    if (self) {
        _showMenuItem = showMenuItem;
        _keepRunning = keepRunning;
        _receivedURL = false;
    }
    return self;
}

- (void)applicationDidFinishLaunching:(NSNotification *)notification {
    [self terminateOtherInstances];

    if (self.showMenuItem && (self.keepRunning || !self.receivedURL)) {
        [self createStatusItem];
    }
}

// Ensure only one Finicky process is running so duplicate menu bar icons
// cannot accumulate if Launch Services spawns a second instance.
- (void)terminateOtherInstances {
    NSString *selfBundleID = [[NSBundle mainBundle] bundleIdentifier];
    if (!selfBundleID) {
        return;
    }

    NSArray<NSRunningApplication *> *instances = [NSRunningApplication runningApplicationsWithBundleIdentifier:selfBundleID];
    pid_t myPID = [[NSRunningApplication currentApplication] processIdentifier];

    NSMutableArray<NSRunningApplication *> *duplicates = [NSMutableArray array];
    for (NSRunningApplication *app in instances) {
        if ([app processIdentifier] == myPID) continue;
        if ([app isTerminated]) continue;
        [duplicates addObject:app];
    }

    if (duplicates.count == 0) {
        return;
    }

    for (NSRunningApplication *app in duplicates) {
        NSLog(@"Terminating duplicate Finicky instance (pid %d)", [app processIdentifier]);
        [app terminate];
    }

    NSDate *deadline = [NSDate dateWithTimeIntervalSinceNow:1.0];
    while ([deadline timeIntervalSinceNow] > 0) {
        BOOL anyAlive = NO;
        for (NSRunningApplication *app in duplicates) {
            if (![app isTerminated]) { anyAlive = YES; break; }
        }
        if (!anyAlive) return;

        [[NSRunLoop currentRunLoop] runMode:NSDefaultRunLoopMode
                                 beforeDate:[NSDate dateWithTimeIntervalSinceNow:0.05]];
    }

    for (NSRunningApplication *app in duplicates) {
        if ([app isTerminated]) continue;
        NSLog(@"Duplicate Finicky instance (pid %d) did not exit within 1s; force-terminating", [app processIdentifier]);
        [app forceTerminate];
    }
}

- (BOOL)applicationShouldHandleReopen:(NSApplication *)sender hasVisibleWindows:(BOOL)flag {
    [self editConfigAction:nil];
    return YES;
}

- (void)createStatusItem {
    self.statusItem = [[NSStatusBar systemStatusBar] statusItemWithLength:NSSquareStatusItemLength];
    NSString *iconPath = [[NSBundle mainBundle] pathForResource:@"menu-bar" ofType:@"icns"];
    NSImage *icon = [[NSImage alloc] initWithContentsOfFile:iconPath];
    if (icon) {
        icon.template = true;
        icon.size = NSMakeSize(18, 18);
        self.statusItem.button.image = icon;
    }

    self.statusItem.button.toolTip = @"Finicky";
    NSMenu *menu = [[NSMenu alloc] init];

    char *configPath = GetCurrentConfigPath();
    if (configPath) {
        free(configPath);
        [menu addItemWithTitle:@"Edit config" action:@selector(editConfigAction:) keyEquivalent:@""];
    }

    [menu addItemWithTitle:@"Open logs" action:@selector(openLogsAction:) keyEquivalent:@""];
    [menu addItem:[NSMenuItem separatorItem]];
    [menu addItemWithTitle:@"Quit" action:@selector(terminate:) keyEquivalent:@"q"];
    self.statusItem.menu = menu;
}

- (void)setErrorState:(bool)hasError {
    if (!self.statusItem) return;

    NSString *iconPath = [[NSBundle mainBundle] pathForResource:@"menu-bar" ofType:@"icns"];
    NSImage *baseIcon = [[NSBundle mainBundle] imageForResource:@"menu-bar"];
    if (!baseIcon) {
        baseIcon = [[NSImage alloc] initWithContentsOfFile:iconPath];
    }
    if (!baseIcon) return;
    baseIcon.size = NSMakeSize(18, 18);

    if (!hasError) {
        baseIcon.template = YES;
        self.statusItem.button.image = baseIcon;
        return;
    }

    NSImage *badged = [NSImage imageWithSize:NSMakeSize(18, 18) flipped:NO drawingHandler:^BOOL(NSRect dstRect) {
        BOOL isDarkMode = NO;
        if (@available(macOS 10.14, *)) {
            NSAppearanceName bestMatch = [NSApp.effectiveAppearance bestMatchFromAppearancesWithNames:@[NSAppearanceNameDarkAqua, NSAppearanceNameAqua]];
            isDarkMode = [bestMatch isEqualToString:NSAppearanceNameDarkAqua];
        }

        NSImage *tintedIcon = [baseIcon copy];
        [tintedIcon lockFocus];
        if (isDarkMode) {
            [[NSColor whiteColor] set];
        } else {
            [[NSColor controlTextColor] set];
        }
        NSRectFillUsingOperation(NSMakeRect(0, 0, 18, 18), NSCompositingOperationSourceAtop);
        [tintedIcon unlockFocus];
        [tintedIcon drawInRect:dstRect fromRect:NSZeroRect operation:NSCompositingOperationSourceOver fraction:0.4];

        NSImage *warningTriangle = nil;
        if (@available(macOS 11.0, *)) {
            warningTriangle = [NSImage imageWithSystemSymbolName:@"exclamationmark.triangle.fill" accessibilityDescription:@"Error"];
        }

        CGFloat badgeSize = 13.0;
        NSRect badgeRect = NSMakeRect(18 - badgeSize, 0, badgeSize, badgeSize);

        if (warningTriangle) {
            NSImage *redTriangle = [warningTriangle copy];
            [redTriangle lockFocus];
            [[NSColor systemRedColor] set];
            NSRectFillUsingOperation(NSMakeRect(0, 0, warningTriangle.size.width, warningTriangle.size.height), NSCompositingOperationSourceAtop);
            [redTriangle unlockFocus];

            NSBezierPath *cutout = [NSBezierPath bezierPathWithOvalInRect:NSInsetRect(badgeRect, 1.0, 1.0)];
            if (isDarkMode) {
                [[NSColor colorWithWhite:0.12 alpha:1.0] setFill];
            } else {
                [[NSColor whiteColor] setFill];
            }
            [cutout fill];
            [redTriangle drawInRect:badgeRect];
        } else {
            NSBezierPath *dot = [NSBezierPath bezierPathWithOvalInRect:badgeRect];
            [[NSColor systemRedColor] setFill];
            [dot fill];
        }

        return YES;
    }];

    badged.template = NO;
    self.statusItem.button.image = badged;
}

- (void)editConfigAction:(id)sender {
    char *configPath = GetCurrentConfigPath();
    if (configPath) {
        NSString *path = [NSString stringWithUTF8String:configPath];
        free(configPath);
        if (path && [path length] > 0) {
            [[NSWorkspace sharedWorkspace] openURL:[NSURL fileURLWithPath:path]];
        }
    }
}

- (void)openLogsAction:(id)sender {
    char *logPath = GetLogFilePath();
    if (logPath) {
        NSString *path = [NSString stringWithUTF8String:logPath];
        free(logPath);
        if (path && [path length] > 0) {
            [[NSWorkspace sharedWorkspace] openURL:[NSURL fileURLWithPath:path]];
        }
    }
}

- (void)applicationWillFinishLaunching:(NSNotification *)aNotification {
    NSAppleEventManager *appleEventManager = [NSAppleEventManager sharedAppleEventManager];
    [appleEventManager setEventHandler:self
                           andSelector:@selector(handleGetURLEvent:withReplyEvent:)
                         forEventClass:kInternetEventClass
                            andEventID:kAEGetURL];
}

- (bool)application:(NSApplication *)sender openFile:(NSString *)filename {
    self.receivedURL = true;
    NSLog(@"Opening file: %@", filename);
    NSURL *fileURL = [NSURL fileURLWithPath:filename];
    NSString *urlString = [fileURL absoluteString];
    HandleURL((char *)[urlString UTF8String], NULL, NULL, NULL, 0, false);
    return true;
}

- (void)handleGetURLEvent:(NSAppleEventDescriptor *)event
           withReplyEvent:(NSAppleEventDescriptor *)replyEvent {
    int32_t pid = [[event attributeDescriptorForKeyword:keySenderPIDAttr] int32Value];
    NSRunningApplication *application = [NSRunningApplication runningApplicationWithProcessIdentifier:pid];
    const char *url = [[[event paramDescriptorForKeyword:keyDirectObject] stringValue] UTF8String];
    const char *name = NULL;
    const char *bundleId = NULL;
    const char *path = NULL;

    self.receivedURL = true;

    NSRunningApplication *frontApp = [[NSWorkspace sharedWorkspace] frontmostApplication];
    bool finickyIsInFront = !self.keepRunning || [frontApp isEqual:[NSRunningApplication currentApplication]];

    if (application) {
        name = [[application localizedName] UTF8String];
        bundleId = [[application bundleIdentifier] UTF8String];
        path = [[[application bundleURL] path] UTF8String];
    } else {
        NSLog(@"No running application found with PID: %d", pid);
    }

    HandleURL((char *)url, (char *)name, (char *)bundleId, (char *)path, application ? pid : 0, !finickyIsInFront);
}

- (bool)application:(NSApplication *)application willContinueUserActivityWithType:(NSString *)userActivityType {
    return [userActivityType isEqualToString:NSUserActivityTypeBrowsingWeb];
}

- (bool)application:(NSApplication *)application
        continueUserActivity:(NSUserActivity *)userActivity
        restorationHandler:(void (^)(NSArray<id<NSUserActivityRestoring>> * _Nullable))restorationHandler {
    if (![userActivity.activityType isEqualToString:NSUserActivityTypeBrowsingWeb]) {
        return false;
    }
    NSURL *url = userActivity.webpageURL;
    if (!url) {
        return false;
    }
    HandleURL((char *)[[url absoluteString] UTF8String], NULL, NULL, NULL, 0, false);
    return true;
}

@end

void RunApp(bool showStatusItem, bool keepRunning) {
    @autoreleasepool {
        [NSApplication sharedApplication];
        BrowseAppDelegate *app = [[BrowseAppDelegate alloc] initWithShow:showStatusItem keepRunning:keepRunning];
        [NSApp setDelegate:app];
        [NSApp finishLaunching];
        [NSApp run];
    }
}

void SetStatusItemError(bool hasError) {
    dispatch_async(dispatch_get_main_queue(), ^{
        BrowseAppDelegate *app = (BrowseAppDelegate *)[NSApp delegate];
        [app setErrorState:hasError];
    });
}
