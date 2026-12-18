package config

import (
	"finicky/util"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/evanw/esbuild/pkg/api"
	"github.com/fsnotify/fsnotify"
)

// ConfigFileWatcher handles watching configuration files for changes
type ConfigFileWatcher struct {
	watcher            *fsnotify.Watcher
	customConfigPath   string
	namespace          string
	configChangeNotify chan struct{}

	cache *ConfigCache

	debounceMu    sync.Mutex
	debounceTimer *time.Timer
}

// NewConfigFileWatcher creates a new file watcher for configuration files
func NewConfigFileWatcher(customConfigPath string, namespace string, configChangeNotify chan struct{}) (*ConfigFileWatcher, error) {
	watcher, err := fsnotify.NewWatcher()
	if err != nil {
		return nil, err
	}

	cfw := &ConfigFileWatcher{
		watcher:            watcher,
		customConfigPath:   customConfigPath,
		namespace:          namespace,
		configChangeNotify: configChangeNotify,
		cache:              NewConfigCache(),
	}

	go cfw.StartWatching()

	return cfw, nil
}

// TearDown closes the file watcher
func (cfw *ConfigFileWatcher) TearDown() {
	if cfw.watcher != nil {
		cfw.watcher.Close()
	}
}

// GetConfigPaths returns a list of potential configuration file paths
func (cfw *ConfigFileWatcher) GetConfigPaths() []string {
	var configPaths []string

	homeDir, err := util.UserHomeDir()
	if err != nil {
		slog.Error("Failed to get user home directory", "error", err)
		return configPaths
	}

	if cfw.customConfigPath != "" {
		configPaths = append(configPaths, cfw.customConfigPath)
	} else {
		configPaths = append(configPaths,
			"~/.finicky.js",
			"~/.finicky.ts",
			"~/.config/finicky.js",
			"~/.config/finicky.ts",
			"~/.config/finicky/finicky.js",
			"~/.config/finicky/finicky.ts",
		)
	}

	for i, path := range configPaths {
		configPaths[i] = os.ExpandEnv(path)
		configPaths[i] = strings.ReplaceAll(configPaths[i], "~", homeDir)
	}

	return configPaths
}

// GetConfigPath returns the path to an existing configuration file
func (cfw *ConfigFileWatcher) GetConfigPath(log bool) (string, error) {
	configPaths := cfw.GetConfigPaths()

	for _, path := range configPaths {
		if _, err := os.Stat(path); err == nil {
			resolvedPath, err := resolveSymlink(path)
			if err != nil {
				slog.Warn("Failed to resolve symlink, using original path", "original", path, "error", err)
				resolvedPath = path
			}

			if log {
				slog.Info("Using config file", "path", resolvedPath)
			}
			return resolvedPath, nil
		}
	}
	if cfw.customConfigPath != "" {
		return "", fmt.Errorf("no config file found at %s", cfw.customConfigPath)
	}
	return "", fmt.Errorf("no config file found in any of these locations: %s", strings.Join(configPaths, ", "))
}

// BundleConfig bundles the user's JS/TS config with esbuild, using a persistent
// mtime-validated disk cache.
func (cfw *ConfigFileWatcher) BundleConfig() (string, string, error) {
	configPath, err := cfw.GetConfigPath(true)
	if configPath == "" || err != nil {
		return "", "", err
	}

	if bundlePath, cacheHit := cfw.cache.GetCachedBundle(configPath); cacheHit {
		return bundlePath, configPath, nil
	}

	slog.Debug("Bundling config", "path", configPath)
	bundlePath := GetBundlePath(configPath)

	result := api.Build(api.BuildOptions{
		EntryPoints: []string{configPath},
		Outfile:     bundlePath,
		Bundle:      true,
		Write:       true,
		LogLevel:    api.LogLevelError,
		Platform:    api.PlatformNeutral,
		Target:      api.ES2015,
		Format:      api.FormatIIFE,
		GlobalName:  cfw.namespace,
		Loader: map[string]api.Loader{
			".ts.symlink": api.LoaderTS,
			".js.symlink": api.LoaderJS,
		},
	})

	if len(result.Errors) > 0 {
		errorTexts := make([]string, 0, len(result.Errors))
		for _, buildErr := range result.Errors {
			errorTexts = append(errorTexts, buildErr.Text)
		}
		return "", configPath, fmt.Errorf("build errors: %s", strings.Join(errorTexts, ", "))
	}

	_ = cfw.cache.UpdateCache(configPath, bundlePath)
	return bundlePath, configPath, nil
}

