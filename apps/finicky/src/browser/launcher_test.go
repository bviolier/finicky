package browser

import (
	"bytes"
	"encoding/json"
	"io"
	"log/slog"
	"net"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"
)

func startMockChromiumSingleton(t *testing.T, reply string, delay time.Duration) (userDataDir string, receivedCh <-chan []string) {
	t.Helper()
	// Use short temp dir under /tmp so macOS sockaddr_un.sun_path (<104 bytes) never overflows.
	sockDir, err := os.MkdirTemp("/tmp", "finicky-sock-*")
	if err != nil {
		t.Fatalf("MkdirTemp: %v", err)
	}
	t.Cleanup(func() { os.RemoveAll(sockDir) })

	sockPath := filepath.Join(sockDir, "SingletonSocket")
	ln, err := net.Listen("unix", sockPath)
	if err != nil {
		t.Fatalf("listen unix %s: %v", sockPath, err)
	}
	t.Cleanup(func() { ln.Close() })

	userDataDir = t.TempDir()
	if err := os.Symlink(sockPath, filepath.Join(userDataDir, "SingletonSocket")); err != nil {
		t.Fatalf("symlink: %v", err)
	}

	ch := make(chan []string, 16)
	go func() {
		for {
			conn, err := ln.Accept()
			if err != nil {
				return
			}
			go func(c net.Conn) {
				defer c.Close()
				data, err := io.ReadAll(c)
				if err != nil {
					return
				}
				tokens := strings.Split(string(data), "\x00")
				ch <- tokens
				if delay > 0 {
					time.Sleep(delay)
				}
				if reply != "" {
					_, _ = c.Write([]byte(reply))
				}
			}(conn)
		}
	}()

	return userDataDir, ch
}

func TestChromiumSingleton_ProtocolAndACK(t *testing.T) {
	userDataDir, receivedCh := startMockChromiumSingleton(t, chromiumACKToken, 0)

	args := []string{"--profile-directory=Profile 2", "https://github.com/johnste/finicky"}
	start := time.Now()
	err := sendToChromiumSingleton(userDataDir, "", "Google Chrome", args, time.Second)
	elapsed := time.Since(start)
	if err != nil {
		t.Fatalf("sendToChromiumSingleton failed: %v", err)
	}
	if elapsed > 200*time.Millisecond {
		t.Errorf("singleton IPC took %v, expected <200ms", elapsed)
	}

	select {
	case tokens := <-receivedCh:
		if len(tokens) != 5 {
			t.Fatalf("expected 5 NUL-delimited tokens, got %d: %q", len(tokens), tokens)
		}
		if tokens[0] != "START" {
			t.Errorf("token[0] = %q, want START", tokens[0])
		}
		if tokens[1] == "" {
			t.Errorf("token[1] (cwd) should not be empty")
		}
		if tokens[2] != "Google Chrome" {
			t.Errorf("token[2] (argv[0]) = %q, want Google Chrome", tokens[2])
		}
		if tokens[3] != "--profile-directory=Profile 2" {
			t.Errorf("token[3] = %q", tokens[3])
		}
		if tokens[4] != "https://github.com/johnste/finicky" {
			t.Errorf("token[4] = %q", tokens[4])
		}
	case <-time.After(time.Second):
		t.Fatal("timed out waiting for mock Chromium server to receive message")
	}
}

func TestChromiumSingleton_ShutdownTriggersFallback(t *testing.T) {
	userDataDir, _ := startMockChromiumSingleton(t, chromiumShutdownToken, 0)

	err := sendToChromiumSingleton(userDataDir, "", "Google Chrome", []string{"https://example.com"}, time.Second)
	if err == nil {
		t.Fatal("expected error on SHUTDOWN reply so caller falls back to open")
	}
}

func TestChromiumSingleton_MissingSocketReturnsNotRunning(t *testing.T) {
	err := sendToChromiumSingleton(t.TempDir(), "", "Google Chrome", []string{"https://example.com"}, 200*time.Millisecond)
	if err == nil {
		t.Fatal("expected error when SingletonSocket does not exist")
	}
}

func TestChromiumSingleton_TimeoutReturnsErrorPromptly(t *testing.T) {
	userDataDir, _ := startMockChromiumSingleton(t, chromiumACKToken, 500*time.Millisecond)

	start := time.Now()
	err := sendToChromiumSingleton(userDataDir, "", "Google Chrome", []string{"https://example.com"}, 80*time.Millisecond)
	elapsed := time.Since(start)
	if err == nil {
		t.Fatal("expected timeout error from slow server")
	}
	if elapsed > 300*time.Millisecond {
		t.Errorf("timeout took %v, expected close to 80ms", elapsed)
	}
}

