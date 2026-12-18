//go:build !race

package resolver_test

import (
	"testing"
	"time"

	. "finicky/resolver"
	"finicky/rules"
)

// TestPerformanceBudgets_ResolveURL enforces strict production latency budgets
// (built without -race so race-detector instrumentation doesn't distort Goja timings).
func TestPerformanceBudgets_ResolveURL(t *testing.T) {
	vm := buildLargeConfigVM(t, 50)
	SetCachedRules(rules.RulesFile{
		DefaultBrowser: "Safari",
		Rules: []rules.Rule{
			{Match: []string{"*linear.app/*"}, Browser: "Google Chrome", Profile: "Work"},
		},
	})
	t.Cleanup(func() { SetCachedRules(rules.RulesFile{}) })

	opener := &OpenerInfo{Name: "Slack", BundleID: "com.tinyspeck.slackmacgap", Path: "/Applications/Slack.app"}

	// Warm up wildcard RegExp cache
	if _, err := ResolveURL(vm, "https://unmatched.example.org/warm", opener, false); err != nil {
		t.Fatal(err)
	}

	const iterations = 100
	start := time.Now()
	for i := 0; i < iterations; i++ {
		if _, err := ResolveURL(vm, "https://unmatched.example.org/path?x=1", opener, false); err != nil {
			t.Fatal(err)
		}
	}
	perOp := time.Since(start) / iterations
	const budget = 3 * time.Millisecond
	if perOp > budget {
		t.Errorf("50-handler ResolveURL avg = %v/op, exceeded strict budget %v/op", perOp, budget)
	}
}
