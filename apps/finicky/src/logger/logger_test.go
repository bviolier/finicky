package logger

import (
	"bytes"
	"log/slog"
	"sync"
	"testing"
)

func TestBoundedBuffer_CapsMemoryAndKeepsLatest(t *testing.T) {
	b := &boundedBuffer{max: 1024}
	chunk := bytes.Repeat([]byte("A"), 200)
	for i := 0; i < 20; i++ {
		if _, err := b.Write(chunk); err != nil {
			t.Fatal(err)
		}
	}
	sentinel := []byte("LATEST_ENTRY")
	_, _ = b.Write(sentinel)

	drained := b.Drain()
	if len(drained) > 1024 {
		t.Fatalf("buffer exceeded cap: got %d bytes, max 1024", len(drained))
	}
	if !bytes.HasSuffix(drained, sentinel) {
		t.Errorf("expected latest write %q at tail of bounded buffer", sentinel)
	}
	if after := b.Drain(); len(after) != 0 {
		t.Errorf("expected empty buffer after Drain, got %d bytes", len(after))
	}
}

func TestLogger_ConcurrentWritesRaceFree(t *testing.T) {
	Setup()
	t.Cleanup(func() {
		_ = SetupFile(false)
	})

	var wg sync.WaitGroup
	for g := 0; g < 16; g++ {
		wg.Add(1)
		go func(id int) {
			defer wg.Done()
			for i := 0; i < 100; i++ {
				slog.Debug("concurrent log line", "worker", id, "iter", i)
			}
		}(g)
	}
	wg.Wait()
}