func TestHasCustomUserDataDir(t *testing.T) {
	cases := []struct {
		args []string
		want bool
	}{
		{nil, false},
		{[]string{"--incognito", "https://example.com"}, false},
		{[]string{"--user-data-dir=/tmp/chrome"}, true},
		{[]string{"--user-data-dir", "/tmp/chrome"}, true},
	}
	for _, tc := range cases {
		if got := hasCustomUserDataDir(tc.args); got != tc.want {
			t.Errorf("hasCustomUserDataDir(%v) = %v, want %v", tc.args, got, tc.want)
		}
	}
}

func TestBuildOpenArgs(t *testing.T) {
	cases := []struct {
		name             string
		cfg              BrowserConfig
		bg               bool
		profileArgs      []string
		hasProfile       bool
		needsNewInstance bool
		want             []string
	}{
		{
			name: "plain appName",
			cfg:  BrowserConfig{Name: "Safari", AppType: "appName", URL: "https://example.com"},
			want: []string{"-a", "Safari", "https://example.com"},
		},
		{
			name: "bundleId background",
			cfg:  BrowserConfig{Name: "com.apple.Safari", AppType: "bundleId", URL: "https://example.com"},
			bg:   true,
			want: []string{"-b", "com.apple.Safari", "-g", "https://example.com"},
		},
		{
			name:             "profile when browser NOT running omits -n",
			cfg:              BrowserConfig{Name: "Google Chrome", AppType: "appName", URL: "https://example.com"},
			profileArgs:      []string{"--profile-directory=Profile 1"},
			hasProfile:       true,
			needsNewInstance: false,
			want:             []string{"-a", "Google Chrome", "--args", "--profile-directory=Profile 1", "https://example.com"},
		},
		{
			name:             "profile when browser IS running includes -n",
			cfg:              BrowserConfig{Name: "Google Chrome", AppType: "appName", URL: "https://example.com"},
			profileArgs:      []string{"--profile-directory=Profile 1"},
			hasProfile:       true,
			needsNewInstance: true,
			want:             []string{"-a", "Google Chrome", "-n", "--args", "--profile-directory=Profile 1", "https://example.com"},
		},
		{
			name:             "custom args with existing --args not duplicated",
			cfg:              BrowserConfig{Name: "Google Chrome", AppType: "appName", Args: []string{"--args", "--incognito", "https://example.com"}},
			want:             []string{"-a", "Google Chrome", "--args", "--incognito", "https://example.com"},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := buildOpenArgs(tc.cfg, tc.bg, tc.profileArgs, tc.hasProfile, tc.needsNewInstance)
			if !reflect.DeepEqual(got, tc.want) {
				t.Errorf("got %v, want %v", got, tc.want)
			}
		})
	}
}

func TestChromiumProfileParsingAndCacheInvalidation(t *testing.T) {
	dir := t.TempDir()
	localStatePath := filepath.Join(dir, "Local State")

	writeState := func(profiles map[string]string, bloatSize int) {
		infoCache := map[string]interface{}{}
		for k, v := range profiles {
			infoCache[k] = map[string]interface{}{"name": v, "active_time": 123456.7}
		}
		payload := map[string]interface{}{
			"variations_compressed_seed": strings.Repeat("A", bloatSize),
			"profile": map[string]interface{}{
				"info_cache": infoCache,
			},
		}
		b, err := json.Marshal(payload)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(localStatePath, b, 0644); err != nil {
			t.Fatal(err)
		}
	}

	writeState(map[string]string{"Default": "Personal", "Profile 1": "Work"}, 200*1024)

	if p, ok := parseProfiles(localStatePath, "Work"); !ok || p != "Profile 1" {
		t.Fatalf("parseProfiles(Work) = (%q, %v), want (Profile 1, true)", p, ok)
	}
	if p, ok := parseProfiles(localStatePath, "Default"); !ok || p != "Default" {
		t.Fatalf("parseProfiles(Default by folder) = (%q, %v), want (Default, true)", p, ok)
	}
	if _, ok := parseProfiles(localStatePath, "NonExistent"); ok {
		t.Fatal("expected false for unknown profile")
	}

	all := getAllChromiumProfiles(localStatePath)
	if !reflect.DeepEqual(all, []string{"Personal", "Work"}) {
		t.Errorf("getAllChromiumProfiles = %v, want [Personal Work]", all)
	}

	// Update file with a new profile + bumped mtime; cache must invalidate.
	writeState(map[string]string{"Default": "Personal", "Profile 1": "Work", "Profile 2": "Client"}, 100)
	future := time.Now().Add(2 * time.Second)
	_ = os.Chtimes(localStatePath, future, future)

	if p, ok := parseProfiles(localStatePath, "Client"); !ok || p != "Profile 2" {
		t.Fatalf("after cache invalidation: parseProfiles(Client) = (%q, %v), want (Profile 2, true)", p, ok)
	}

	// When Local State is unreadable (e.g. macOS App Data TCC), direct folder names still work.
	missingPath := filepath.Join(dir, "does-not-exist")
	if p, ok := parseProfiles(missingPath, "Profile 6"); !ok || p != "Profile 6" {
		t.Fatalf("unreadable Local State with Profile 6: got (%q, %v), want (Profile 6, true)", p, ok)
	}
	if p, ok := parseProfiles(missingPath, "Default"); !ok || p != "Default" {
		t.Fatalf("unreadable Local State with Default: got (%q, %v), want (Default, true)", p, ok)
	}
	if _, ok := parseProfiles(missingPath, "Work"); ok {
		t.Fatal("unreadable Local State with display name should return false")
	}
}

