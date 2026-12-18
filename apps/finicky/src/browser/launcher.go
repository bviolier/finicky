package browser

import (
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"al.essio.dev/pkg/shellescape"
	"finicky/util"
)

//go:embed browsers.json
var browsersJsonData []byte

type BrowserResult struct {
	Browser BrowserConfig `json:"browser"`
	Error   string        `json:"error"`
}

type BrowserConfig struct {
	Name             string   `json:"name"`
	AppType          string   `json:"appType"`
	OpenInBackground *bool    `json:"openInBackground"`
	Profile          string   `json:"profile"`
	Args             []string `json:"args"`
	URL              string   `json:"url"`
}

type browserInfo struct {
	ConfigDirRelative string `json:"config_dir_relative"`
	ID                string `json:"id"`
	AppName           string `json:"app_name"`
	Type              string `json:"type"`
}

var (
	knownBrowsers   []browserInfo
	browsersByID    map[string]*browserInfo
	browsersByName  map[string]*browserInfo
)

func init() {
	if err := json.Unmarshal(browsersJsonData, &knownBrowsers); err != nil {
		slog.Error("Error parsing browsers.json", "error", err)
		return
	}
	browsersByID = make(map[string]*browserInfo, len(knownBrowsers))
	browsersByName = make(map[string]*browserInfo, len(knownBrowsers))
	for i := range knownBrowsers {
		b := &knownBrowsers[i]
		if b.ID != "" {
			browsersByID[b.ID] = b
		}
		if b.AppName != "" {
			browsersByName[b.AppName] = b
		}
	}
}

func lookupKnownBrowser(identifier string) *browserInfo {
	if b, ok := browsersByID[identifier]; ok {
		return b
	}
	if b, ok := browsersByName[identifier]; ok {
		return b
	}
	return nil
}

// chromiumLocalState only decodes the profile.info_cache subset of Chrome's
// Local State JSON, skipping variations seeds and unrelated metadata.
type chromiumLocalState struct {
	Profile struct {
		InfoCache map[string]struct {
			Name string `json:"name"`
		} `json:"info_cache"`
	} `json:"profile"`
}

type cachedChromiumProfiles struct {
	modTime time.Time
	size    int64
	// path -> display name
	profiles map[string]string
}

type cachedFirefoxProfiles struct {
	modTime time.Time
	size    int64
	names   []string
}

var (
	profileCacheMu       sync.RWMutex
	chromiumProfileCache = make(map[string]cachedChromiumProfiles)
	firefoxProfileCache  = make(map[string]cachedFirefoxProfiles)
)

const singletonIPCTimeout = 2 * time.Second

