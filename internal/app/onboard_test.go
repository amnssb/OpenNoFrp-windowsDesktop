package app

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestParseSmartOnboardInput_TOML(t *testing.T) {
	snippet := `
[server]
addr = "120.26.183.14"
port = 17000
token = "tok_abc123"
fingerprint = "SHA256:AA:BB:CC"
`
	res, err := ParseSmartOnboardInput(context.Background(), snippet, nil)
	if err != nil {
		t.Fatalf("ParseSmartOnboardInput TOML: %v", err)
	}
	if res.Source != "toml" || res.ServerAddr != "120.26.183.14" || res.ServerPort != 17000 || res.Token != "tok_abc123" || res.Fingerprint != "SHA256:AA:BB:CC" {
		t.Fatalf("unexpected result: %+v", res)
	}

	// Bare lines without [server] header & no fingerprint => TOFU warning
	bare := `addr = "frp.example.com"
token = "tok_bare"`
	res2, err := ParseSmartOnboardInput(context.Background(), bare, nil)
	if err != nil {
		t.Fatalf("ParseSmartOnboardInput bare TOML: %v", err)
	}
	if res2.ServerAddr != "frp.example.com" || res2.ServerPort != 17000 || len(res2.Warnings) == 0 {
		t.Fatalf("unexpected bare result: %+v", res2)
	}
}

func TestParseSmartOnboardInput_BootstrapPS1Command(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/install_client.ps1" || r.URL.Query().Get("token") != "tok_win_999" {
			http.Error(w, "invalid", http.StatusForbidden)
			return
		}
		fmt.Fprint(w, `# OpenNoFrp internal-client one-time install script for Windows
Set-StrictMode -Version Latest
$ServerHost = '10.20.30.40'
$ServerPort = 17123
$Token = 'tok_win_999'
$Fingerprint = 'SHA256:11:22:33:44'
$BaseUrl = 'https://panel.example.com'
`)
	}))
	defer srv.Close()

	cmd := fmt.Sprintf(`powershell -NoProfile -Command "irm '%s/install_client.ps1?token=tok_win_999' | iex"`, srv.URL)
	res, err := ParseSmartOnboardInput(context.Background(), cmd, srv.Client())
	if err != nil {
		t.Fatalf("ParseSmartOnboardInput PS1 command: %v", err)
	}
	if res.Source != "ps1_url" || res.ServerAddr != "10.20.30.40" || res.ServerPort != 17123 || res.Token != "tok_win_999" || res.Fingerprint != "SHA256:11:22:33:44" || res.PanelURL != "https://panel.example.com" {
		t.Fatalf("unexpected PS1 parse result: %+v", res)
	}
}

func TestParseSmartOnboardInput_ShellScriptText(t *testing.T) {
	script := `#!/bin/bash
set -euo pipefail
SERVER_HOST='node.example.org'
SERVER_PORT=17001
TOKEN='tok_sh_123'
FINGERPRINT='SHA256:DE:AD:BE:EF'
BASE_URL='https://panel.example.org'
`
	res, err := ParseSmartOnboardInput(context.Background(), script, nil)
	if err != nil {
		t.Fatalf("ParseSmartOnboardInput shell text: %v", err)
	}
	if res.ServerAddr != "node.example.org" || res.ServerPort != 17001 || res.Token != "tok_sh_123" || res.Fingerprint != "SHA256:DE:AD:BE:EF" {
		t.Fatalf("unexpected shell parse result: %+v", res)
	}
}

func TestParseSmartOnboardInput_RejectsPublicHTTPBootstrap(t *testing.T) {
	_, err := ParseSmartOnboardInput(context.Background(), `curl -fsSL http://public.example.com/install_client.sh?token=abc | sudo bash`, nil)
	if err == nil || !strings.Contains(err.Error(), "HTTPS") {
		t.Fatalf("expected HTTPS enforcement error, got %v", err)
	}
}
