package browser

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"
)

const (
	// Chromium ProcessSingleton wire protocol constants (chrome/browser/process_singleton_posix.cc).
	// Payload format: "START\0<cwd>\0<argv[0]>\0<argv[1]>\0...\0<argv[n]>"
	chromiumStartToken     = "START"
	chromiumACKToken       = "ACK"
	chromiumShutdownToken  = "SHUTDOWN"
	chromiumMaxMessageSize = 32 * 1024
	// macOS sockaddr_un.sun_path limit in Go's stdlib net package.
	maxUnixSocketPathLen = 103
)

var (
	errSingletonNotRunning = errors.New("chromium singleton socket not active")
	errSingletonShuttingDown = errors.New("chromium process is shutting down")
)

// formatChromiumSingletonMessage encodes a Chromium ProcessSingleton payload.
func formatChromiumSingletonMessage(cwd string, argv0 string, args []string) ([]byte, error) {
	if cwd == "" {
		cwd = "/"
	}
	var buf bytes.Buffer
	buf.WriteString(chromiumStartToken)
	buf.WriteByte(0)
	buf.WriteString(cwd)
	buf.WriteByte(0)
	buf.WriteString(argv0)
	for _, arg := range args {
		buf.WriteByte(0)
		buf.WriteString(arg)
	}
	if buf.Len() > chromiumMaxMessageSize {
		return nil, fmt.Errorf("singleton message exceeds max length (%d > %d)", buf.Len(), chromiumMaxMessageSize)
	}
	return buf.Bytes(), nil
}

// resolveSingletonSocketPath resolves the Chromium SingletonSocket path in userDataDir.
// On macOS, SingletonSocket is usually a symlink pointing to a socket in $TMPDIR.
func resolveSingletonSocketPath(userDataDir string) (string, error) {
	linkPath := filepath.Join(userDataDir, "SingletonSocket")
	target, err := os.Readlink(linkPath)
	if err == nil {
		if !filepath.IsAbs(target) {
			target = filepath.Join(userDataDir, target)
		}
		return target, nil
	}
	// If it's a direct Unix socket rather than a symlink, accept it.
	fi, statErr := os.Lstat(linkPath)
	if statErr != nil {
		return "", fmt.Errorf("%w: %v", errSingletonNotRunning, statErr)
	}
	if fi.Mode()&os.ModeSocket != 0 {
		return linkPath, nil
	}
	return "", fmt.Errorf("%w: %s is not a socket or symlink", errSingletonNotRunning, linkPath)
}

// findTmpSingletonSockets looks for Chromium's SingletonSocket in $TMPDIR
// (e.g. $TMPDIR/com.google.Chrome.*/SingletonSocket), sorted newest first.
// This acts as a fallback if ~/Library/Application Support/<browser>/SingletonSocket
// is blocked by macOS App Data Protection (TCC).
func findTmpSingletonSockets(bundleID string) []string {
	if bundleID == "" {
		return nil
	}
	tmpDir := os.TempDir()
	pattern := filepath.Join(tmpDir, bundleID+".*", "SingletonSocket")
	matches, err := filepath.Glob(pattern)
	if err != nil || len(matches) == 0 {
		return nil
	}
	type candidate struct {
		path    string
		modTime time.Time
	}
	candidates := make([]candidate, 0, len(matches))
	for _, m := range matches {
		if fi, err := os.Lstat(m); err == nil && fi.Mode()&os.ModeSocket != 0 {
			candidates = append(candidates, candidate{path: m, modTime: fi.ModTime()})
		}
	}
	sort.Slice(candidates, func(i, j int) bool {
		return candidates[i].modTime.After(candidates[j].modTime)
	})
	paths := make([]string, len(candidates))
	for i, c := range candidates {
		paths[i] = c.path
	}
	return paths
}

// sendToChromiumSingleton sends command-line arguments directly to an already-running
// Chromium browser via its ProcessSingleton Unix domain socket, avoiding spawning a
// second browser process (and duplicate Dock icon) via `open -n`.
func sendToChromiumSingleton(userDataDir string, bundleID string, argv0 string, args []string, timeout time.Duration) error {
	var socketPaths []string
	if p, err := resolveSingletonSocketPath(userDataDir); err == nil {
		socketPaths = append(socketPaths, p)
	} else {
		socketPaths = findTmpSingletonSockets(bundleID)
		if len(socketPaths) == 0 {
			return err
		}
	}

	cwd, err := os.Getwd()
	if err != nil || cwd == "" {
		cwd = "/"
	}
	payload, err := formatChromiumSingletonMessage(cwd, argv0, args)
	if err != nil {
		return err
	}

	var lastErr error
	for _, socketPath := range socketPaths {
		if err := sendPayloadToUnixSocket(socketPath, payload, timeout); err == nil {
			return nil
		} else {
			lastErr = err
		}
	}
	if lastErr != nil {
		return lastErr
	}
	return errSingletonNotRunning
}

func sendPayloadToUnixSocket(socketPath string, payload []byte, timeout time.Duration) error {
	if len(socketPath) > maxUnixSocketPathLen {
		return fmt.Errorf("singleton socket path too long (%d bytes)", len(socketPath))
	}

	dialTimeout := 250 * time.Millisecond
	if timeout > 0 && timeout < dialTimeout {
		dialTimeout = timeout
	}

	conn, err := net.DialTimeout("unix", socketPath, dialTimeout)
	if err != nil {
		return fmt.Errorf("%w: %v", errSingletonNotRunning, err)
	}
	defer conn.Close()

	unixConn, ok := conn.(*net.UnixConn)
	if !ok {
		return errors.New("unexpected connection type for unix socket")
	}

	deadline := time.Now().Add(timeout)
	if err := unixConn.SetDeadline(deadline); err != nil {
		return err
	}

	if _, err := unixConn.Write(payload); err != nil {
		return fmt.Errorf("failed writing to singleton socket: %w", err)
	}
	// Signal end-of-message to Chromium's SocketReader (matches shutdown(fd, SHUT_WR)).
	if err := unixConn.CloseWrite(); err != nil {
		return fmt.Errorf("failed half-closing singleton socket: %w", err)
	}

	resp := make([]byte, 32)
	n, err := unixConn.Read(resp)
	if err != nil && !errors.Is(err, io.EOF) {
		return fmt.Errorf("failed reading singleton ACK: %w", err)
	}

	token := string(resp[:n])
	switch token {
	case chromiumACKToken:
		return nil
	case chromiumShutdownToken:
		return errSingletonShuttingDown
	default:
		return fmt.Errorf("unexpected singleton response: %q", token)
	}
}

func hasCustomUserDataDir(args []string) bool {
	for _, arg := range args {
		if arg == "--user-data-dir" || strings.HasPrefix(arg, "--user-data-dir=") {
			return true
		}
	}
	return false
}
