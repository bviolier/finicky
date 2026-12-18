package resolver_test

import (
	"fmt"
	"net/url"
	"os"
	"strings"
	"sync"
	"testing"

	"finicky/config"
	. "finicky/resolver"
)

func apiContent(t *testing.T) []byte {
	t.Helper()
	b, err := os.ReadFile("../assets/finickyConfigAPI.js")
	if err != nil {
		t.Fatalf("failed to load finickyConfigAPI.js: %v", err)
	}
	return b
}

func jsVM(t *testing.T, configObj string) *config.VM {
	t.Helper()
	script := "var finickyConfig = { default: " + configObj + " };"
	vm, err := config.NewFromScript(apiContent(t), "finickyConfig", script)
	if err != nil {
		t.Fatalf("failed to create VM from JS: %v", err)
	}
	return vm
}

func TestResolveURL_NoConfig(t *testing.T) {
	result, err := ResolveURL(nil, "https://example.com", nil, false)
	if err != nil {
		t.Fatal(err)
	}
	if result.Name != "com.apple.Safari" {
		t.Errorf("got %q, want %q", result.Name, "com.apple.Safari")
	}
}

func TestResolveURL_JSConfig(t *testing.T) {
	vm := jsVM(t, `({
		defaultBrowser: "Safari",
		handlers: [
			{ match: "*github.com/*", browser: "Firefox" },
			{ match: "https://linear.app/*", browser: "Google Chrome" }
		]
	})`)

	tests := []struct {
		url     string
		browser string
	}{
		{"https://github.com/johnste/finicky", "Firefox"},
		{"https://gist.github.com/foo", "Firefox"},
		{"https://linear.app/team/issue/123", "Google Chrome"},
		{"https://example.com", "Safari"},
	}
	for _, tt := range tests {
		t.Run(tt.url, func(t *testing.T) {
			result, err := ResolveURL(vm, tt.url, nil, false)
			if err != nil {
				t.Fatal(err)
			}
			if result.Name != tt.browser {
				t.Errorf("got %q, want %q", result.Name, tt.browser)
			}
		})
	}
}

func TestResolveURL_JSConfigFunctionHandler(t *testing.T) {
	vm := jsVM(t, `({
		defaultBrowser: "Safari",
		handlers: [{
			match: function(request, { opener }) {
				return opener && opener.bundleId === "com.apple.Terminal";
			},
			browser: "Firefox"
		}]
	})`)

	terminal := &OpenerInfo{Name: "Terminal", BundleID: "com.apple.Terminal", Path: "/Applications/Utilities/Terminal.app"}
	other := &OpenerInfo{Name: "Finder", BundleID: "com.apple.finder", Path: "/System/Library/CoreServices/Finder.app"}

	result, err := ResolveURL(vm, "https://example.com", terminal, false)
	if err != nil {
		t.Fatal(err)
	}
	if result.Name != "Firefox" {
		t.Errorf("terminal opener: got %q, want %q", result.Name, "Firefox")
	}

	result, err = ResolveURL(vm, "https://example.com", other, false)
	if err != nil {
		t.Fatal(err)
	}
	if result.Name != "Safari" {
		t.Errorf("other opener: got %q, want %q", result.Name, "Safari")
	}
}

func TestResolveURL_RewriteRule(t *testing.T) {
	vm := jsVM(t, `({
		defaultBrowser: "Safari",
		rewrite: [{
			match: "https://www.youtube.com/watch*",
			url: function(url) {
				return url.href.replace("https://www.youtube.com/watch", "https://youtu.be/");
			}
		}]
	})`)

	result, err := ResolveURL(vm, "https://www.youtube.com/watch?v=dQw4w9WgXcQ", nil, false)
	if err != nil {
		t.Fatal(err)
	}
	if result.URL != "https://youtu.be/?v=dQw4w9WgXcQ" {
		t.Errorf("rewritten URL: got %q", result.URL)
	}
}

func TestResolveURL_OpenInBackground(t *testing.T) {
	result, err := ResolveURL(nil, "https://example.com", nil, true)
	if err != nil {
		t.Fatal(err)
	}
	if result.OpenInBackground == nil || !*result.OpenInBackground {
		t.Error("expected OpenInBackground=true")
	}
}