func TestFirefoxProfileParsingAndCacheInvalidation(t *testing.T) {
	dir := t.TempDir()
	iniPath := filepath.Join(dir, "profiles.ini")
	content := "[Profile0]\nName=default-release\nIsRelative=1\n\n[Profile1]\nName=Work\n"
	if err := os.WriteFile(iniPath, []byte(content), 0644); err != nil {
		t.Fatal(err)
	}

	if name, ok := parseFirefoxProfiles(iniPath, "Work"); !ok || name != "Work" {
		t.Fatalf("parseFirefoxProfiles(Work) = (%q, %v)", name, ok)
	}
	if _, ok := parseFirefoxProfiles(iniPath, "Missing"); ok {
		t.Fatal("expected false for missing Firefox profile")
	}

	// Update file and verify invalidation
	content += "\n[Profile2]\nName=Dev\n"
	if err := os.WriteFile(iniPath, []byte(content), 0644); err != nil {
		t.Fatal(err)
	}
	future := time.Now().Add(2 * time.Second)
	_ = os.Chtimes(iniPath, future, future)

	if name, ok := parseFirefoxProfiles(iniPath, "Dev"); !ok || name != "Dev" {
		t.Fatalf("after cache invalidation: parseFirefoxProfiles(Dev) = (%q, %v)", name, ok)
	}
}

func TestLaunchBrowser_NoneAndDryRun(t *testing.T) {
	if err := LaunchBrowser(BrowserConfig{AppType: "none", URL: "https://example.com"}, false, false); err != nil {
		t.Fatalf("AppType none returned error: %v", err)
	}
	if err := LaunchBrowser(BrowserConfig{Name: "Google Chrome", AppType: "appName", Profile: "Work", URL: "https://example.com"}, true, false); err != nil {
		t.Fatalf("dryRun returned error: %v", err)
	}
}

func BenchmarkChromiumSingletonIPC(b *testing.B) {
	sockDir, err := os.MkdirTemp("/tmp", "finicky-bench-*")
	if err != nil {
		b.Fatal(err)
	}
	defer os.RemoveAll(sockDir)

	sockPath := filepath.Join(sockDir, "SingletonSocket")
	ln, err := net.Listen("unix", sockPath)
	if err != nil {
		b.Fatal(err)
	}
	defer ln.Close()

	userDataDir := b.TempDir()
	if err := os.Symlink(sockPath, filepath.Join(userDataDir, "SingletonSocket")); err != nil {
		b.Fatal(err)
	}

	go func() {
		var buf bytes.Buffer
		for {
			conn, err := ln.Accept()
			if err != nil {
				return
			}
			buf.Reset()
			_, _ = io.Copy(&buf, conn)
			_, _ = conn.Write([]byte(chromiumACKToken))
			conn.Close()
		}
	}()

	args := []string{"--profile-directory=Profile 1", "https://example.com"}
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if err := sendToChromiumSingleton(userDataDir, "", "Google Chrome", args, time.Second); err != nil {
			b.Fatal(err)
		}
	}
}

func BenchmarkChromiumProfileResolve_Cached500KB(b *testing.B) {
	prevLogger := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(io.Discard, nil)))
	b.Cleanup(func() { slog.SetDefault(prevLogger) })

	dir := b.TempDir()
	localStatePath := filepath.Join(dir, "Local State")
	payload := map[string]interface{}{
		"variations_compressed_seed": strings.Repeat("X", 500*1024),
		"profile": map[string]interface{}{
			"info_cache": map[string]interface{}{
				"Default":   map[string]interface{}{"name": "Personal"},
				"Profile 1": map[string]interface{}{"name": "Work"},
			},
		},
	}
	data, _ := json.Marshal(payload)
	_ = os.WriteFile(localStatePath, data, 0644)

	// Warm cache
	parseProfiles(localStatePath, "Work")

	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if p, ok := parseProfiles(localStatePath, "Work"); !ok || p != "Profile 1" {
			b.Fatal("unexpected profile miss")
		}
	}
}
