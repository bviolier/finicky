# Finicky (Slim & Fast Edition)

> **Attribution:** This project is derived from **[Finicky](https://github.com/johnste/finicky)** created by **John Sterling** ([@johnste](https://github.com/johnste)), licensed under the [MIT License](LICENSE). Icon designed by [@uetchy](https://github.com/uetchy). All credit for the original Finicky concept, architecture, and configuration API belongs to John Sterling and the original Finicky contributors.

A stripped-down, high-performance macOS default-browser router that keeps full `~/.finicky.js` / `~/.finicky.ts` compatibility while removing the GUI/WebView/REST server/Babel/update-checker bloat and fixing the major sources of URL-opening latency.

---

## What Changed vs. Upstream Finicky

### Performance Improvements
- **Instant Chrome/Chromium profile switching (no second Dock icon):** Delivers profile-routed URLs directly over Chromium’s `ProcessSingleton` Unix socket (`SingletonSocket`, ~25 µs) instead of spawning a temporary second ~300 MB Chrome instance via `open -n` (which caused a bouncing second Chrome icon in the Dock and multi-second stalls). Automatically falls back to `open` when the browser isn’t running.
- **No Accessibility main-thread hangs:** Moves `opener.windowTitle` (`AXUIElement`) lookups off AppKit’s main thread, skips when Accessibility isn’t granted, and caps IPC at **50 ms** (down from macOS’s 6 s × 2 default).
- **Fixed short-URL resolver:** Strict dot-boundary domain matching (eliminating false positives on normal domains like `chat.co`, `cloud.to`, `flow.ly`), zero-network local unwrapping of Outlook SafeLinks (`safelinks.protection.outlook.com`), no double-timeout `GET` retry after timeouts or auth walls, shared `http.Transport`, and support for `options.urlShorteners: []`.
- **~60× faster JS rule evaluation:** Caches validated configs (`WeakSet`), compiled wildcard `RegExp`s, precompiled Goja API program, `openUrl` callable, and `url.href` across handler loops; extracts results directly from Goja without JSON round-trips.
- **Zero reverse-DNS stalls:** Replaces deprecated blocking `NSHost` calls in `finicky.getSystemInfo()` with `gethostname()` + cached `SCDynamicStoreCopyComputerName()`.
- **Concurrent URL handling & bounded logging:** Buffered channels + concurrent URL dispatch so one slow open never blocks the next; thread-safe 256 KB startup log buffer (no unbounded memory leak).

### Removed Noise
To keep the codebase small, auditable, and fast to build, the following were removed:
- React settings window (`packages/finicky-ui`), `WKWebView`, local HTTP/SSE REST API (`window/`), and visual JSON rules (`rules/`)
- Embedded `goja-babel` (~10 MB binary overhead)
- Upstream update checker (`version/`) and Apple notarization/release scripts
- Browser context-menu extension (`apps/browser-addon`)

What stays: the macOS menu bar icon (**Edit config** / **Open logs** / **Quit** + error badge), live file-watching reload of `~/.finicky.js` / `~/.finicky.ts`, and the full Finicky v4 JavaScript configuration API.

---

## Installation

**Prerequisites:** macOS 12+, Go 1.24+, Node 22+, and Xcode Command Line Tools (`xcode-select --install`).

```bash
# 1. If you were running upstream Finicky, quit it (and uninstall Homebrew cask so upgrades don't overwrite it)
pkill -x Finicky || true
brew uninstall --cask finicky 2>/dev/null || true

# 2. Clone, install dependencies, build, and install to /Applications/Finicky.app
git clone https://github.com/bviolier/finicky.git
cd finicky
./scripts/install.sh
./scripts/build.sh

# 3. Launch Finicky (sets itself as default browser on first launch)
open /Applications/Finicky.app
```

> **Note for Intel + Apple Silicon universal builds:** Run `BUILD_UNIVERSAL=1 ./scripts/build.sh` to produce `apps/finicky/build/Finicky.app` without overwriting `/Applications/Finicky.app`.

### Chrome Profile Permissions on macOS

If you route by **Chrome profile display names** (e.g. `profile: "Work"` or `profile: "Personal"`), Finicky reads `~/Library/Application Support/Google/Chrome/Local State` to resolve display names to folder names (`Default`, `Profile 1`, etc.). Because local builds are ad-hoc signed, macOS App Data Protection (TCC) may block access until you choose one of:

1. **Grant permission (keeps display names working):** Open **System Settings → Privacy & Security → Full Disk Access**, add `/Applications/Finicky.app`, and restart Finicky (`pkill -x Finicky && open /Applications/Finicky.app`).
2. **Use profile folder names directly (needs zero permissions):** Check **Profile Path** at `chrome://version` in each Chrome window (e.g. `"Default"`, `"Profile 1"`, `"Profile 6"`) and use that as `profile` in `~/.finicky.js`. Finicky skips `Local State` and delivers directly over Chrome’s `$TMPDIR` `SingletonSocket`.

*(If your config reads `opener.windowTitle`, enable Finicky under **System Settings → Privacy & Security → Accessibility**.)*

---

## Configuration

Create `~/.finicky.js` (or `~/.finicky.ts`, `~/.config/finicky/finicky.js`, or `~/.config/finicky/finicky.ts`):

```js
// ~/.finicky.js
const privateSites = /(^|\.)(x\.com|youtube\.com|youtu\.be|reddit\.com)$/;

export default {
  defaultBrowser: {
    name: "Google Chrome",
    profile: "Work",
  },
  options: {
    // Keep Finicky running in the background (default: true)
    keepRunning: true,
    // Hide the menu bar icon (default: false)
    hideIcon: false,
    // Write request logs to ~/Library/Logs/Finicky/ (default: false)
    logRequests: false,
    // Customize or disable short-URL expansion (omit for built-in list, [] to disable)
    // urlShorteners: [],
  },
  rewrite: [
    {
      match: "*example.com*",
      url: (url) => {
        url.searchParams.delete("utm_source");
        return url;
      },
    },
  ],
  handlers: [
    {
      match: (url) => privateSites.test(url.hostname),
      browser: {
        name: "Google Chrome",
        profile: "Personal",
      },
    },
    {
      match: (_url, { opener }) => opener?.windowTitle?.includes("Acme Corp"),
      browser: {
        name: "Google Chrome",
        profile: "Work",
      },
    },
    {
      match: "*.github.com/*",
      browser: "Firefox",
    },
  ],
};
```

### CLI Flags

```bash
/Applications/Finicky.app/Contents/MacOS/Finicky --config /path/to/finicky.js --dry-run
```

- `--config <path>`: Use a custom JS/TS config path.
- `--dry-run`: Evaluate rules and log the browser command without launching any browser.

---

## Testing & Benchmarks

Run the full Vitest suite, Go race-detector suite, strict latency-budget tests, and Go performance benchmarks:

```bash
./scripts/bench.sh
```

Or run Go tests only:

```bash
./scripts/test.sh
```

---

## Repository Layout

```text
apps/finicky/
  assets/          Info.plist and app/menu-bar icons
  src/
    main.go/.m     AppKit lifecycle, AppleEvent URL handler, menu bar, event loop
    browser/       Chromium SingletonSocket IPC, profile cache, open fallback, AppKit activation
    config/        esbuild bundler, persistent bundle cache, fsnotify watcher, Goja VM
    resolver/      URL resolution pipeline & latency budget tests
    shorturl/      Short-URL expander & local Outlook SafeLinks unwrapper
    util/          Modifier keys, fast system/power info, app-running & AX windowTitle helpers
    logger/        Structured JSON logger with bounded startup buffer
packages/
  config-api/      TypeScript configuration API, wildcard matcher, FinickyURL, type definitions
scripts/
  install.sh       Install Node & Go dependencies
  build.sh         Build & ad-hoc sign Finicky.app
  test.sh          Run Go tests
  bench.sh         Run Vitest, Go -race tests, latency budgets, and Go benchmarks
```

## License

[MIT](LICENSE) — Original work Copyright © John Sterling.
