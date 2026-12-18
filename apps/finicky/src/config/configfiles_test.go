package config

import (
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"reflect"
	"testing"
	"time"
)

func TestBundleConfig_CacheHitAndInvalidation(t *testing.T) {
	dir := t.TempDir()
	cfgPath := filepath.Join(dir, "finicky.js")
	content1 := `export default { defaultBrowser: "Safari" };`
	if err := os.WriteFile(cfgPath, []byte(content1), 0644); err != nil {
		t.Fatal(err)
	}

	cfw := &ConfigFileWatcher{
		customConfigPath: cfgPath,
		namespace:        "finickyConfig",
		cache: &ConfigCache{
			cachePath: filepath.Join(dir, "cache.json"),
		},
	}

	bundle1, resolved1, err := cfw.BundleConfig()
	if err != nil {
		t.Fatalf("first BundleConfig failed: %v", err)
	}
	if resolved1 != cfgPath {
		t.Errorf("resolved path = %q, want %q", resolved1, cfgPath)
	}
	if _, err := os.Stat(bundle1); err != nil {
		t.Fatalf("bundle file missing: %v", err)
	}

	// Second call should hit cache quickly
	start := time.Now()
	bundle2, _, err := cfw.BundleConfig()
	if err != nil {
		t.Fatalf("second BundleConfig failed: %v", err)
	}
	if bundle2 != bundle1 {
		t.Errorf("expected cached bundle %q, got %q", bundle1, bundle2)
	}
	if elapsed := time.Since(start); elapsed > 20*time.Millisecond {
		t.Errorf("cache hit took %v, expected <20ms", elapsed)
	}

	// Modify config with future mtime -> cache invalidates and rebundles
	content2 := `export default { defaultBrowser: "Firefox" };`
	if err := os.WriteFile(cfgPath, []byte(content2), 0644); err != nil {
		t.Fatal(err)
	}
	future := time.Now().Add(2 * time.Second)
	_ = os.Chtimes(cfgPath, future, future)

	bundle3, _, err := cfw.BundleConfig()
	if err != nil {
		t.Fatalf("rebundle after edit failed: %v", err)
	}
	bundledBytes, err := os.ReadFile(bundle3)
	if err != nil {
		t.Fatal(err)
	}
	if string(bundledBytes) == "" || !containsString(string(bundledBytes), "Firefox") {
		t.Errorf("expected rebundled output to contain Firefox")
	}
}

func containsString(haystack, needle string) bool {
	return len(needle) == 0 || (len(haystack) >= len(needle) && indexOf(haystack, needle) >= 0)
}

func indexOf(s, sub string) int {
	for i := 0; i+len(sub) <= len(s); i++ {
		if s[i:i+len(sub)] == sub {
			return i
		}
	}
	return -1
}

func TestVM_URLShortenersOption(t *testing.T) {
	apiBytes, err := os.ReadFile("../assets/finickyConfigAPI.js")
	if err != nil {
		t.Fatalf("failed to read finickyConfigAPI.js: %v", err)
	}

	t.Run("omitted returns nil", func(t *testing.T) {
		vm, err := NewFromScript(apiBytes, "finickyConfig", `var finickyConfig = { default: { defaultBrowser: "Safari" } };`)
		if err != nil {
			t.Fatal(err)
		}
		if opts := vm.GetAllConfigOptions(); opts.URLShorteners != nil {
			t.Errorf("expected nil URLShorteners when omitted, got %v", *opts.URLShorteners)
		}
	})

	t.Run("empty array disables shorteners", func(t *testing.T) {
		vm, err := NewFromScript(apiBytes, "finickyConfig", `var finickyConfig = { default: { defaultBrowser: "Safari", options: { urlShorteners: [] } } };`)
		if err != nil {
			t.Fatal(err)
		}
		opts := vm.GetAllConfigOptions()
		if opts.URLShorteners == nil || len(*opts.URLShorteners) != 0 {
			t.Errorf("expected non-nil empty slice, got %v", opts.URLShorteners)
		}
	})

	t.Run("custom domains parsed", func(t *testing.T) {
		vm, err := NewFromScript(apiBytes, "finickyConfig", `var finickyConfig = { default: { defaultBrowser: "Safari", options: { urlShorteners: ["go.corp.internal", "bit.ly"] } } };`)
		if err != nil {
			t.Fatal(err)
		}
		opts := vm.GetAllConfigOptions()
		want := []string{"go.corp.internal", "bit.ly"}
		if opts.URLShorteners == nil || !reflect.DeepEqual(*opts.URLShorteners, want) {
			t.Errorf("got %v, want %v", opts.URLShorteners, want)
		}
	})
}

func BenchmarkBundleConfig_CacheHit(b *testing.B) {
	prevLogger := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(io.Discard, nil)))
	b.Cleanup(func() { slog.SetDefault(prevLogger) })

	dir := b.TempDir()
	cfgPath := filepath.Join(dir, "finicky.js")
	_ = os.WriteFile(cfgPath, []byte(`export default { defaultBrowser: "Safari" };`), 0644)

	cfw := &ConfigFileWatcher{
		customConfigPath: cfgPath,
		namespace:        "finickyConfig",
		cache: &ConfigCache{
			cachePath: filepath.Join(dir, "cache.json"),
		},
	}
	if _, _, err := cfw.BundleConfig(); err != nil {
		b.Fatal(err)
	}

	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if _, _, err := cfw.BundleConfig(); err != nil {
			b.Fatal(err)
		}
	}
}