func (cfw *ConfigFileWatcher) StartWatching() error {
	for {
		configPath, err := cfw.GetConfigPath(false)
		if err != nil {
			configPaths := cfw.GetConfigPaths()
			uniqueFolders := make(map[string]bool)
			for _, path := range configPaths {
				uniqueFolders[filepath.Dir(os.ExpandEnv(path))] = true
			}

			for folder := range uniqueFolders {
				if err := cfw.watcher.Add(folder); err != nil {
					slog.Debug("Error watching folder", "folder", folder, "error", err)
				}
			}

			detectedCreation := false
			for !detectedCreation {
				select {
				case event, ok := <-cfw.watcher.Events:
					if !ok {
						return fmt.Errorf("watcher closed")
					}
					if event.Has(fsnotify.Create) || event.Has(fsnotify.Write) {
						isConfigFile := false
						for _, path := range configPaths {
							if event.Name == os.ExpandEnv(path) {
								isConfigFile = true
								break
							}
						}
						if !isConfigFile {
							break
						}
						detectedCreation = true
						if err := cfw.handleConfigFileEvent(event); err != nil {
							return err
						}
						for folder := range uniqueFolders {
							_ = cfw.watcher.Remove(folder)
						}
					}
				case err, ok := <-cfw.watcher.Errors:
					if !ok {
						return fmt.Errorf("watcher closed")
					}
					slog.Debug("Watcher error", "error", err)
				}
			}
		} else {
			slog.Debug("Watching config file", "path", configPath)
			_ = cfw.watcher.Add(configPath)

			select {
			case event, ok := <-cfw.watcher.Events:
				if !ok {
					return fmt.Errorf("watcher closed")
				}
				if err := cfw.handleConfigFileEvent(event); err != nil {
					return err
				}
			case err, ok := <-cfw.watcher.Errors:
				if !ok {
					return fmt.Errorf("watcher closed")
				}
				slog.Debug("Watcher error", "error", err)
			}
		}
	}
}

func (cfw *ConfigFileWatcher) handleConfigFileEvent(event fsnotify.Event) error {
	if event.Op == fsnotify.Chmod {
		return nil
	}

	if event.Has(fsnotify.Create) {
		slog.Debug("Configuration file created", "path", event.Name)
	}
	if event.Has(fsnotify.Write) {
		slog.Debug("Configuration file changed", "path", event.Name)
		cfw.cache.Clear()
	}
	if event.Has(fsnotify.Remove) {
		slog.Debug("Configuration file removed", "path", event.Name)
		cfw.cache.Clear()
		select {
		case cfw.configChangeNotify <- struct{}{}:
		default:
		}
		return fmt.Errorf("configuration file removed")
	}

	cfw.debounceMu.Lock()
	if cfw.debounceTimer != nil {
		cfw.debounceTimer.Stop()
	}
	notify := cfw.configChangeNotify
	cfw.debounceTimer = time.AfterFunc(500*time.Millisecond, func() {
		select {
		case notify <- struct{}{}:
		default:
		}
	})
	cfw.debounceMu.Unlock()
	return nil
}

func resolveSymlink(path string) (string, error) {
	fileInfo, err := os.Lstat(path)
	if err != nil {
		return path, err
	}
	if fileInfo.Mode()&os.ModeSymlink != 0 {
		resolvedPath, err := filepath.EvalSymlinks(path)
		if err != nil {
			return path, fmt.Errorf("failed to resolve symlink %s: %w", path, err)
		}
		slog.Debug("Resolved symlink", "original", path, "resolved", resolvedPath)
		return resolvedPath, nil
	}
	return path, nil
}
