package logger

import (
	"bytes"
	"finicky/util"
	"fmt"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"sync"
	"time"
)

const maxMemLogBytes = 256 * 1024

// boundedBuffer is a thread-safe, size-capped ring-like buffer that retains the
// most recent 256 KB of log lines for on-demand "Open Logs" snapshots without
// leaking memory or touching disk during normal operation.
type boundedBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
	max int
}

func (b *boundedBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if len(p) >= b.max {
		b.buf.Reset()
		b.buf.Write(p[len(p)-b.max:])
		return len(p), nil
	}
	if b.buf.Len()+len(p) > b.max {
		drop := b.buf.Len() + len(p) - b.max
		b.buf.Next(drop)
	}
	b.buf.Write(p)
	return len(p), nil
}

func (b *boundedBuffer) Snapshot() []byte {
	b.mu.Lock()
	defer b.mu.Unlock()
	out := make([]byte, b.buf.Len())
	copy(out, b.buf.Bytes())
	return out
}

func (b *boundedBuffer) Drain() []byte {
	b.mu.Lock()
	defer b.mu.Unlock()
	out := make([]byte, b.buf.Len())
	copy(out, b.buf.Bytes())
	b.buf.Reset()
	return out
}

var (
	loggerMu       sync.Mutex
	memLog         *boundedBuffer
	file           *os.File
	currentLogPath string
)

func createHandler(writer io.Writer) slog.Handler {
	return slog.NewJSONHandler(writer, &slog.HandlerOptions{
		Level:     slog.LevelDebug,
		AddSource: false,
		ReplaceAttr: func(groups []string, a slog.Attr) slog.Attr {
			if a.Key == slog.TimeKey {
				return slog.Attr{
					Key:   slog.TimeKey,
					Value: slog.StringValue(a.Value.Time().Format("2006-01-02T15:04:05.000000Z07:00")),
				}
			}
			return a
		},
	})
}

func getLogDir() (string, error) {
	homeDir, err := util.UserHomeDir()
	if err != nil {
		return "", fmt.Errorf("failed to get user home directory: %w", err)
	}
	logDir := filepath.Join(homeDir, "Library", "Logs", "Finicky")
	if err := os.MkdirAll(logDir, 0755); err != nil {
		return "", fmt.Errorf("failed to create log directory: %w", err)
	}
	return logDir, nil
}

// Setup initializes the logger with stdout + a bounded 256 KB in-memory buffer.
func Setup() {
	loggerMu.Lock()
	memLog = &boundedBuffer{max: maxMemLogBytes}
	multiWriter := io.MultiWriter(memLog, os.Stdout)
	loggerMu.Unlock()

	slog.SetDefault(slog.New(createHandler(multiWriter)))
}

// SetupFile configures optional persistent file logging.
func SetupFile(shouldLog bool) error {
	slog.Debug("Setting up file logging", "shouldLog", shouldLog)
	if shouldLog {
		slog.Warn("Logging requests to disk. Logs may include sensitive information. Disable this by setting logRequests: false.")
	}

	loggerMu.Lock()
	defer loggerMu.Unlock()

	if memLog == nil {
		memLog = &boundedBuffer{max: maxMemLogBytes}
	}

	if !shouldLog {
		if file != nil {
			file.Close()
			file = nil
			currentLogPath = ""
		}
		slog.SetDefault(slog.New(createHandler(io.MultiWriter(memLog, os.Stdout))))
		return nil
	}

	logDir, err := getLogDir()
	if err != nil {
		return err
	}

	currentTime := time.Now().Format("2006-01-02_15-04-05.000")
	logFile := filepath.Join(logDir, fmt.Sprintf("Finicky_%s.log", currentTime))

	newFile, err := os.OpenFile(logFile, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0600)
	if err != nil {
		return fmt.Errorf("failed to open log file: %v", err)
	}

	if file != nil {
		file.Close()
	}
	file = newFile
	currentLogPath = logFile

	if buffered := memLog.Snapshot(); len(buffered) > 0 {
		if _, err := file.Write(buffered); err != nil {
			return fmt.Errorf("failed to write buffered logs: %v", err)
		}
	}

	slog.SetDefault(slog.New(createHandler(io.MultiWriter(file, memLog, os.Stdout))))
	slog.Info("Log file created", "path", logFile)
	return nil
}

// GetLogFilePath returns the active log file path when logRequests is enabled,
// or writes a snapshot of recent in-memory logs to ~/Library/Logs/Finicky/Finicky_recent.log
// and returns that path so "Open Logs" always works on demand.
func GetLogFilePath() (string, error) {
	loggerMu.Lock()
	if file != nil && currentLogPath != "" {
		_ = file.Sync()
		p := currentLogPath
		loggerMu.Unlock()
		return p, nil
	}
	var snapshot []byte
	if memLog != nil {
		snapshot = memLog.Snapshot()
	}
	loggerMu.Unlock()

	logDir, err := getLogDir()
	if err != nil {
		return "", err
	}
	snapshotPath := filepath.Join(logDir, "Finicky_recent.log")
	if err := os.WriteFile(snapshotPath, snapshot, 0600); err != nil {
		return "", fmt.Errorf("failed to write log snapshot: %w", err)
	}
	return snapshotPath, nil
}

// Close properly closes any open log file handle.
func Close() {
	slog.Info("Application closed!")
	loggerMu.Lock()
	defer loggerMu.Unlock()
	if file != nil {
		file.Close()
		file = nil
		currentLogPath = ""
	}
}
