package shorturl

import (
	"embed"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"strings"
	"time"
)

//go:embed shortener_domains.json
var shortenerDomainsFS embed.FS

// Default URL shortener domains loaded from embedded JSON.
var shortenerDomains []string

// sharedTransport reuses TCP/TLS connections and DNS across short-URL lookups.
var sharedTransport = &http.Transport{
	MaxIdleConns:        16,
	MaxIdleConnsPerHost: 4,
	IdleConnTimeout:     60 * time.Second,
}

const requestTimeout = 750 * time.Millisecond

func init() {
	data, err := shortenerDomainsFS.ReadFile("shortener_domains.json")
	if err != nil {
		slog.Error("Failed to read shortener domains file", "error", err)
		shortenerDomains = []string{}
		return
	}

	var domains []string
	if err := json.Unmarshal(data, &domains); err != nil {
		slog.Error("Failed to parse shortener domains JSON", "error", err)
		shortenerDomains = []string{}
		return
	}

	shortenerDomains = make([]string, 0, len(domains))
	for _, d := range domains {
		if norm := normalizeDomain(d); norm != "" {
			shortenerDomains = append(shortenerDomains, norm)
		}
	}
}

func normalizeDomain(d string) string {
	return strings.TrimPrefix(strings.ToLower(strings.TrimSpace(d)), ".")
}

// isDomainMatch returns true only when host equals domain or is a strict
// subdomain (e.g. "sub.t.co" matches "t.co", whereas "chat.co" does NOT).
func isDomainMatch(host string, domain string) bool {
	if host == "" || domain == "" {
		return false
	}
	if host == domain {
		return true
	}
	return len(host) > len(domain) &&
		strings.HasSuffix(host, domain) &&
		host[len(host)-len(domain)-1] == '.'
}

// unwrapLocalRedirector extracts the destination URL locally for known
// query-parameter link wrappers without touching the network.
func unwrapLocalRedirector(parsedURL *url.URL, host string) (string, bool) {
	if isDomainMatch(host, "safelinks.protection.outlook.com") {
		target := parsedURL.Query().Get("url")
		if target != "" {
			if targetURL, err := url.Parse(target); err == nil &&
				(targetURL.Scheme == "http" || targetURL.Scheme == "https") &&
				targetURL.Host != "" {
				return target, true
			}
		}
	}
	return "", false
}

// ResolveURL resolves a potentially shortened URL using the built-in list of
// shortener domains.
func ResolveURL(originalURL string) (string, error) {
	return ResolveURLWithDomains(originalURL, nil)
}

// ResolveURLWithDomains resolves a potentially shortened URL to its final
// destination so matchers can match the expanded URL.
//
// If domains is nil, the built-in shortener_domains.json list is used.
// If domains is non-nil and empty (e.g. options.urlShorteners: []), short URL
// resolution is skipped completely.
func ResolveURLWithDomains(originalURL string, domains []string) (string, error) {
	return resolveURLWithTransport(originalURL, domains, sharedTransport, requestTimeout)
}

func resolveURLWithTransport(originalURL string, domains []string, transport http.RoundTripper, timeout time.Duration) (string, error) {
	parsedURL, err := url.Parse(originalURL)
	if err != nil {
		return originalURL, fmt.Errorf("failed to parse URL: %v", err)
	}

	host := strings.ToLower(parsedURL.Hostname())
	if host == "" {
		return originalURL, nil
	}

	activeDomains := shortenerDomains
	if domains != nil {
		if len(domains) == 0 {
			return originalURL, nil
		}
		activeDomains = domains
	}

	isShortURL := false
	for _, domain := range activeDomains {
		if isDomainMatch(host, normalizeDomain(domain)) {
			isShortURL = true
			break
		}
	}
	if !isShortURL {
		return originalURL, nil
	}

	// Fast zero-network unwrap for known query-param redirectors (e.g. Outlook SafeLinks).
	if unwrapped, ok := unwrapLocalRedirector(parsedURL, host); ok {
		slog.Debug("Unwrapped redirector URL locally", "host", host, "url", unwrapped)
		return unwrapped, nil
	}

	slog.Debug("URL host looks like a short URL", "host", host)

	var lastURL string
	getReturnURL := func() string {
		if lastURL != "" && lastURL != originalURL {
			slog.Debug("Falling back to last known URL from redirects", "url", lastURL)
			return lastURL
		}
		return originalURL
	}

	client := &http.Client{
		Transport: transport,
		Timeout:   timeout,
		CheckRedirect: func(req *http.Request, via []*http.Request) error {
			lastURL = req.URL.String()
			slog.Debug("Redirected to", "url", lastURL)
			if len(via) >= 3 {
				return fmt.Errorf("stopped after 3 redirects")
			}
			return nil
		},
	}

	// Make a HEAD request first to follow redirects without downloading body content.
	req, err := http.NewRequest(http.MethodHead, originalURL, nil)
	if err != nil {
		return originalURL, fmt.Errorf("failed to create request: %v", err)
	}
	req.Header.Set("User-Agent", "Finicky/4.0")

	resp, err := client.Do(req)
	if resp != nil && resp.Body != nil {
		io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))
		resp.Body.Close()
	}

	if err == nil && resp != nil {
		if resp.StatusCode >= 200 && resp.StatusCode < 300 {
			finalURL := resp.Request.URL.String()
			slog.Debug("Resolved short URL via HEAD", "url", finalURL)
			return finalURL, nil
		}
		// If HEAD already followed at least one redirect (e.g. landed on an auth wall 401/403),
		// use that destination without burning another network round-trip.
		if lastURL != "" && lastURL != originalURL {
			slog.Debug("Using redirected URL from non-2xx HEAD response", "status", resp.StatusCode, "url", lastURL)
			return lastURL, nil
		}
		// Only fall back to GET when the server explicitly rejects HEAD.
		if resp.StatusCode != http.StatusMethodNotAllowed && resp.StatusCode != http.StatusNotImplemented {
			return originalURL, nil
		}
	} else {
		// On error (e.g. timeout or 3-redirect cap), return any redirect target we already saw;
		// do NOT issue a second full GET request after a timeout.
		if lastURL != "" && lastURL != originalURL {
			return lastURL, nil
		}
		return originalURL, fmt.Errorf("failed to make HEAD request: %v", err)
	}

	// Server returned 405/501 to HEAD without redirecting — retry once with GET.
	req, err = http.NewRequest(http.MethodGet, originalURL, nil)
	if err != nil {
		return getReturnURL(), fmt.Errorf("failed to create GET request: %v", err)
	}
	req.Header.Set("User-Agent", "Finicky/4.0")

	resp, err = client.Do(req)
	if resp != nil && resp.Body != nil {
		io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))
		resp.Body.Close()
	}

	if err != nil {
		if lastURL != "" && lastURL != originalURL {
			return lastURL, nil
		}
		return originalURL, fmt.Errorf("failed to make GET request: %v", err)
	}

	if resp != nil && resp.StatusCode >= 200 && resp.StatusCode < 300 {
		finalURL := resp.Request.URL.String()
		slog.Debug("Resolved short URL via GET", "url", finalURL)
		return finalURL, nil
	}

	return getReturnURL(), nil
}
