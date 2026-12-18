package logger

import (
	"bytes"
	"finicky/util"
	"finicky/window"
	"fmt"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"sync"
	"time"
)

const maxMemLogBytes = 256 * 1024

// boundedBuffer is a thread-safe, size-capped buffer used only to hold early
// startup logs until SetupFile runs.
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

func (b *boundedBuffer) Drain() []byte {
	b.mu.Lock()
	defer b.mu.Unlock()
	out := make([]byte, b.buf.Len())
	copy(out, b.buf.Bytes())
	b.buf.Reset()
	return out
}

var (
	loggerMu sync.Mutex
	memLog   *boundedBuffer
	file     *os.File
)

// windowWriter implements io.Writer to send logs to the window
type windowWriter struct{}

func (w *windowWriter) Write(p []byte) (n int, err error) {
	payload := p
	if len(payload) > 0 && payload[len(payload)-1] == '\n' {
		payload = payload[:len(payload)-1]
	}
	window.BroadcastSSERaw("log", payload)
	return len(p), nil
}

// createHandler creates a slog handler with the given writer
func createHandler(writer io.Writer) slog.Handler {
	return slog.NewJSONHandler(writer, &slog.HandlerOptions{
		Level:     slog.LevelDebug,
		AddSource: false,
		ReplaceAttr: func(groups []string, a slog.Attr) slog.Attr {
			// Format time as RFC 3339 with microseconds so JS Date can parse it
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

// Setup initializes the logger with basic configuration
func Setup() {
	loggerMu.Lock()
	memLog = &boundedBuffer{max: maxMemLogBytes}
	multiWriter := io.MultiWriter(memLog, os.Stdout, &windowWriter{})
	loggerMu.Unlock()

	slog.SetDefault(slog.New(createHandler(multiWriter)))
}

// SetupFile configures file logging if enabled and releases the temporary
// in-memory startup buffer so long-running processes do not leak memory.
func SetupFile(shouldLog bool) error {
	slog.Debug("Setting up file logging", "shouldLog", shouldLog)
	if shouldLog {
		slog.Warn("Logging requests to disk. Logs may include sensitive information. Disable this by setting logRequests: false.")
	}

	loggerMu.Lock()
	defer loggerMu.Unlock()

	if !shouldLog {
		if file != nil {
			file.Close()
			file = nil
		}
		memLog = nil
		multiWriter := io.MultiWriter(os.Stdout, &windowWriter{})
		slog.SetDefault(slog.New(createHandler(multiWriter)))
		return nil
	}

	homeDir, err := util.UserHomeDir()
	if err != nil {
		return fmt.Errorf("failed to get user home directory: %w", err)
	}

	logDir := filepath.Join(homeDir, "Library", "Logs", "Finicky")
	if err := os.MkdirAll(logDir, 0755); err != nil {
		return fmt.Errorf("failed to create log directory: %v", err)
	}

	currentTime := time.Now().Format("2006-01-02_15-04-05.000")
	logFile := filepath.Join(logDir, fmt.Sprintf("Finicky_%s.log", currentTime))

	newFile, err := os.OpenFile(logFile, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0644)
	if err != nil {
		return fmt.Errorf("failed to open log file: %v", err)
	}

	if file != nil {
		file.Close()
	}
	file = newFile

	if memLog != nil {
		buffered := memLog.Drain()
		memLog = nil
		if len(buffered) > 0 {
			if _, err := file.Write(buffered); err != nil {
				return fmt.Errorf("failed to write buffered logs: %v", err)
			}
		}
	}

	multiWriter := io.MultiWriter(file, os.Stdout, &windowWriter{})
	slog.SetDefault(slog.New(createHandler(multiWriter)))
	slog.Info("Log file created", "path", logFile)
	return nil
}

// Close properly closes the logger and any open file handles
func Close() {
	slog.Info("Application closed!")
	loggerMu.Lock()
	defer loggerMu.Unlock()
	if file != nil {
		file.Close()
		file = nil
	}
}
