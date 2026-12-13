package sftpsession

import (
	"context"
	"errors"
	"os/exec"
	"strings"
	"sync"
	"testing"
	"time"

	"sshtui/internal/appconfig"
	"sshtui/internal/host"
	"sshtui/internal/openssh"
)

func TestTailBufferBoundsAndConcurrency(t *testing.T) {
	b := newTailBuffer(16)
	var wg sync.WaitGroup
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for j := 0; j < 20; j++ {
				_, _ = b.Write([]byte("0123456789"))
			}
		}()
	}
	wg.Wait()
	if got := len(b.String()); got > 16 {
		t.Fatalf("tailBuffer length = %d, want <= 16", got)
	}

	b2 := newTailBuffer(8)
	_, _ = b2.Write([]byte("abcd"))
	_, _ = b2.Write([]byte("efghij"))
	if got := b2.String(); got != "cdefghij" {
		t.Fatalf("tailBuffer = %q, want cdefghij", got)
	}
	_, _ = b2.Write([]byte("0123456789"))
	if got := b2.String(); got != "23456789" {
		t.Fatalf("tailBuffer oversize write = %q, want 23456789", got)
	}
}

func TestOpenReturnsErrNoMaster(t *testing.T) {
	cfg := appconfig.Defaults(t.TempDir())
	mgr, err := openssh.NewManager(cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer mgr.CloseAll()

	_, err = Open(context.Background(), mgr, host.Entry{Alias: "no-such-master"})
	if !errors.Is(err, openssh.ErrNoMaster) {
		t.Fatalf("err = %v, want ErrNoMaster", err)
	}
}

func TestOpenCommandHandshakeFailureCapturesStderr(t *testing.T) {
	cmd := exec.Command("sh", "-c", "echo 'subsystem denied' >&2; exit 1")
	_, err := openCommand(context.Background(), cmd, host.Entry{Alias: "test"})
	if err == nil {
		t.Fatal("expected handshake failure")
	}
	if !strings.Contains(err.Error(), "subsystem denied") {
		t.Fatalf("error missing stderr: %v", err)
	}
}

func TestOpenCommandCancelUnwindsCleanly(t *testing.T) {
	// Force a separate child to inherit stderr, even on shells that would
	// otherwise replace themselves with the last command.
	cmd := exec.Command("sh", "-c", "sleep 5 & wait")
	ctx, cancel := context.WithTimeout(context.Background(), 150*time.Millisecond)
	defer cancel()

	start := time.Now()
	_, err := openCommand(ctx, cmd, host.Entry{Alias: "hang"})
	elapsed := time.Since(start)
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("expected handshake cancellation, got %v", err)
	}
	if elapsed > 3*time.Second {
		t.Fatalf("cancel took too long: %v", elapsed)
	}
}
