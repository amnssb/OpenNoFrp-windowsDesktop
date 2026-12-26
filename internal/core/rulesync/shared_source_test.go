//go:build windows

package rulesync

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"net"
	"net/netip"
	"sync"
	"testing"

	"opennofrp-windowsdesktop/internal/core/windowssource"
)

func TestSharedSourceLifecycleAndOwnership(t *testing.T) {
	shared := NewSharedSource()
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))

	r1 := NewWithSource(logger, t.TempDir(), shared)
	r2 := NewWithSource(logger, t.TempDir(), shared)

	if r1.source != r2.source || r1.source != &shared.inner {
		t.Fatalf("expected r1 and r2 to share the exact same platformSource pointer")
	}
	if r1.ownsSource || r2.ownsSource {
		t.Fatalf("expected ownsSource=false for NewWithSource, got r1=%v r2=%v", r1.ownsSource, r2.ownsSource)
	}

	fake := newFakeWindowsDialer(func(ctx context.Context, _, target netip.AddrPort) (net.Conn, error) {
		var d net.Dialer
		return d.DialContext(ctx, "tcp4", target.String())
	})
	shared.inner.isElevatedFn = func() bool { return true }
	shared.inner.newDialerFn = func(string, *slog.Logger) (windowsSourceDialer, error) {
		return fake, nil
	}

	d1, err := r1.source.get(r1.StateDir, r1.Logger)
	if err != nil {
		t.Fatalf("r1.source.get: %v", err)
	}
	d2, err := r2.source.get(r2.StateDir, r2.Logger)
	if err != nil {
		t.Fatalf("r2.source.get: %v", err)
	}
	if d1 != d2 {
		t.Fatalf("expected r1 and r2 to share the same dialer instance")
	}

	// Closing r1 must NOT close the shared source or its dialer.
	if err := r1.Close(); err != nil {
		t.Fatalf("r1.Close: %v", err)
	}
	if fake.closed.Load() != 0 {
		t.Fatalf("dialer closed after r1.Close() = %d, want 0", fake.closed.Load())
	}
	if active, name, ip := r2.WintunInfo(); !active || name != "OpenNoFrp-Src-fake" || ip != windowssource.DefaultAdapterIP {
		t.Fatalf("r2.WintunInfo() after r1.Close() = (%v, %q, %q), want active", active, name, ip)
	}
	if active, _, _ := shared.WintunInfo(); !active {
		t.Fatal("shared.WintunInfo() expected active after r1.Close()")
	}
	if _, err := r2.source.get(r2.StateDir, r2.Logger); err != nil {
		t.Fatalf("r2.source.get after r1.Close(): %v", err)
	}

	// Closing shared cleanly closes the underlying dialer exactly once.
	var wg sync.WaitGroup
	for range 4 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if err := shared.Close(); err != nil {
				t.Errorf("shared.Close: %v", err)
			}
		}()
	}
	wg.Wait()

	if fake.closed.Load() != 1 {
		t.Fatalf("fake dialer Close calls = %d, want 1", fake.closed.Load())
	}
	if active, _, _ := shared.WintunInfo(); active {
		t.Fatal("expected shared.WintunInfo() inactive after shared.Close()")
	}
	if active, _, _ := r2.WintunInfo(); active {
		t.Fatal("expected r2.WintunInfo() inactive after shared.Close()")
	}
	if _, err := r2.source.get(r2.StateDir, r2.Logger); !errors.Is(err, net.ErrClosed) {
		t.Fatalf("r2.source.get after shared.Close() = %v, want net.ErrClosed", err)
	}
}

func TestNewWithSourceNilFallsBackToOwned(t *testing.T) {
	r := NewWithSource(slog.New(slog.NewTextHandler(io.Discard, nil)), t.TempDir(), nil)
	if !r.ownsSource || r.source == nil {
		t.Fatalf("expected NewWithSource(..., nil) to create owned source, got ownsSource=%v source=%v", r.ownsSource, r.source)
	}
	if err := r.Close(); err != nil {
		t.Fatalf("r.Close: %v", err)
	}
}
