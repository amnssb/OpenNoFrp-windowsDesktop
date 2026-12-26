package platform

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

func TestDefaultIPCAddress(t *testing.T) {
	addr := DefaultIPCAddress("")
	if !strings.Contains(addr, DefaultIPCName) {
		t.Fatalf("DefaultIPCAddress(\"\") = %q, expected to contain %q", addr, DefaultIPCName)
	}
	if runtime.GOOS == "windows" {
		if addr != `\\.\pipe\`+DefaultIPCName {
			t.Fatalf("Windows pipe path = %q", addr)
		}
	} else {
		if !strings.HasSuffix(addr, DefaultIPCName+".sock") {
			t.Fatalf("Unix socket path = %q", addr)
		}
	}
}

func TestLocalIPC_HTTPAndSSE(t *testing.T) {
	var ipcAddr string
	if runtime.GOOS == "windows" {
		ipcAddr = fmt.Sprintf(`\\.\pipe\opennofrp-test-%d`, time.Now().UnixNano())
	} else {
		ipcAddr = filepath.Join(t.TempDir(), "ipc-test.sock")
	}

	ln, err := ListenLocalIPC(ipcAddr)
	if err != nil {
		t.Fatalf("ListenLocalIPC(%q) error: %v", ipcAddr, err)
	}

	if runtime.GOOS != "windows" {
		info, statErr := os.Stat(ipcAddr)
		if statErr != nil {
			t.Fatalf("stat socket: %v", statErr)
		}
		if perm := info.Mode().Perm(); perm != 0o600 {
			t.Fatalf("socket mode = %o, want 0600", perm)
		}
	}

	mux := http.NewServeMux()
	mux.HandleFunc("/api/health", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet {
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]string{
			"status": "ok",
			"host":   r.Host,
		})
	})

	mux.HandleFunc("/api/echo", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}
		body, readErr := io.ReadAll(r.Body)
		if readErr != nil {
			http.Error(w, readErr.Error(), http.StatusBadRequest)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write(body)
	})

	mux.HandleFunc("/api/events", func(w http.ResponseWriter, r *http.Request) {
		flusher, ok := w.(http.Flusher)
		if !ok {
			http.Error(w, "streaming unsupported", http.StatusInternalServerError)
			return
		}
		w.Header().Set("Content-Type", "text/event-stream")
		w.Header().Set("Cache-Control", "no-cache")
		w.WriteHeader(http.StatusOK)
		for i := 1; i <= 3; i++ {
			_, _ = fmt.Fprintf(w, "event: tick\ndata: seq-%d\n\n", i)
			flusher.Flush()
		}
		<-r.Context().Done()
	})

	srv := &http.Server{Handler: mux}
	serveErrCh := make(chan error, 1)
	go func() {
		serveErrCh <- srv.Serve(ln)
	}()

	client := NewLocalHTTPClient(ipcAddr, 5*time.Second)

	// 1. GET request.
	resp, err := client.Get(LocalIPCBaseURL + "/api/health")
	if err != nil {
		t.Fatalf("GET /api/health error: %v", err)
	}
	var health map[string]string
	if err := json.NewDecoder(resp.Body).Decode(&health); err != nil {
		t.Fatalf("decode GET response: %v", err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusOK || health["status"] != "ok" || health["host"] != LocalIPCHost {
		t.Fatalf("unexpected GET response: status=%d body=%+v", resp.StatusCode, health)
	}

	// 2. POST request.
	payload := `{"action":"reload","profile":"default"}`
	postResp, err := client.Post(LocalIPCBaseURL+"/api/echo", "application/json", bytes.NewBufferString(payload))
	if err != nil {
		t.Fatalf("POST /api/echo error: %v", err)
	}
	gotBody, err := io.ReadAll(postResp.Body)
	_ = postResp.Body.Close()
	if err != nil {
		t.Fatalf("read POST body: %v", err)
	}
	if postResp.StatusCode != http.StatusOK || string(gotBody) != payload {
		t.Fatalf("unexpected POST response: status=%d body=%q", postResp.StatusCode, string(gotBody))
	}

	// 3. SSE streaming request via NewLocalStreamHTTPClient.
	streamClient := NewLocalStreamHTTPClient(ipcAddr)
	if streamClient.Timeout != 0 {
		t.Fatalf("streamClient.Timeout = %v, want 0", streamClient.Timeout)
	}

	sseCtx, cancelSSE := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancelSSE()
	sseReq, err := http.NewRequestWithContext(sseCtx, http.MethodGet, LocalIPCBaseURL+"/api/events", nil)
	if err != nil {
		t.Fatalf("create SSE request: %v", err)
	}
	sseResp, err := streamClient.Do(sseReq)
	if err != nil {
		t.Fatalf("GET /api/events error: %v", err)
	}
	if ct := sseResp.Header.Get("Content-Type"); !strings.HasPrefix(ct, "text/event-stream") {
		_ = sseResp.Body.Close()
		t.Fatalf("unexpected SSE content-type: %q", ct)
	}

	scanner := bufio.NewScanner(sseResp.Body)
	var dataLines []string
	for scanner.Scan() {
		line := scanner.Text()
		if strings.HasPrefix(line, "data: ") {
			dataLines = append(dataLines, strings.TrimPrefix(line, "data: "))
			if len(dataLines) == 3 {
				cancelSSE()
				break
			}
		}
	}
	_ = sseResp.Body.Close()

	wantEvents := []string{"seq-1", "seq-2", "seq-3"}
	if len(dataLines) != len(wantEvents) {
		t.Fatalf("SSE data lines = %v, want %v", dataLines, wantEvents)
	}
	for i := range wantEvents {
		if dataLines[i] != wantEvents[i] {
			t.Fatalf("SSE event[%d] = %q, want %q", i, dataLines[i], wantEvents[i])
		}
	}

	// 4. Clean shutdown.
	shutdownCtx, cancelShutdown := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancelShutdown()
	if err := srv.Shutdown(shutdownCtx); err != nil {
		t.Fatalf("srv.Shutdown error: %v", err)
	}
	if serveErr := <-serveErrCh; serveErr != nil && serveErr != http.ErrServerClosed {
		t.Fatalf("srv.Serve error: %v", serveErr)
	}

	// 5. Verify stale socket recovery on Unix (and non-socket protection).
	if runtime.GOOS != "windows" {
		nonSocket := filepath.Join(t.TempDir(), "regular.txt")
		if err := os.WriteFile(nonSocket, []byte("keep"), 0o600); err != nil {
			t.Fatalf("write regular file: %v", err)
		}
		if _, err := ListenLocalIPC(nonSocket); err == nil {
			t.Fatalf("ListenLocalIPC overwrote regular file")
		}
	}
}

func TestLocalIPCSecurityDescriptorAndPeerProcessInfo(t *testing.T) {
	if want := "D:P(A;;GA;;;SY)(A;;GA;;;BA)(A;;GRGW;;;IU)"; LocalIPCSecurityDescriptor != want {
		t.Fatalf("LocalIPCSecurityDescriptor = %q, want %q", LocalIPCSecurityDescriptor, want)
	}
	if runtime.GOOS != "windows" {
		if _, _, err := PeerProcessInfo(nil); err != ErrUnsupportedPlatform {
			t.Fatalf("PeerProcessInfo(nil) on non-windows = %v, want ErrUnsupportedPlatform", err)
		}
		return
	}

	ipcAddr := fmt.Sprintf(`\\.\pipe\opennofrp-peer-test-%d`, time.Now().UnixNano())
	ln, err := ListenLocalIPC(ipcAddr)
	if err != nil {
		t.Fatalf("ListenLocalIPC(%q) error: %v", ipcAddr, err)
	}
	defer ln.Close()

	type peerResult struct {
		pid     uint32
		exePath string
		err     error
	}
	resCh := make(chan peerResult, 1)
	go func() {
		conn, acceptErr := ln.Accept()
		if acceptErr != nil {
			resCh <- peerResult{err: acceptErr}
			return
		}
		defer conn.Close()
		pid, exePath, peerErr := PeerProcessInfo(conn)
		resCh <- peerResult{pid: pid, exePath: exePath, err: peerErr}
	}()

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	clientConn, err := DialLocalIPC(ctx, ipcAddr)
	if err != nil {
		t.Fatalf("DialLocalIPC error: %v", err)
	}
	defer clientConn.Close()

	res := <-resCh
	if res.err != nil {
		t.Fatalf("PeerProcessInfo failed: %v", res.err)
	}
	if res.pid != uint32(os.Getpid()) {
		t.Fatalf("PeerProcessInfo pid = %d, want %d", res.pid, os.Getpid())
	}
	if res.exePath == "" {
		t.Fatal("PeerProcessInfo exePath is empty")
	}
}
