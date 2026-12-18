package config

import (
	"crypto/sha256"
	"finicky/util"
	"fmt"
	"log/slog"
	"os"
	"sync"

	"github.com/dop251/goja"
)

var (
	compiledAPIMu sync.Mutex
	compiledAPIs  = make(map[[32]byte]*goja.Program)
)

func getCompiledAPI(apiContent []byte) (*goja.Program, error) {
	sum := sha256.Sum256(apiContent)
	compiledAPIMu.Lock()
	if prog, ok := compiledAPIs[sum]; ok {
		compiledAPIMu.Unlock()
		return prog, nil
	}
	compiledAPIMu.Unlock()

	prog, err := goja.Compile("finickyConfigAPI.js", string(apiContent), false)
	if err != nil {
		return nil, err
	}

	compiledAPIMu.Lock()
	compiledAPIs[sum] = prog
	compiledAPIMu.Unlock()
	return prog, nil
}

type VM struct {
	mu             sync.Mutex
	runtime        *goja.Runtime
	namespace      string
	openURLFn      goja.Callable
	finalConfigVal goja.Value
	cachedOptions  ConfigOptions
}

// ConfigOptions holds the values of all runtime config options.
type ConfigOptions struct {
	KeepRunning   bool      `json:"keepRunning"`
	HideIcon      bool      `json:"hideIcon"`
	LogRequests   bool      `json:"logRequests"`
	URLShorteners *[]string `json:"urlShorteners,omitempty"`
}

// New creates a VM from a bundled JS config file on disk.
func New(apiContent []byte, namespace string, bundlePath string) (*VM, error) {
	var content []byte
	if bundlePath != "" {
		var err error
		content, err = os.ReadFile(bundlePath)
		if err != nil {
			return nil, fmt.Errorf("failed to read file: %v", err)
		}
	}
	return newFromContent(apiContent, namespace, content)
}

// NewFromScript creates a VM from an inline JavaScript config string.
func NewFromScript(apiContent []byte, namespace string, script string) (*VM, error) {
	return newFromContent(apiContent, namespace, []byte(script))
}

func newFromContent(apiContent []byte, namespace string, content []byte) (*VM, error) {
	vm := &VM{
		runtime:   goja.New(),
		namespace: namespace,
	}
	if err := vm.setup(apiContent, content); err != nil {
		return nil, err
	}
	return vm, nil
}

func (vm *VM) setup(apiContent []byte, content []byte) error {
	vm.runtime.Set("self", vm.runtime.GlobalObject())
	vm.runtime.Set("console", GetConsoleMap())

	apiProg, err := getCompiledAPI(apiContent)
	if err != nil {
		return fmt.Errorf("failed to compile api script: %v", err)
	}
	if _, err := vm.runtime.RunProgram(apiProg); err != nil {
		return fmt.Errorf("failed to run api script: %v", err)
	}

	apiObj := vm.runtime.Get("finickyConfigAPI").ToObject(vm.runtime)
	userAPI := apiObj.Get("utilities").ToObject(vm.runtime)
	finicky := make(map[string]interface{})
	for _, key := range userAPI.Keys() {
		finicky[key] = userAPI.Get(key)
	}

	finicky["getModifierKeys"] = util.GetModifierKeys
	finicky["getSystemInfo"] = util.GetSystemInfo
	finicky["getPowerInfo"] = util.GetPowerInfo
	finicky["isAppRunning"] = util.IsAppRunning
	vm.runtime.Set("finicky", finicky)

	if len(content) > 0 {
		if _, err := vm.runtime.RunString(string(content)); err != nil {
			return fmt.Errorf("error while running config script: %v", err)
		}
	} else {
		vm.runtime.Set(vm.namespace, map[string]interface{}{})
	}

	vm.runtime.Set("namespace", vm.namespace)
	finalConfig, err := vm.runtime.RunString("finickyConfigAPI.getConfiguration(namespace)")
	if err != nil {
		return fmt.Errorf("failed to get merged config: %v", err)
	}

	vm.runtime.Set("finalConfig", finalConfig)
	vm.finalConfigVal = finalConfig

	validConfig, err := vm.runtime.RunString("finickyConfigAPI.validateConfig(finalConfig)")
	if err != nil {
		return fmt.Errorf("failed to validate config: %v", err)
	}
	if !validConfig.ToBoolean() {
		return fmt.Errorf("configuration is invalid")
	}

	openURLVal := apiObj.Get("openUrl")
	fn, ok := goja.AssertFunction(openURLVal)
	if !ok {
		return fmt.Errorf("finickyConfigAPI.openUrl is not a function")
	}
	vm.openURLFn = fn
	vm.cachedOptions = vm.readAllConfigOptionsLocked()
	return nil
}

func (vm *VM) readAllConfigOptionsLocked() ConfigOptions {
	defaults := ConfigOptions{
		KeepRunning: true,
		HideIcon:    false,
		LogRequests: false,
	}
	script := `({
		keepRunning:   finickyConfigAPI.getOption('keepRunning',   finalConfig, true),
		hideIcon:      finickyConfigAPI.getOption('hideIcon',      finalConfig, false),
		logRequests:   finickyConfigAPI.getOption('logRequests',   finalConfig, false),
		urlShorteners: finickyConfigAPI.getOption('urlShorteners', finalConfig, null)
	})`
	val, err := vm.runtime.RunString(script)
	if err != nil {
		slog.Error("Failed to get config options", "error", err)
		return defaults
	}
	obj := val.ToObject(vm.runtime)
	opts := ConfigOptions{
		KeepRunning: obj.Get("keepRunning").ToBoolean(),
		HideIcon:    obj.Get("hideIcon").ToBoolean(),
		LogRequests: obj.Get("logRequests").ToBoolean(),
	}
	if shortenersVal := obj.Get("urlShorteners"); shortenersVal != nil && !goja.IsNull(shortenersVal) && !goja.IsUndefined(shortenersVal) {
		if exported, ok := shortenersVal.Export().([]interface{}); ok {
			list := make([]string, 0, len(exported))
			for _, item := range exported {
				if s, ok := item.(string); ok {
					list = append(list, s)
				}
			}
			opts.URLShorteners = &list
		}
	}
	return opts
}

// GetAllConfigOptions returns the cached runtime config options for this VM.
// Safe to call on a nil VM — returns defaults in that case.
func (vm *VM) GetAllConfigOptions() ConfigOptions {
	if vm == nil || vm.runtime == nil {
		return ConfigOptions{KeepRunning: true}
	}
	return vm.cachedOptions
}

// CallOpenURL invokes the cached finickyConfigAPI.openUrl callable directly
// without parsing/compiling a JS snippet on every URL open.
func (vm *VM) CallOpenURL(
	urlStr string,
	opener interface{},
	originalURL string,
	parse func(*goja.Runtime, goja.Value) error,
) error {
	vm.mu.Lock()
	defer vm.mu.Unlock()

	res, err := vm.openURLFn(
		goja.Undefined(),
		vm.runtime.ToValue(urlStr),
		vm.runtime.ToValue(opener),
		vm.runtime.ToValue(originalURL),
		vm.finalConfigVal,
	)
	if err != nil {
		return fmt.Errorf("failed to evaluate URL in config: %v", err)
	}
	return parse(vm.runtime, res)
}
