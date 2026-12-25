package logutil

import (
	"bytes"
	"fmt"
	"log/slog"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestRingBufferWrapSnapshotClearAndDefaultCapacity(t *testing.T) {
	def := NewRingBuffer(0)
	if def.cap != DefaultRingCapacity {
		t.Fatalf("default cap = %d, want %d", def.cap, DefaultRingCapacity)
	}

	rb := NewRingBuffer(3)
	if snap := rb.Snapshot(0); len(snap) != 0 {
		t.Fatalf("empty snapshot len = %d, want 0", len(snap))
	}

	for i := 1; i <= 5; i++ {
		rec := rb.Add("INFO", "core", fmt.Sprintf("msg-%d", i))
		if rec.Seq != uint64(i) {
			t.Fatalf("Add #%d seq = %d, want %d", i, rec.Seq, i)
		}
		if rec.Timestamp == "" {
			t.Fatalf("Add #%d missing timestamp", i)
		}
	}

	all := rb.Snapshot(0)
	if len(all) != 3 {
		t.Fatalf("Snapshot(0) len = %d, want 3", len(all))
	}
	for i, wantSeq := range []uint64{3, 4, 5} {
		if all[i].Seq != wantSeq || all[i].Message != fmt.Sprintf("msg-%d", wantSeq) {
			t.Fatalf("all[%d] = %+v, want seq=%d", i, all[i], wantSeq)
		}
	}

	last2 := rb.Snapshot(2)
	if len(last2) != 2 || last2[0].Seq != 4 || last2[1].Seq != 5 {
		t.Fatalf("Snapshot(2) = %+v, want seq 4,5", last2)
	}

	over := rb.Snapshot(99)
	if len(over) != 3 || over[0].Seq != 3 {
		t.Fatalf("Snapshot(99) = %+v, want 3 entries starting at seq 3", over)
	}

	rb.Clear()
	if snap := rb.Snapshot(0); len(snap) != 0 {
		t.Fatalf("after Clear Snapshot len = %d, want 0", len(snap))
	}
	next := rb.Add("WARN", "core", "after-clear")
	if next.Seq != 6 {
		t.Fatalf("seq after Clear = %d, want 6", next.Seq)
	}
}

func TestRingBufferSubscribeAndConcurrency(t *testing.T) {
	rb := NewRingBuffer(64)
	ch1, unsub1 := rb.Subscribe()
	ch2, unsub2 := rb.Subscribe()

	// Slow subscriber that never drains must not deadlock Add.
	_, unsubSlow := rb.Subscribe()
	defer unsubSlow()

	rec := rb.Add("INFO", "controlconn", "hello")
	for idx, ch := range []<-chan LogRecord{ch1, ch2} {
		select {
		case got := <-ch:
			if got.Seq != rec.Seq || got.Message != "hello" || got.Module != "controlconn" {
				t.Fatalf("sub %d got %+v, want %+v", idx, got, rec)
			}
		case <-time.After(time.Second):
			t.Fatalf("sub %d timed out waiting for record", idx)
		}
	}

	unsub1()
	unsub1() // idempotent
	if _, ok := <-ch1; ok {
		t.Fatal("expected unsubscribed channel to be closed")
	}

	var wg sync.WaitGroup
	for g := range 4 {
		wg.Add(1)
		go func(id int) {
			defer wg.Done()
			for i := range 100 {
				rb.Add("DEBUG", "worker", fmt.Sprintf("w=%d i=%d", id, i))
				if i%10 == 0 {
					_ = rb.Snapshot(10)
				}
			}
		}(g)
	}
	wg.Wait()
	unsub2()
}

func TestNewRingHandlerMirrorsToNextAndRing(t *testing.T) {
	var buf bytes.Buffer
	next := slog.NewTextHandler(&buf, &slog.HandlerOptions{Level: slog.LevelInfo})
	ring := NewRingBuffer(32)

	logger := slog.New(NewRingHandler(ring, "rulesync", next)).With("client", "c-1").WithGroup("net")
	logger.Debug("hidden-debug")
	logger.Info("tunnel started", "port", 8080, "note", "ok ready")
	logger.Error("dial failed", "target", "127.0.0.1:80")

	text := buf.String()
	if strings.Contains(text, "hidden-debug") {
		t.Fatalf("expected debug log filtered out by next handler: %s", text)
	}
	if !strings.Contains(text, "tunnel started") || !strings.Contains(text, "dial failed") {
		t.Fatalf("expected next handler to receive logs: %s", text)
	}

	recs := ring.Snapshot(0)
	if len(recs) != 2 {
		t.Fatalf("ring count = %d, want 2: %+v", len(recs), recs)
	}
	if recs[0].Level != "INFO" || recs[0].Module != "rulesync" {
		t.Fatalf("recs[0] metadata = %+v", recs[0])
	}
	if !strings.Contains(recs[0].Message, "tunnel started") ||
		!strings.Contains(recs[0].Message, "client=c-1") ||
		!strings.Contains(recs[0].Message, "net.port=8080") {
		t.Fatalf("recs[0].Message = %q", recs[0].Message)
	}
	if recs[1].Level != "ERROR" || !strings.Contains(recs[1].Message, "net.target=127.0.0.1:80") {
		t.Fatalf("recs[1] = %+v", recs[1])
	}

	// Ring-only handler (next == nil) should still capture all levels.
	ringOnly := NewRingBuffer(16)
	onlyLogger := slog.New(NewRingHandler(ringOnly, "vpnclient", nil))
	onlyLogger.Debug("raw-debug", "k", "v")
	onlyRecs := ringOnly.Snapshot(0)
	if len(onlyRecs) != 1 || onlyRecs[0].Module != "vpnclient" || onlyRecs[0].Level != "DEBUG" {
		t.Fatalf("ringOnly recs = %+v", onlyRecs)
	}
}

func TestRedactSensitive(t *testing.T) {
	input := strings.Join([]string{
		`vpn token: onfr_vpn_AbCdEf0123456789_-xyz`,
		`reg token: onfr_RegToken_987654-abc`,
		`client_secret = "super-secret-value-123"`,
		`client_secret="compact-secret"`,
		`token = "onfr_embedded_token_42"`,
		`token="plain-token-value"`,
		`safe_field = "keep-me" addr=10.204.0.2:8080`,
	}, "\n")

	got := RedactSensitive(input)

	forbidden := []string{
		"AbCdEf0123456789_-xyz",
		"RegToken_987654-abc",
		"super-secret-value-123",
		"compact-secret",
		"onfr_embedded_token_42",
		"plain-token-value",
	}
	for _, secret := range forbidden {
		if strings.Contains(got, secret) {
			t.Errorf("RedactSensitive leaked %q in:\n%s", secret, got)
		}
	}

	required := []string{
		"vpn token: onfr_vpn_***",
		"reg token: onfr_***",
		`client_secret = "***"`,
		`client_secret="***"`,
		`token = "***"`,
		`token="***"`,
		`safe_field = "keep-me" addr=10.204.0.2:8080`,
	}
	for _, want := range required {
		if !strings.Contains(got, want) {
			t.Errorf("RedactSensitive missing %q in:\n%s", want, got)
		}
	}
}
