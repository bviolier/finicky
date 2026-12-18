//go:build darwin

package util

import (
	"strings"
	"testing"
	"time"
)

func TestGetSystemInfo(t *testing.T) {
	info := GetSystemInfo()

	if info["localizedName"] == "" {
		t.Error("localizedName is empty")
	}
	if info["name"] == "" {
		t.Error("name is empty")
	}
}

func TestUserHomeDir(t *testing.T) {
	dir, err := UserHomeDir()
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if !strings.HasPrefix(dir, "/") {
		t.Errorf("expected absolute path, got %q", dir)
	}
}

func TestUserCacheDir(t *testing.T) {
	dir, err := UserCacheDir()
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if !strings.HasPrefix(dir, "/") {
		t.Errorf("expected absolute path, got %q", dir)
	}
}

func TestShortenPath(t *testing.T) {
	home, err := UserHomeDir()
	if err != nil {
		t.Skip("could not get home dir")
	}

	cases := []struct {
		input string
		want  string
	}{
		{home, "~"},
		{home + "/foo/bar", "~/foo/bar"},
		{"/other/path", "/other/path"},
		{"", ""},
	}
	for _, c := range cases {
		if got := ShortenPath(c.input); got != c.want {
			t.Errorf("ShortenPath(%q) = %q, want %q", c.input, got, c.want)
		}
	}
}

func TestGetSystemInfo_FastNoDNSBlock(t *testing.T) {
	// Warm up cache once
	_ = GetSystemInfo()

	start := time.Now()
	for i := 0; i < 100; i++ {
		info := GetSystemInfo()
		if info["name"] == "" || info["localizedName"] == "" {
			t.Fatalf("unexpected empty system info: %+v", info)
		}
	}
	if elapsed := time.Since(start); elapsed > 50*time.Millisecond {
		t.Errorf("100 GetSystemInfo calls took %v, expected <50ms", elapsed)
	}
}

func TestGetWindowTitle_InvalidPIDReturnsEmptyPromptly(t *testing.T) {
	start := time.Now()
	if got := GetWindowTitle(0); got != "" {
		t.Errorf("GetWindowTitle(0) = %q, want empty", got)
	}
	if got := GetWindowTitle(-1); got != "" {
		t.Errorf("GetWindowTitle(-1) = %q, want empty", got)
	}
	if elapsed := time.Since(start); elapsed > 100*time.Millisecond {
		t.Errorf("GetWindowTitle on invalid PIDs took %v", elapsed)
	}
}

func BenchmarkGetSystemInfo(b *testing.B) {
	_ = GetSystemInfo()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		_ = GetSystemInfo()
	}
}
