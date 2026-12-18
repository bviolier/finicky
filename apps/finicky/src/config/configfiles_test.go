package config

import (
	"os"
	"path/filepath"
	"reflect"
	"testing"
	"time"
)

func TestBabelTransform_SkipsWhenNoNamedCaptureGroups(t *testing.T) {
	dir := t.TempDir()
	cfgPath := filepath.Join(dir, "finicky.js")
	content := `export default {
  defaultBrowser: "Safari",
  handlers: [{ match: /^https:\/\/github\.com\/.*/, browser: "Google Chrome" }]
};`
	if err := os.WriteFile(cfgPath, []byte(content), 0644); err != nil {
		t.Fatal(err)
	}

	cfw := &ConfigFileWatcher{}
	start := time.Now()
	outPath, err := cfw.babelTransform(cfgPath)
	elapsed := time.Since(start)
	if err != nil {
		t.Fatalf("babelTransform failed: %v", err)
	}
	if outPath != cfgPath {
		t.Errorf("expected original path %q when Babel is skipped, got %q", cfgPath, outPath)
	}
	if elapsed > 50*time.Millisecond {
		t.Errorf("skipping Babel took %v, expected <50ms", elapsed)
	}
}

func TestBabelTransform_TransformsAndCachesNamedCaptureGroups(t *testing.T) {
	dir := t.TempDir()
	cfgPath := filepath.Join(dir, "finicky_named.js")
	content := `export default {
  defaultBrowser: "Safari",
  handlers: [{ match: /https:\/\/example\.com\/(?<id>\d+)/, browser: "Google Chrome" }]
};`
	if err := os.WriteFile(cfgPath, []byte(content), 0644); err != nil {
		t.Fatal(err)
	}

	cfw := &ConfigFileWatcher{}
	// First call transforms (or hits existing persistent cache)
	outPath1, err := cfw.babelTransform(cfgPath)
	if err != nil {
		t.Fatalf("first babelTransform failed: %v", err)
	}
	if outPath1 == cfgPath {
		t.Fatalf("expected transformed file path, got original %q", outPath1)
	}

	// Second call MUST hit the persistent disk cache BEFORE invoking Babel
	start := time.Now()
	outPath2, err := cfw.babelTransform(cfgPath)
	elapsed := time.Since(start)
	if err != nil {
		t.Fatalf("second babelTransform failed: %v", err)
	}
	if outPath2 != outPath1 {
		t.Errorf("got %q, want cached %q", outPath2, outPath1)
	}
	if elapsed > 50*time.Millisecond {
		t.Errorf("cached babelTransform took %v, expected <50ms (regression: running Babel before checking cache)", elapsed)
	}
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

func BenchmarkBabelTransform_SkipNoNamedGroups(b *testing.B) {
	dir := b.TempDir()
	cfgPath := filepath.Join(dir, "finicky.js")
	_ = os.WriteFile(cfgPath, []byte(`export default { defaultBrowser: "Safari" };`), 0644)
	cfw := &ConfigFileWatcher{}

	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if _, err := cfw.babelTransform(cfgPath); err != nil {
			b.Fatal(err)
		}
	}
}