func TestResolveURL_Concurrent(t *testing.T) {
	vm := jsVM(t, `({
		defaultBrowser: "Safari",
		handlers: [
			{ match: "https://github.com/*", browser: "Firefox" },
			{ match: "https://linear.app/*", browser: "Google Chrome" }
		]
	})`)

	cases := []struct{ url, browser string }{
		{"https://github.com/johnste/finicky", "Firefox"},
		{"https://linear.app/team/issue/123", "Google Chrome"},
	}

	var wg sync.WaitGroup
	errs := make(chan error, 200)
	for i := 0; i < 200; i++ {
		tc := cases[i%len(cases)]
		wg.Add(1)
		go func() {
			defer wg.Done()
			result, err := ResolveURL(vm, tc.url, nil, false)
			if err != nil {
				errs <- err
				return
			}
			if result.Name != tc.browser || result.URL != tc.url {
				errs <- fmt.Errorf("%s: got %q %q, want %q", tc.url, result.Name, result.URL, tc.browser)
			}
		}()
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		t.Error(err)
	}
}

func TestResolveURL_WindowTitleRouting(t *testing.T) {
	vm := jsVM(t, `({
		defaultBrowser: "Safari",
		handlers: [
			{
				match: function(_url, { opener }) {
					return Boolean(opener && opener.windowTitle && opener.windowTitle.includes("Acme Corp"));
				},
				browser: { name: "Google Chrome", profile: "Work" }
			},
			{
				match: function(_url, { opener }) {
					return Boolean(opener && opener.windowTitle && opener.windowTitle.includes("Friends"));
				},
				browser: { name: "Google Chrome", profile: "Personal" }
			}
		]
	})`)

	workSlack := &OpenerInfo{Name: "Slack", BundleID: "com.tinyspeck.slackmacgap", Path: "/Applications/Slack.app", WindowTitle: "Slack - Acme Corp - #eng"}
	personalSlack := &OpenerInfo{Name: "Slack", BundleID: "com.tinyspeck.slackmacgap", Path: "/Applications/Slack.app", WindowTitle: "Slack - Friends - #general"}

	res, err := ResolveURL(vm, "https://docs.google.com/doc/1", workSlack, false)
	if err != nil || res.Name != "Google Chrome" || res.Profile != "Work" {
		t.Fatalf("work Slack: got (%+v, %v), want Chrome/Work", res, err)
	}

	res, err = ResolveURL(vm, "https://docs.google.com/doc/1", personalSlack, false)
	if err != nil || res.Name != "Google Chrome" || res.Profile != "Personal" {
		t.Fatalf("personal Slack: got (%+v, %v), want Chrome/Personal", res, err)
	}
}

func TestResolveURL_SafelinksUnwrappedBeforeMatching(t *testing.T) {
	vm := jsVM(t, `({
		defaultBrowser: "Safari",
		handlers: [
			{ match: "*github.com/*", browser: { name: "Google Chrome", profile: "Work" } }
		]
	})`)

	target := "https://github.com/johnste/finicky"
	safelink := "https://nam10.safelinks.protection.outlook.com/?url=" + url.QueryEscape(target) + "&data=xyz"

	res, err := ResolveURL(vm, safelink, nil, false)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if res.Name != "Google Chrome" || res.Profile != "Work" || res.URL != target {
		t.Errorf("got (%+v), want Chrome/Work with unwrapped URL %q", res, target)
	}
}

func TestResolveURL_InPlaceRewritePreservesOriginalURL(t *testing.T) {
	vm := jsVM(t, `({
		defaultBrowser: "Safari",
		rewrite: [{
			match: "*example.com*",
			url: function(u) {
				u.searchParams.delete("utm_source");
				return u;
			}
		}],
		handlers: [{
			match: function(u, { originalUrl }) {
				return originalUrl && originalUrl.href.includes("utm_source=mail") && !u.href.includes("utm_source");
			},
			browser: "Firefox"
		}]
	})`)

	res, err := ResolveURL(vm, "https://example.com/page?utm_source=mail&id=42", nil, false)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if res.Name != "Firefox" {
		t.Errorf("expected Firefox (originalUrl preserved), got %q", res.Name)
	}
	if res.URL != "https://example.com/page?id=42" {
		t.Errorf("expected stripped URL, got %q", res.URL)
	}
}

