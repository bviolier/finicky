package version

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestIsUpdateAvailable(t *testing.T) {
	tests := []struct {
		name     string
		current  string
		latest   string
		expected bool
		wantErr  bool
	}{
		{"same version", "1.0.0", "1.0.0", false, false},
		{"newer version available", "1.0.0", "1.0.1", true, false},
		{"older version", "1.0.1", "1.0.0", false, false},
		{"v-prefixed versions", "v1.0.0", "v1.0.1", true, false},
		{"mixed prefixes", "1.0.0", "v1.0.1", true, false},
		{"pre-release vs stable", "1.0.0-beta", "1.0.0", true, false},
		{"invalid current version", "invalid", "1.0.0", false, true},
		{"invalid latest version", "1.0.0", "invalid", false, true},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := isUpdateAvailable(tt.current, tt.latest)
			if (err != nil) != tt.wantErr {
				t.Errorf("isUpdateAvailable() error = %v, wantErr %v", err, tt.wantErr)
				return
			}
			if got != tt.expected {
				t.Errorf("isUpdateAvailable() = %v, want %v", got, tt.expected)
			}
		})
	}
}

func TestGetCurrentVersion_XMLPlistAndCached(t *testing.T) {
	dir := t.TempDir()
	plistPath := filepath.Join(dir, "Info.plist")
	plist := `<?xml version="1.0" encoding="UTF-8"?>
<plist version="1.0"><dict>
  <key>CFBundleName</key><string>Finicky</string>
  <key>CFBundleVersion</key><string>4.9.1-test</string>
</dict></plist>`
	if err := os.WriteFile(plistPath, []byte(plist), 0644); err != nil {
		t.Fatal(err)
	}
	t.Setenv("BUNDLE_PATH", plistPath)

	if got := GetCurrentVersion(); got != "4.9.1-test" {
		t.Fatalf("GetCurrentVersion() = %q, want 4.9.1-test", got)
	}

	start := time.Now()
	for i := 0; i < 1000; i++ {
		if got := GetCurrentVersion(); got != "4.9.1-test" {
			t.Fatalf("cached GetCurrentVersion() = %q", got)
		}
	}
	if elapsed := time.Since(start); elapsed > 50*time.Millisecond {
		t.Errorf("1000 cached GetCurrentVersion calls took %v, expected <50ms", elapsed)
	}
}

func BenchmarkGetCurrentVersion(b *testing.B) {
	dir := b.TempDir()
	plistPath := filepath.Join(dir, "Info.plist")
	plist := `<?xml version="1.0" encoding="UTF-8"?><plist version="1.0"><dict><key>CFBundleVersion</key><string>4.9.1</string></dict></plist>`
	_ = os.WriteFile(plistPath, []byte(plist), 0644)
	b.Setenv("BUNDLE_PATH", plistPath)
	_ = GetCurrentVersion()

	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		_ = GetCurrentVersion()
	}
}
