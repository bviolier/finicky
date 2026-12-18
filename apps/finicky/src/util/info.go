package util

/*
#cgo CFLAGS: -x objective-c
#cgo LDFLAGS: -framework Cocoa -framework CoreServices -framework IOKit -framework SystemConfiguration -framework ApplicationServices
#include <stdlib.h>
#include "info.h"
// PowerInfo struct and getPowerInfo function for power status
*/
import "C"
import (
	"log/slog"
	"sync"
	"time"
	"unsafe"
)

var (
	sysInfoMu       sync.RWMutex
	sysInfoCached   map[string]string
	sysInfoCachedAt time.Time
)

const sysInfoCacheTTL = 30 * time.Second

// GetModifierKeys returns the current state of modifier keys
func GetModifierKeys() map[string]bool {
	keys := C.getModifierKeys()
	result := map[string]bool{
		"shift":    bool(keys.shift),
		"option":   bool(keys.option),
		"command":  bool(keys.command),
		"control":  bool(keys.control),
		"capsLock": bool(keys.capsLock),
		"fn":       bool(keys.fn),
		"function": bool(keys.fn),
	}
	args := []any{}
	for k, v := range result {
		if k == "function" {
			continue
		}
		args = append(args, k, v)
	}
	slog.Debug("Modifier keys state", args...)
	return result
}

// GetSystemInfo returns system information, cached briefly so repeated handler
// calls avoid repeated SystemConfiguration IPC.
func GetSystemInfo() map[string]string {
	sysInfoMu.RLock()
	if sysInfoCached != nil && time.Since(sysInfoCachedAt) < sysInfoCacheTTL {
		result := map[string]string{
			"localizedName": sysInfoCached["localizedName"],
			"name":          sysInfoCached["name"],
		}
		sysInfoMu.RUnlock()
		return result
	}
	sysInfoMu.RUnlock()

	info := C.getSystemInfo()
	defer C.free(unsafe.Pointer(info.localizedName))
	defer C.free(unsafe.Pointer(info.name))
	fresh := map[string]string{
		"localizedName": C.GoString(info.localizedName),
		"name":          C.GoString(info.name),
	}

	sysInfoMu.Lock()
	sysInfoCached = fresh
	sysInfoCachedAt = time.Now()
	sysInfoMu.Unlock()

	return map[string]string{
		"localizedName": fresh["localizedName"],
		"name":          fresh["name"],
	}
}

// GetPowerInfo returns power and battery status information
func GetPowerInfo() map[string]interface{} {
	info := C.getPowerInfo()

	percentage := int(info.percentage)

	if percentage == -1 {
		slog.Debug("Power info", "isCharging", info.isCharging, "isConnected", info.isConnected, "percentage", nil)
		return map[string]interface{}{
			"isCharging":  bool(info.isCharging),
			"isConnected": bool(info.isConnected),
			"percentage":  nil,
		}
	}

	slog.Debug("Power info", "isCharging", info.isCharging, "isConnected", info.isConnected, "percentage", info.percentage)
	return map[string]interface{}{
		"isCharging":  bool(info.isCharging),
		"isConnected": bool(info.isConnected),
		"percentage":  percentage,
	}
}

// IsAppRunning checks if an app with the given identifier (bundle ID or app name) is running
func IsAppRunning(identifier string) bool {
	cIdentifier := C.CString(identifier)
	defer C.free(unsafe.Pointer(cIdentifier))

	isRunning := bool(C.isAppRunning(cIdentifier))
	slog.Debug("App running info", "identifier", identifier, "isRunning", isRunning)
	return isRunning
}

// GetWindowTitle returns the focused window title of the given process via
// Accessibility API with a tight 50ms IPC timeout. Returns "" immediately if
// Accessibility permission is not granted or pid <= 0. Safe to call off the main thread.
func GetWindowTitle(pid int32) string {
	if pid <= 0 {
		return ""
	}
	cTitle := C.getWindowTitleForPID(C.int32_t(pid))
	if cTitle == nil {
		return ""
	}
	defer C.free(unsafe.Pointer(cTitle))
	return C.GoString(cTitle)
}