func TestResolveURL_DynamicBrowserOptionsAndNullBrowser(t *testing.T) {
	vm := jsVM(t, `({
		defaultBrowser: "Safari",
		handlers: [
			{ match: "*blocked.example/*", browser: null },
			{
				match: "*work.example/*",
				browser: function() {
					return { name: "Google Chrome", profile: "Work", openInBackground: true, args: ["--incognito"] };
				}
			}
		]
	})`)

	res, err := ResolveURL(vm, "https://blocked.example/ad", nil, false)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if res.AppType != "none" {
		t.Errorf("expected AppType=none for null browser, got %q", res.AppType)
	}

	res, err = ResolveURL(vm, "https://work.example/app", nil, false)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if res.Name != "Google Chrome" || res.Profile != "Work" || res.OpenInBackground == nil || !*res.OpenInBackground || len(res.Args) != 1 || res.Args[0] != "--incognito" {
		t.Errorf("unexpected dynamic browser config: %+v", res)
	}
}

func buildLargeConfigVM(tb testing.TB, handlerCount int) *config.VM {
	tb.Helper()
	apiBytes, err := os.ReadFile("../assets/finickyConfigAPI.js")
	if err != nil {
		tb.Fatalf("failed to load finickyConfigAPI.js: %v", err)
	}
	handlers := make([]string, 0, handlerCount)
	for i := 0; i < handlerCount; i++ {
		handlers = append(handlers, fmt.Sprintf(
			`{ match: ["*.service%d.example.com/*", "https://app%d.internal.org/*"], browser: { name: "Google Chrome", profile: "Work" } }`,
			i, i,
		))
	}
	script := fmt.Sprintf(`var finickyConfig = { default: { defaultBrowser: "Safari", handlers: [%s] } };`, strings.Join(handlers, ","))
	vm, err := config.NewFromScript(apiBytes, "finickyConfig", script)
	if err != nil {
		tb.Fatalf("NewFromScript: %v", err)
	}
	return vm
}

func BenchmarkResolveURL_SmallConfig(b *testing.B) {
	vm := buildLargeConfigVM(b, 3)
	opener := &OpenerInfo{Name: "Slack", BundleID: "com.tinyspeck.slackmacgap", Path: "/Applications/Slack.app"}
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if _, err := ResolveURL(vm, "https://app1.internal.org/dashboard", opener, false); err != nil {
			b.Fatal(err)
		}
	}
}

func BenchmarkResolveURL_50HandlersHit(b *testing.B) {
	vm := buildLargeConfigVM(b, 50)
	opener := &OpenerInfo{Name: "Slack", BundleID: "com.tinyspeck.slackmacgap", Path: "/Applications/Slack.app"}
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if _, err := ResolveURL(vm, "https://app25.internal.org/issues/42", opener, false); err != nil {
			b.Fatal(err)
		}
	}
}

func BenchmarkResolveURL_50HandlersMiss(b *testing.B) {
	vm := buildLargeConfigVM(b, 50)
	opener := &OpenerInfo{Name: "Slack", BundleID: "com.tinyspeck.slackmacgap", Path: "/Applications/Slack.app"}
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if _, err := ResolveURL(vm, "https://unmatched.example.org/some/path?a=1", opener, false); err != nil {
			b.Fatal(err)
		}
	}
}

func BenchmarkVMSetup_50Handlers(b *testing.B) {
	apiBytes, err := os.ReadFile("../assets/finickyConfigAPI.js")
	if err != nil {
		b.Fatal(err)
	}
	handlers := make([]string, 0, 50)
	for i := 0; i < 50; i++ {
		handlers = append(handlers, fmt.Sprintf(`{ match: "*.service%d.example.com/*", browser: "Google Chrome" }`, i))
	}
	script := fmt.Sprintf(`var finickyConfig = { default: { defaultBrowser: "Safari", handlers: [%s] } };`, strings.Join(handlers, ","))
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if _, err := config.NewFromScript(apiBytes, "finickyConfig", script); err != nil {
			b.Fatal(err)
		}
	}
}
