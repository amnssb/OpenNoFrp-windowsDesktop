package app

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestPanelAPIClient_CRUDAndReadOnlyProbe(t *testing.T) {
	readOnly := false
	var lastCreated map[string]any
	enabledState := true

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer onfr_testtoken123" {
			w.WriteHeader(http.StatusUnauthorized)
			_ = json.NewEncoder(w).Encode(map[string]any{"ok": false, "error": "invalid api token"})
			return
		}
		if readOnly && r.Method != http.MethodGet {
			w.WriteHeader(http.StatusForbidden)
			_ = json.NewEncoder(w).Encode(map[string]any{"ok": false, "error": "read-only api token"})
			return
		}
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/api/v1/clients":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"ok": true,
				"clients": []map[string]any{
					{"id": "cli-1", "name": "win-dev", "online": true, "version": "v0.2.4", "rule_count": 2},
				},
			})
		case r.Method == http.MethodPost && r.URL.Path == "/api/v1/rules/0/enable":
			w.WriteHeader(http.StatusNotFound)
			_ = json.NewEncoder(w).Encode(map[string]any{"ok": false, "error": "rule not found"})
		case r.Method == http.MethodGet && r.URL.Path == "/api/v1/clients/cli-1/rules":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"ok": true,
				"rules": []map[string]any{
					{"id": 10, "client_id": "cli-1", "name": "MC", "protocol": "tcp", "local_ip": "127.0.0.1", "local_port": 25565, "remote_port": 25565, "preserve_source_ip": true, "enabled": enabledState},
				},
			})
		case r.Method == http.MethodPost && r.URL.Path == "/api/v1/clients/cli-1/rules":
			_ = json.NewDecoder(r.Body).Decode(&lastCreated)
			w.WriteHeader(http.StatusCreated)
			_ = json.NewEncoder(w).Encode(map[string]any{
				"ok":   true,
				"rule": map[string]any{"id": 11, "client_id": "cli-1", "name": lastCreated["name"], "protocol": "http", "local_ip": "127.0.0.1", "local_port": 8080, "remote_port": 443, "enabled": true},
			})
		case r.Method == http.MethodPost && r.URL.Path == "/api/v1/rules/10/disable":
			enabledState = false
			_ = json.NewEncoder(w).Encode(map[string]any{"ok": true, "enabled": false})
		case r.Method == http.MethodGet && r.URL.Path == "/api/v1/stats":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"ok": true,
				"stats": []map[string]any{
					{"rule_id": 10, "active_connections": 3, "connections_total": 42, "rejected_total": 5, "bytes_in": 1024, "bytes_out": 2048},
				},
			})
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()

	client, err := NewPanelAPIClient(srv.URL+"/", "onfr_testtoken123", srv.Client())
	if err != nil {
		t.Fatalf("NewPanelAPIClient: %v", err)
	}

	res, err := client.TestConnection(context.Background())
	if err != nil {
		t.Fatalf("TestConnection (rw): %v", err)
	}
	if !res.OK || res.ReadOnly || res.ClientCount != 1 {
		t.Fatalf("unexpected rw test result: %+v", res)
	}

	readOnly = true
	resRO, err := client.TestConnection(context.Background())
	if err != nil {
		t.Fatalf("TestConnection (ro): %v", err)
	}
	if !resRO.OK || !resRO.ReadOnly {
		t.Fatalf("expected ReadOnly=true, got %+v", resRO)
	}

	readOnly = false
	created, err := client.CreateRule(context.Background(), PanelRuleMutationRequest{
		ClientID:         "cli-1",
		Name:             "WebApp",
		Protocol:         "http",
		LocalIP:          "127.0.0.1",
		LocalPort:        8080,
		RemotePort:       443,
		Domains:          "app.example.com",
		PreserveSourceIP: true,
		Enabled:          true,
	})
	if err != nil {
		t.Fatalf("CreateRule: %v", err)
	}
	if created.ID != 11 || created.Name != "WebApp" {
		t.Fatalf("unexpected created rule: %+v", created)
	}
	if lastCreated["domains"] != "app.example.com" {
		t.Fatalf("expected domains in payload, got %+v", lastCreated)
	}

	if err := client.SetRuleEnabled(context.Background(), 10, false); err != nil {
		t.Fatalf("SetRuleEnabled: %v", err)
	}
	if enabledState {
		t.Fatalf("expected rule 10 to be disabled")
	}

	stats, err := client.GetStats(context.Background())
	if err != nil {
		t.Fatalf("GetStats: %v", err)
	}
	if stats[10].Rejected != 5 || stats[10].ActiveConns != 3 {
		t.Fatalf("unexpected stats: %+v", stats[10])
	}

	if _, err := NewPanelAPIClient("ftp://bad.host", "onfr_x", nil); err == nil || !strings.Contains(err.Error(), "无效") {
		t.Fatalf("expected invalid scheme error, got %v", err)
	}
}