func LaunchBrowser(config BrowserConfig, dryRun bool, openInBackgroundByDefault bool) error {
	if config.AppType == "none" {
		slog.Info("AppType is 'none', not launching any browser")
		return nil
	}

	slog.Info("Starting browser", "name", config.Name, "url", config.URL)

	openInBackground := openInBackgroundByDefault
	if config.OpenInBackground != nil {
		openInBackground = *config.OpenInBackground
	}

	matchedBrowser := lookupKnownBrowser(config.Name)
	profileArgs, hasProfile := resolveBrowserProfileArgs(matchedBrowser, config.Name, config.Profile)
	hasCustomArgs := len(config.Args) > 0

	// Fast path for already-running Chromium browsers with profile or custom args:
	// deliver directly over Chromium's ProcessSingleton Unix socket instead of
	// running `open -n`, which avoids spawning a duplicate ~300 MB Chrome process
	// (and duplicate Dock icon) on every click.
	if !dryRun && matchedBrowser != nil && matchedBrowser.Type == "Chromium" &&
		(hasProfile || hasCustomArgs) && !hasCustomUserDataDir(config.Args) {
		if homeDir, err := util.UserHomeDir(); err == nil {
			userDataDir := filepath.Join(homeDir, "Library/Application Support", matchedBrowser.ConfigDirRelative)
			ipcArgs := buildChromiumIPCArgs(profileArgs, config.Args, config.URL)
			if err := sendToChromiumSingleton(userDataDir, matchedBrowser.ID, matchedBrowser.AppName, ipcArgs, singletonIPCTimeout); err == nil {
				slog.Debug("Delivered URL via Chromium SingletonSocket", "browser", matchedBrowser.AppName, "args", ipcArgs)
				if !openInBackground {
					if !ActivateRunningApp(matchedBrowser.ID, true) {
						ActivateRunningApp(config.Name, config.AppType == "bundleId")
					}
				}
				return nil
			} else {
				slog.Debug("Chromium SingletonSocket fast path unavailable, falling back to open", "browser", matchedBrowser.AppName, "reason", err)
			}
		}
	}

	// Only pass -n when profile args are present AND the browser is already running;
	// macOS `open` ignores --args for running apps unless -n is passed, whereas a
	// cold launch receives --args without -n.
	needsNewInstance := false
	if hasProfile {
		if matchedBrowser != nil {
			needsNewInstance = util.IsAppRunning(matchedBrowser.ID) || util.IsAppRunning(matchedBrowser.AppName)
		} else {
			needsNewInstance = util.IsAppRunning(config.Name)
		}
	}

	openArgs := buildOpenArgs(config, openInBackground, profileArgs, hasProfile, needsNewInstance)
	cmd := exec.Command("open", openArgs...)

	// Pretty print the command with proper escaping
	prettyCmd := formatCommand(cmd.Path, cmd.Args)

	if dryRun {
		slog.Debug("Would run command (dry run)", "command", prettyCmd)
		return nil
	}
	slog.Debug("Run command", "command", prettyCmd)

	stderr, err := cmd.StderrPipe()
	if err != nil {
		return err
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return err
	}

	if err := cmd.Start(); err != nil {
		return err
	}

	stderrBytes, err := io.ReadAll(stderr)
	if err != nil {
		return fmt.Errorf("error reading stderr: %v", err)
	}

	stdoutBytes, err := io.ReadAll(stdout)
	if err != nil {
		return fmt.Errorf("error reading stdout: %v", err)
	}

	cmdErr := cmd.Wait()

	if len(stderrBytes) > 0 {
		slog.Error("Command returned error", "error", string(stderrBytes))
	}
	if len(stdoutBytes) > 0 {
		slog.Debug("Command returned output", "output", string(stdoutBytes))
	}

	if cmdErr != nil {
		return fmt.Errorf("command failed: %v", cmdErr)
	}

	return nil
}

// buildChromiumIPCArgs builds the argv slice (excluding argv[0]) to send over
// Chromium's SingletonSocket, matching what `open --args ...` would pass.
func buildChromiumIPCArgs(profileArgs []string, customArgs []string, url string) []string {
	args := make([]string, 0, len(profileArgs)+len(customArgs)+1)
	args = append(args, profileArgs...)
	if len(customArgs) > 0 {
		for _, a := range customArgs {
			if a == "--args" {
				continue
			}
			args = append(args, a)
		}
	} else {
		args = append(args, url)
	}
	return args
}

func buildOpenArgs(config BrowserConfig, openInBackground bool, profileArgs []string, hasProfile bool, needsNewInstance bool) []string {
	var openArgs []string
	if config.AppType == "bundleId" {
		openArgs = []string{"-b", config.Name}
	} else {
		openArgs = []string{"-a", config.Name}
	}

	if openInBackground {
		openArgs = append(openArgs, "-g")
	}

	hasCustomArgs := len(config.Args) > 0

	if hasProfile && needsNewInstance {
		openArgs = append(openArgs, "-n")
	}

	if hasProfile || hasCustomArgs {
		if !slices.Contains(config.Args, "--args") {
			openArgs = append(openArgs, "--args")
		}
		if hasProfile {
			openArgs = append(openArgs, profileArgs...)
		}
		if hasCustomArgs {
			openArgs = append(openArgs, config.Args...)
		} else {
			openArgs = append(openArgs, config.URL)
		}
	} else {
		openArgs = append(openArgs, config.URL)
	}

	return openArgs
}

