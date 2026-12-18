package config

import (
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"time"

	"finicky/util"
)

const cacheSchemaVersion = "4"

// CacheData represents the structure for caching bundled configuration files
type CacheData struct {
	ConfigPath string    `json:"configPath"`
	BundlePath string    `json:"bundlePath"`
	ModTime    time.Time `json:"modTime"`
	Version    string    `json:"version"`
}

// ConfigCache manages persistent caching of bundled configurations
type ConfigCache struct {
	cachedBundlePath string
	cachedConfigPath string
	cachedModTime    time.Time
	cachePath        string
}

// NewConfigCache creates a new cache manager
func NewConfigCache() *ConfigCache {
	cache := &ConfigCache{
		cachePath: getCachePath(fmt.Sprintf("config_cache_v%s.json", cacheSchemaVersion)),
	}
	cache.loadCache()
	return cache
}

// GetCachedBundle returns the cached bundle if it exists and is still up to date.
func (cc *ConfigCache) GetCachedBundle(configPath string) (string, bool) {
	if cc.cachedBundlePath != "" && cc.cachedConfigPath == configPath {
		fileInfo, err := os.Stat(configPath)
		if err == nil && !fileInfo.ModTime().After(cc.cachedModTime) {
			if _, err := os.Stat(cc.cachedBundlePath); err == nil {
				slog.Debug("Using cached bundled config", "path", cc.cachedBundlePath)
				return cc.cachedBundlePath, true
			}
			slog.Debug("Cached bundle file no longer exists, rebundling")
		}
	}
	return "", false
}

// UpdateCache updates the cache with a new bundled file
func (cc *ConfigCache) UpdateCache(configPath, bundlePath string) error {
	fileInfo, err := os.Stat(configPath)
	if err != nil {
		return fmt.Errorf("failed to stat config file: %w", err)
	}

	cc.cachedBundlePath = bundlePath
	cc.cachedConfigPath = configPath
	cc.cachedModTime = fileInfo.ModTime()
	cc.saveCache()
	return nil
}

// Clear clears the current cache and persists that change to disk
func (cc *ConfigCache) Clear() {
	slog.Debug("Clearing configuration cache")
	cc.cachedBundlePath = ""
	cc.cachedConfigPath = ""
	cc.saveCache()
}

func (cc *ConfigCache) loadCache() {
	data, err := os.ReadFile(cc.cachePath)
	if err != nil {
		return
	}

	var cacheData CacheData
	if err := json.Unmarshal(data, &cacheData); err != nil {
		slog.Debug("Failed to parse cache file", "error", err)
		return
	}

	if cacheData.Version != cacheSchemaVersion {
		return
	}

	if cacheData.BundlePath != "" && cacheData.ConfigPath != "" {
		if _, err := os.Stat(cacheData.BundlePath); os.IsNotExist(err) {
			return
		}
		cc.cachedConfigPath = cacheData.ConfigPath
		cc.cachedBundlePath = cacheData.BundlePath
		cc.cachedModTime = cacheData.ModTime
		slog.Debug("Loaded config cache", "configPath", cacheData.ConfigPath, "bundlePath", cacheData.BundlePath)
	}
}

func (cc *ConfigCache) saveCache() {
	if cc.cachedConfigPath == "" || cc.cachedBundlePath == "" {
		_ = os.Remove(cc.cachePath)
		return
	}

	cacheData := CacheData{
		ConfigPath: cc.cachedConfigPath,
		BundlePath: cc.cachedBundlePath,
		ModTime:    cc.cachedModTime,
		Version:    cacheSchemaVersion,
	}

	data, err := json.Marshal(cacheData)
	if err != nil {
		slog.Debug("Failed to marshal cache data", "error", err)
		return
	}

	if err := os.WriteFile(cc.cachePath, data, 0644); err != nil {
		slog.Debug("Failed to write cache file", "error", err)
		return
	}
	slog.Debug("Saved config cache", "path", cc.cachePath)
}

func getFinickyCacheDir() string {
	cacheDir, err := util.UserCacheDir()
	if err != nil {
		cacheDir = os.TempDir()
	}

	finickyCacheDir := filepath.Join(cacheDir, "Finicky")
	_ = os.MkdirAll(finickyCacheDir, 0755)
	return finickyCacheDir
}

func getCachePath(fileName string) string {
	return filepath.Join(getFinickyCacheDir(), fileName)
}

func getContentHash(content string, length int) string {
	hash := fmt.Sprintf("%x", sha256.Sum256([]byte(content)))
	if len(hash) > length {
		hash = hash[:length]
	}
	return hash
}

// GetBundlePath returns a deterministic path for a bundled config file.
func GetBundlePath(configPath string) string {
	configHash := getContentHash(configPath+"|v:"+cacheSchemaVersion, 8)
	return getCachePath(fmt.Sprintf("finicky_bundle_%s.js", configHash))
}
