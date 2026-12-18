package resolver

import (
	"fmt"
	"log/slog"
	"sync"

	"finicky/browser"
	"finicky/config"
	"finicky/rules"
	"finicky/shorturl"

	"github.com/dop251/goja"
)

// OpenerInfo describes the process that triggered the URL open.
type OpenerInfo struct {
	Name        string `json:"name"`
	BundleID    string `json:"bundleId"`
	Path        string `json:"path"`
	WindowTitle string `json:"windowTitle,omitempty"`
}

var (
	cachedRulesMu    sync.RWMutex
	cachedRulesFile  rules.RulesFile
	cachedJSHandlers []map[string]interface{}
)

// SetCachedRules stores a snapshot of the JSON rules and pre-converts them to
// JS handler objects so evaluateURL avoids per-click allocations and disk reads.
func SetCachedRules(rf rules.RulesFile) {
	handlers := rules.ToJSHandlers(rf.Rules)
	cachedRulesMu.Lock()
	cachedRulesFile = rf
	cachedJSHandlers = handlers
	cachedRulesMu.Unlock()
}

func getCachedJSHandlers() []map[string]interface{} {
	cachedRulesMu.RLock()
	h := cachedJSHandlers
	cachedRulesMu.RUnlock()
	return h
}

// ResolveURL determines which browser to use for the given URL.
//
// vm may be nil (no configuration at all). Whether to merge JSON rules is
// derived from vm.IsJSConfig().
//
// Always returns a non-nil config. Returns a non-nil error only when JS
// evaluation failed.
func ResolveURL(vm *config.VM, urlStr string, opener *OpenerInfo, openInBackground bool) (*browser.BrowserConfig, error) {
	if vm != nil {
		cfg, err := evaluateURL(vm, urlStr, opener)
		if err != nil {
			return defaultBrowserConfig(urlStr, openInBackground), err
		}
		cfg.OpenInBackground = mergeBackground(cfg.OpenInBackground, openInBackground)
		return cfg, nil
	}
	return defaultBrowserConfig(urlStr, openInBackground), nil
}

func mergeBackground(fromConfig *bool, requested bool) *bool {
	if fromConfig != nil {
		return fromConfig
	}
	return &requested
}

func evaluateURL(vm *config.VM, url string, opener *OpenerInfo) (*browser.BrowserConfig, error) {
	// Resolve short URLs before taking the VM lock, since it may hit the network.
	originalURL := url
	var shortenerDomains []string
	if opts := vm.GetAllConfigOptions(); opts.URLShorteners != nil {
		shortenerDomains = *opts.URLShorteners
	}
	resolvedURL, err := shorturl.ResolveURLWithDomains(url, shortenerDomains)
	if err != nil {
		slog.Info("Failed to resolve short URL", "error", err, "url", url, "using", resolvedURL)
	}

	var openerArg interface{}
	if opener != nil {
		openerMap := map[string]interface{}{
			"name":     opener.Name,
			"bundleId": opener.BundleID,
			"path":     opener.Path,
		}
		if opener.WindowTitle != "" {
			openerMap["windowTitle"] = opener.WindowTitle
		}
		openerArg = openerMap
		slog.Debug("Setting opener", "name", opener.Name, "bundleId", opener.BundleID, "path", opener.Path, "windowTitle", opener.WindowTitle)
	} else {
		slog.Debug("No opener detected")
	}

	var extraHandlers interface{}
	if vm.IsJSConfig() {
		if h := getCachedJSHandlers(); len(h) > 0 {
			extraHandlers = h
		}
	}

	var browserResult browser.BrowserResult
	err = vm.CallOpenURL(resolvedURL, openerArg, originalURL, extraHandlers, func(rt *goja.Runtime, val goja.Value) error {
		return extractBrowserResult(rt, val, &browserResult)
	})
	if err != nil {
		return nil, err
	}

	slog.Debug("Final browser options",
		"name", browserResult.Browser.Name,
		"openInBackground", browserResult.Browser.OpenInBackground,
		"profile", browserResult.Browser.Profile,
		"args", browserResult.Browser.Args,
		"appType", browserResult.Browser.AppType,
	)

	var resultErr error
	if browserResult.Error != "" {
		resultErr = fmt.Errorf("%s", browserResult.Error)
	}
	return &browserResult.Browser, resultErr
}

// extractBrowserResult reads BrowserResult directly from the Goja return object,
// avoiding an intermediate Export() -> json.Marshal -> json.Unmarshal round-trip.
func extractBrowserResult(rt *goja.Runtime, val goja.Value, out *browser.BrowserResult) error {
	if val == nil || goja.IsNull(val) || goja.IsUndefined(val) {
		return fmt.Errorf("empty result from openUrl")
	}
	obj := val.ToObject(rt)
	if errVal := obj.Get("error"); errVal != nil && !goja.IsNull(errVal) && !goja.IsUndefined(errVal) {
		out.Error = errVal.String()
	}

	browserVal := obj.Get("browser")
	if browserVal == nil || goja.IsNull(browserVal) || goja.IsUndefined(browserVal) {
		return fmt.Errorf("missing browser in openUrl result")
	}
	bObj := browserVal.ToObject(rt)

	if v := bObj.Get("name"); v != nil && !goja.IsNull(v) && !goja.IsUndefined(v) {
		out.Browser.Name = v.String()
	}
	if v := bObj.Get("appType"); v != nil && !goja.IsNull(v) && !goja.IsUndefined(v) {
		out.Browser.AppType = v.String()
	}
	if v := bObj.Get("profile"); v != nil && !goja.IsNull(v) && !goja.IsUndefined(v) {
		out.Browser.Profile = v.String()
	}
	if v := bObj.Get("url"); v != nil && !goja.IsNull(v) && !goja.IsUndefined(v) {
		out.Browser.URL = v.String()
	}
	if v := bObj.Get("openInBackground"); v != nil && !goja.IsNull(v) && !goja.IsUndefined(v) {
		b := v.ToBoolean()
		out.Browser.OpenInBackground = &b
	}
	if v := bObj.Get("args"); v != nil && !goja.IsNull(v) && !goja.IsUndefined(v) {
		argsObj := v.ToObject(rt)
		if lenVal := argsObj.Get("length"); lenVal != nil && !goja.IsUndefined(lenVal) {
			n := int(lenVal.ToInteger())
			args := make([]string, 0, n)
			for i := 0; i < n; i++ {
				if item := argsObj.Get(fmt.Sprintf("%d", i)); item != nil && !goja.IsNull(item) && !goja.IsUndefined(item) {
					args = append(args, item.String())
				}
			}
			out.Browser.Args = args
		}
	}
	return nil
}

func defaultBrowserConfig(urlStr string, openInBackground bool) *browser.BrowserConfig {
	bg := openInBackground
	return &browser.BrowserConfig{
		Name:             "com.apple.Safari",
		AppType:          "bundleId",
		OpenInBackground: &bg,
		Args:             []string{},
		URL:              urlStr,
	}
}
