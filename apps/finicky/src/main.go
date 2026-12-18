package main

/*
#cgo CFLAGS: -x objective-c
#cgo LDFLAGS: -framework Cocoa -framework CoreServices
#include <stdlib.h>
#include "main.h"
*/
import "C"

import (
	_ "embed"
	"encoding/base64"
	"finicky/browser"
	"finicky/config"
	"finicky/logger"
	"finicky/resolver"
	"finicky/util"
	"flag"
	"fmt"
	"log/slog"
	"os"
	"runtime"
	"strings"
	"sync"
	"time"
)

//go:embed assets/finickyConfigAPI.js
var finickyConfigAPIJS []byte

type URLInfo struct {
	URL              string
	Opener           *resolver.OpenerInfo
	SenderPID        int32
	OpenInBackground bool
}

var (
	urlListener       = make(chan URLInfo, 32)
	dryRun            = false
	stateMu           sync.Mutex
	vm                *config.VM
	currentConfigPath string
	shouldKeepRunning = true
)

func getVM() *config.VM {
	stateMu.Lock()
	defer stateMu.Unlock()
	return vm
}

func setVM(v *config.VM, cfgPath string) {
	stateMu.Lock()
	vm = v
	if cfgPath != "" {
		currentConfigPath = cfgPath
	}
	stateMu.Unlock()
}

func getConfigPath() string {
	stateMu.Lock()
	defer stateMu.Unlock()
	return currentConfigPath
}

func getShouldKeepRunning() bool {
	stateMu.Lock()
	defer stateMu.Unlock()
	return shouldKeepRunning
}

func setShouldKeepRunning(v bool) {
	stateMu.Lock()
	shouldKeepRunning = v
	stateMu.Unlock()
}

func main() {
	startTime := time.Now()
	logger.Setup()
	runtime.LockOSThread()

	configPathPtr := flag.String("config", "", "Path to custom JS/TS configuration file")
	dryRunPtr := flag.Bool("dry-run", false, "Simulate without actually opening browsers")
	flag.Parse()

	customConfigPath := *configPathPtr
	if customConfigPath != "" {
		slog.Debug("Using custom config path", "path", customConfigPath)
	}
	dryRun = *dryRunPtr

	slog.Info("Starting Finicky")

	go func() {
		isDefault, err := setDefaultBrowser()
		if err != nil {
			slog.Debug("Failed checking if we are the default browser", "error", err)
		} else if !isDefault {
			slog.Debug("Finicky is not the default browser")
		} else {
			slog.Debug("Finicky is the default browser")
		}
	}()

	const namespace = "finickyConfig"
	configChange := make(chan struct{}, 1)
	cfw, err := config.NewConfigFileWatcher(customConfigPath, namespace, configChange)
	if err != nil {
		handleError(fmt.Sprintf("Failed to setup config file watcher: %v", err))
	} else {
		initialVM, cfgPath, err := setupVM(cfw, namespace)
		if err != nil {
			handleError(err.Error())
		} else {
			setVM(initialVM, cfgPath)
		}
	}

	slog.Debug("VM setup complete", "duration", fmt.Sprintf("%.2fms", float64(time.Since(startTime).Microseconds())/1000))

	if v := getVM(); v != nil {
		setShouldKeepRunning(v.GetAllConfigOptions().KeepRunning)
	}

	var activeURLs int
	urlDone := make(chan struct{}, 32)
	var timeoutChan <-chan time.Time
	if !getShouldKeepRunning() {
		timeoutChan = time.After(1 * time.Second)
	}

	go func() {
		slog.Info("Listening for events...")
		for {
			select {
			case urlInfo := <-urlListener:
				activeURLs++
				timeoutChan = nil
				go func(info URLInfo) {
					defer func() { urlDone <- struct{}{} }()
					processURL(info)
				}(urlInfo)

			case <-urlDone:
				activeURLs--
				if activeURLs <= 0 {
					activeURLs = 0
					if !getShouldKeepRunning() {
						timeoutChan = time.After(2 * time.Second)
					} else {
						timeoutChan = nil
					}
				}

			case <-configChange:
				reloadStart := time.Now()
				slog.Debug("Config has changed")
				newVM, cfgPath, setupErr := setupVM(cfw, namespace)
				if setupErr != nil {
					handleError(setupErr.Error())
				} else {
					setVM(newVM, cfgPath)
					C.SetStatusItemError(false)
					keepRunning := true
					if newVM != nil {
						keepRunning = newVM.GetAllConfigOptions().KeepRunning
					}
					setShouldKeepRunning(keepRunning)
				}
				slog.Debug("VM refresh complete", "duration", fmt.Sprintf("%.2fms", float64(time.Since(reloadStart).Microseconds())/1000))

			case <-timeoutChan:
				slog.Info("Exiting due to timeout")
				logger.Close()
				os.Exit(0)
			}
		}
	}()

	shouldHideIcon := false
	if v := getVM(); v != nil {
		shouldHideIcon = v.GetAllConfigOptions().HideIcon
	}
	C.RunApp(C.bool(!shouldHideIcon), C.bool(getShouldKeepRunning()))
}