func resolveBrowserProfileArgs(matchedBrowser *browserInfo, identifier string, profile string) ([]string, bool) {
	if matchedBrowser == nil {
		return nil, false
	}

	slog.Debug("Browser found in browsers.json", "identifier", identifier, "type", matchedBrowser.Type)

	if profile == "" {
		return nil, false
	}

	switch matchedBrowser.Type {
	case "Chromium":
		homeDir, err := util.UserHomeDir()
		if err != nil {
			slog.Info("Error getting home directory", "error", err)
			return nil, false
		}

		localStatePath := filepath.Join(homeDir, "Library/Application Support", matchedBrowser.ConfigDirRelative, "Local State")
		profilePath, ok := parseProfiles(localStatePath, profile)
		if ok {
			return []string{"--profile-directory=" + profilePath}, true
		}
	case "Firefox":
		homeDir, err := util.UserHomeDir()
		if err != nil {
			slog.Info("Error getting home directory", "error", err)
			return nil, false
		}

		profilesIniPath := filepath.Join(homeDir, "Library/Application Support", matchedBrowser.ConfigDirRelative, "profiles.ini")
		profileName, ok := parseFirefoxProfiles(profilesIniPath, profile)
		if ok {
			return []string{"-P", profileName}, true
		}
	default:
		slog.Info("Browser is not a supported browser type, skipping profile detection", "identifier", identifier)
	}

	return nil, false
}

func readFirefoxProfileNames(profilesIniPath string) []string {
	fi, err := os.Stat(profilesIniPath)
	if err != nil {
		slog.Info("Error reading profiles.ini", "path", profilesIniPath, "error", err)
		return []string{}
	}

	profileCacheMu.RLock()
	if cached, ok := firefoxProfileCache[profilesIniPath]; ok && cached.modTime.Equal(fi.ModTime()) && cached.size == fi.Size() {
		result := make([]string, len(cached.names))
		copy(result, cached.names)
		profileCacheMu.RUnlock()
		return result
	}
	profileCacheMu.RUnlock()

	data, err := os.ReadFile(profilesIniPath)
	if err != nil {
		slog.Info("Error reading profiles.ini", "path", profilesIniPath, "error", err)
		return []string{}
	}

	names := []string{}
	for _, line := range strings.Split(string(data), "\n") {
		line = strings.TrimSpace(line)
		if name, ok := strings.CutPrefix(line, "Name="); ok {
			names = append(names, name)
		}
	}

	profileCacheMu.Lock()
	cachedCopy := make([]string, len(names))
	copy(cachedCopy, names)
	firefoxProfileCache[profilesIniPath] = cachedFirefoxProfiles{
		modTime: fi.ModTime(),
		size:    fi.Size(),
		names:   cachedCopy,
	}
	profileCacheMu.Unlock()

	return names
}

func parseFirefoxProfiles(profilesIniPath string, profile string) (string, bool) {
	names := readFirefoxProfileNames(profilesIniPath)
	for _, name := range names {
		if name == profile {
			return name, true
		}
	}
	slog.Warn("Could not find profile in Firefox profiles.", "Expected profile", profile, "Available profiles", strings.Join(names, ", "))
	return "", false
}

// chromiumProfileMap returns a cached map of profile directory -> profile display name.
func chromiumProfileMap(localStatePath string) (map[string]string, bool) {
	fi, statErr := os.Stat(localStatePath)
	if statErr == nil {
		profileCacheMu.RLock()
		if cached, ok := chromiumProfileCache[localStatePath]; ok && cached.modTime.Equal(fi.ModTime()) && cached.size == fi.Size() {
			profileCacheMu.RUnlock()
			return cached.profiles, true
		}
		profileCacheMu.RUnlock()
	}

	// Attempt os.ReadFile even if os.Stat failed (e.g., on macOS App Data Protection,
	// open(2) triggers the TCC permission prompt whereas stat(2) may fail silently).
	data, err := os.ReadFile(localStatePath)
	if err != nil {
		if errors.Is(err, os.ErrPermission) {
			slog.Warn("Permission denied reading Chromium Local State (grant Finicky App Data access in System Settings -> Privacy & Security)", "path", localStatePath, "error", err)
		} else {
			slog.Info("Error reading Local State file", "path", localStatePath, "error", err)
		}
		return nil, false
	}

	if statErr != nil {
		fi, statErr = os.Stat(localStatePath)
	}

	var state chromiumLocalState
	if err := json.Unmarshal(data, &state); err != nil {
		slog.Info("Error parsing Local State JSON", "error", err)
		return nil, false
	}

	if state.Profile.InfoCache == nil {
		slog.Info("Could not find info_cache in profile section")
		return nil, false
	}

	profiles := make(map[string]string, len(state.Profile.InfoCache))
	for dir, info := range state.Profile.InfoCache {
		if info.Name != "" {
			profiles[dir] = info.Name
		}
	}

	if statErr == nil {
		profileCacheMu.Lock()
		chromiumProfileCache[localStatePath] = cachedChromiumProfiles{
			modTime:  fi.ModTime(),
			size:     fi.Size(),
			profiles: profiles,
		}
		profileCacheMu.Unlock()
	}

	return profiles, true
}

