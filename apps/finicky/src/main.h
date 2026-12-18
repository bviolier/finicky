#ifndef MAIN_H
#define MAIN_H

#ifdef __OBJC__
#import <Cocoa/Cocoa.h>
#endif

#include <syslog.h>
#include <stdbool.h>
#include <stdint.h>

extern void HandleURL(char *url, char *name, char *bundleId, char *path, int32_t senderPid, bool openInBackground);
extern char* GetCurrentConfigPath();
extern char* GetLogFilePath();

#ifdef __OBJC__
@interface BrowseAppDelegate: NSObject<NSApplicationDelegate>
    @property (nonatomic) bool receivedURL;
    @property (nonatomic) bool keepRunning;
    @property (nonatomic) bool showMenuItem;
    - (instancetype)initWithShow:(bool)showMenuItem keepRunning:(bool)keepRunning;
    - (void)handleGetURLEvent:(NSAppleEventDescriptor *)event withReplyEvent:(NSAppleEventDescriptor *)replyEvent;
    - (bool)application:(NSApplication *)sender openFile:(NSString *)filename;
@end
#endif

void RunApp(bool showStatusItem, bool keepRunning);
void SetStatusItemError(bool hasError);

#endif /* MAIN_H */