func processURL(urlInfo URLInfo) {
	startTime := time.Now()
	slog.Info("URL received", "url", urlInfo.URL)

	currentVM := getVM()
	if urlInfo.SenderPID > 0 && urlInfo.Opener != nil && currentVM != nil {
		if title := util.GetWindowTitle(urlInfo.SenderPID); title != "" {
			urlInfo.Opener.WindowTitle = title
		}
	}

	cfg, err := resolver.ResolveURL(currentVM, urlInfo.URL, urlInfo.Opener, urlInfo.OpenInBackground)
	if err != nil {
		handleError(err.Error())
	}

	if launchErr := browser.LaunchBrowser(*cfg, dryRun, urlInfo.OpenInBackground); launchErr != nil {
		slog.Error("Failed to start browser", "error", launchErr)
	}

	slog.Debug("Time taken evaluating URL and opening browser", "duration", fmt.Sprintf("%.2fms", float64(time.Since(startTime).Microseconds())/1000))
}

func handleError(msg string) {
	slog.Error("Configuration/evaluation error", "error", msg)
	C.SetStatusItemError(true)
}

//export HandleURL
func HandleURL(url *C.char, name *C.char, bundleId *C.char, path *C.char, senderPid C.int32_t, openInBackground C.bool) {
	var opener resolver.OpenerInfo
	if name != nil && bundleId != nil && path != nil {
		opener = resolver.OpenerInfo{
			Name:     C.GoString(name),
			BundleID: C.GoString(bundleId),
			Path:     C.GoString(path),
		}
	}

	urlString := C.GoString(url)
	if strings.HasPrefix(urlString, "finicky://open/") {
		encodedURL := strings.TrimPrefix(urlString, "finicky://open/")
		if decodedBytes, err := base64.StdEncoding.DecodeString(encodedURL); err == nil {
			urlString = string(decodedBytes)
			slog.Debug("Decoded finicky protocol URL", "original", C.GoString(url), "decoded", urlString)
		} else {
			slog.Warn("Failed to decode finicky protocol URL", "error", err, "url", C.GoString(url))
		}
	}

	urlListener <- URLInfo{
		URL:              urlString,
		Opener:           &opener,
		SenderPID:        int32(senderPid),
		OpenInBackground: bool(openInBackground),
	}
}

//export GetCurrentConfigPath
func GetCurrentConfigPath() *C.char {
	if p := getConfigPath(); p != "" {
		return C.CString(p)
	}
	return nil
}

//export GetLogFilePath
func GetLogFilePath() *C.char {
	p, err := logger.GetLogFilePath()
	if err != nil {
		slog.Error("Failed to prepare log file", "error", err)
		return nil
	}
	return C.CString(p)
}

func setupVM(cfw *config.ConfigFileWatcher, namespace string) (*config.VM, string, error) {
	logRequests := false
	defer func() {
		if err := logger.SetupFile(logRequests); err != nil {
			slog.Warn("Failed to setup file logging", "error", err)
		}
	}()

	bundlePath, configPath, err := cfw.BundleConfig()
	if err != nil {
		return nil, "", fmt.Errorf("failed to read config: %v", err)
	}

	newVM, err := config.New(finickyConfigAPIJS, namespace, bundlePath)
	if err != nil {
		return nil, configPath, fmt.Errorf("failed to setup VM: %v", err)
	}

	logRequests = newVM.GetAllConfigOptions().LogRequests
	return newVM, configPath, nil
}