func isChromiumProfileDirName(name string) bool {
	if name == "Default" || name == "Guest Profile" || name == "System Profile" {
		return true
	}
	if rest, ok := strings.CutPrefix(name, "Profile "); ok && rest != "" {
		_, err := strconv.Atoi(rest)
		return err == nil
	}
	return false
}

func getAllChromiumProfiles(localStatePath string) []string {
	profiles, ok := chromiumProfileMap(localStatePath)
	if !ok {
		return []string{}
	}

	names := make([]string, 0, len(profiles))
	for _, name := range profiles {
		names = append(names, name)
	}
	slices.Sort(names)
	return names
}

func parseProfiles(localStatePath string, profile string) (string, bool) {
	profiles, ok := chromiumProfileMap(localStatePath)
	if !ok {
		// If Local State is unreadable (e.g. macOS App Data TCC restriction) but
		// the caller already specified a Chromium profile directory name like
		// "Default" or "Profile 6", pass it through instead of dropping the profile.
		if isChromiumProfileDirName(profile) {
			slog.Warn("Could not read Local State; using profile folder name directly", "profile", profile)
			return profile, true
		}
		return "", false
	}

	// Look for the specified profile by display name
	for profilePath, name := range profiles {
		if name == profile {
			slog.Info("Found profile by name", "name", name, "path", profilePath)
			return profilePath, true
		}
	}

	// If we didn't find the profile, try to find it by profile folder name
	slog.Debug("Could not find profile in browser profiles, trying to find by profile path", "profile", profile)
	if name, exists := profiles[profile]; exists {
		slog.Warn("Found profile using profile path", "path", profile, "name", name, "suggestion", "Please use the profile name instead")
		return profile, true
	}

	profileNames := make([]string, 0, len(profiles))
	for _, name := range profiles {
		profileNames = append(profileNames, name)
	}
	slices.Sort(profileNames)
	slog.Warn("Could not find profile in browser profiles.", "Expected profile", profile, "Available profiles", strings.Join(profileNames, ", "))

	return "", false
}

// GetProfilesForBrowser returns available profile names for a given browser app name or bundle ID.
// Returns empty slice if browser not in browsers.json, not supported, or profile files are unreadable.
func GetProfilesForBrowser(identifier string) []string {
	matchedBrowser := lookupKnownBrowser(identifier)
	if matchedBrowser == nil {
		return []string{}
	}

	homeDir, err := util.UserHomeDir()
	if err != nil {
		slog.Info("Error getting home directory", "error", err)
		return []string{}
	}

	switch matchedBrowser.Type {
	case "Chromium":
		localStatePath := filepath.Join(homeDir, "Library/Application Support", matchedBrowser.ConfigDirRelative, "Local State")
		return getAllChromiumProfiles(localStatePath)
	case "Firefox":
		profilesIniPath := filepath.Join(homeDir, "Library/Application Support", matchedBrowser.ConfigDirRelative, "profiles.ini")
		return readFirefoxProfileNames(profilesIniPath)
	default:
		return []string{}
	}
}

// formatCommand returns a properly shell-escaped string representation of the command
func formatCommand(path string, args []string) string {
	if len(args) == 0 {
		return shellescape.Quote(path)
	}

	quotedArgs := make([]string, len(args))
	for i, arg := range args {
		quotedArgs[i] = shellescape.Quote(arg)
	}

	return strings.Join(quotedArgs, " ")
}
