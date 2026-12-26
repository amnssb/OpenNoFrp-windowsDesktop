package platform

import (
	"context"
	"errors"
	"reflect"
	"runtime"
	"testing"
)

func TestParseServiceBinaryArgs(t *testing.T) {
	tests := []struct {
		name       string
		input      string
		wantExe    string
		wantConfig string
		wantState  string
	}{
		{
			name:       "empty",
			input:      "",
			wantExe:    "",
			wantConfig: "",
			wantState:  "",
		},
		{
			name:       "whitespace only",
			input:      "   \t  ",
			wantExe:    "",
			wantConfig: "",
			wantState:  "",
		},
		{
			name:       "quoted exe and quoted paths with spaces",
			input:      `"C:\Program Files\OpenNoFrp\client\opennofrp-client.exe" -c "C:\ProgramData\OpenNoFrp\client\client.toml" -state-dir "C:\ProgramData\OpenNoFrp\client"`,
			wantExe:    `C:\Program Files\OpenNoFrp\client\opennofrp-client.exe`,
			wantConfig: `C:\ProgramData\OpenNoFrp\client\client.toml`,
			wantState:  `C:\ProgramData\OpenNoFrp\client`,
		},
		{
			name:       "desktop daemon subcommand mode",
			input:      `"C:\Program Files\OpenNoFrp Desktop\opennofrp-desktop.exe" daemon -c "D:\My Data\OpenNoFrp\client.toml" -state-dir "D:\My Data\OpenNoFrp"`,
			wantExe:    `C:\Program Files\OpenNoFrp Desktop\opennofrp-desktop.exe`,
			wantConfig: `D:\My Data\OpenNoFrp\client.toml`,
			wantState:  `D:\My Data\OpenNoFrp`,
		},
		{
			name:       "unquoted exe with spaces",
			input:      `C:\Program Files\OpenNoFrp\opennofrp-client.exe -c D:\cfg\client.toml -state-dir D:\data`,
			wantExe:    `C:\Program Files\OpenNoFrp\opennofrp-client.exe`,
			wantConfig: `D:\cfg\client.toml`,
			wantState:  `D:\data`,
		},
		{
			name:       "unquoted exe with spaces and quoted args",
			input:      `C:\Program Files\OpenNoFrp\opennofrp-client.exe -c "D:\My Config\client.toml" -state-dir "D:\My State"`,
			wantExe:    `C:\Program Files\OpenNoFrp\opennofrp-client.exe`,
			wantConfig: `D:\My Config\client.toml`,
			wantState:  `D:\My State`,
		},
		{
			name:       "equals syntax and double dashes",
			input:      `"C:\OpenNoFrp\opennofrp-desktop.exe" daemon --config="D:\Space Dir\client.toml" --state-dir="D:\Space Dir"`,
			wantExe:    `C:\OpenNoFrp\opennofrp-desktop.exe`,
			wantConfig: `D:\Space Dir\client.toml`,
			wantState:  `D:\Space Dir`,
		},
		{
			name:       "short equals syntax",
			input:      `C:\OpenNoFrp\opennofrp-client.exe -c=C:\a\client.toml -state-dir=C:\a`,
			wantExe:    `C:\OpenNoFrp\opennofrp-client.exe`,
			wantConfig: `C:\a\client.toml`,
			wantState:  `C:\a`,
		},
		{
			name:       "trailing backslash escaped by syscall.EscapeArg",
			input:      `"C:\Program Files\OpenNoFrp\opennofrp-client.exe" -c "C:\Data\client.toml" -state-dir "C:\Program Data\\"`,
			wantExe:    `C:\Program Files\OpenNoFrp\opennofrp-client.exe`,
			wantConfig: `C:\Data\client.toml`,
			wantState:  `C:\Program Data\`,
		},
		{
			name:       "only executable path no flags",
			input:      `"C:\Program Files\OpenNoFrp\opennofrp-client.exe"`,
			wantExe:    `C:\Program Files\OpenNoFrp\opennofrp-client.exe`,
			wantConfig: "",
			wantState:  "",
		},
		{
			name:       "unquoted exe only",
			input:      `C:\Program Files\OpenNoFrp\opennofrp-client.exe`,
			wantExe:    `C:\Program Files\OpenNoFrp\opennofrp-client.exe`,
			wantConfig: "",
			wantState:  "",
		},
		{
			name:       "extra flags ignored cleanly",
			input:      `"C:\app\opennofrp-desktop.exe" daemon -log-level debug -c C:\cfg.toml -extra foo -state-dir C:\state`,
			wantExe:    `C:\app\opennofrp-desktop.exe`,
			wantConfig: `C:\cfg.toml`,
			wantState:  `C:\state`,
		},
		{
			name:       "dangling flag at end does not panic",
			input:      `"C:\app\opennofrp-client.exe" -c`,
			wantExe:    `C:\app\opennofrp-client.exe`,
			wantConfig: "",
			wantState:  "",
		},
		{
			name:       "unix style binary path",
			input:      `/usr/local/bin/opennofrp-client -c /etc/opennofrp/client.toml -state-dir /var/lib/opennofrp`,
			wantExe:    `/usr/local/bin/opennofrp-client`,
			wantConfig: `/etc/opennofrp/client.toml`,
			wantState:  `/var/lib/opennofrp`,
		},
		{
			name:       "argument ending in .exe does not confuse exe extractor",
			input:      `opennofrp-client -c foo.exe -state-dir /tmp/state`,
			wantExe:    `opennofrp-client`,
			wantConfig: `foo.exe`,
			wantState:  `/tmp/state`,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			gotExe, gotCfg, gotState := ParseServiceBinaryArgs(tc.input)
			if gotExe != tc.wantExe || gotCfg != tc.wantConfig || gotState != tc.wantState {
				t.Fatalf("ParseServiceBinaryArgs(%q) = (%q, %q, %q), want (%q, %q, %q)",
					tc.input, gotExe, gotCfg, gotState, tc.wantExe, tc.wantConfig, tc.wantState)
			}
		})
	}
}

func TestBuildServiceArgs(t *testing.T) {
	daemonArgs := BuildServiceArgs(ServiceInstallOptions{
		ConfigPath:  `C:\ProgramData\OpenNoFrp\client\client.toml`,
		StateDir:    `C:\ProgramData\OpenNoFrp\client`,
		RunAsDaemon: true,
	})
	wantDaemon := []string{"daemon", "-c", `C:\ProgramData\OpenNoFrp\client\client.toml`, "-state-dir", `C:\ProgramData\OpenNoFrp\client`}
	if !reflect.DeepEqual(daemonArgs, wantDaemon) {
		t.Fatalf("daemon args = %#v, want %#v", daemonArgs, wantDaemon)
	}

	clientArgs := BuildServiceArgs(ServiceInstallOptions{
		ConfigPath:  `C:\ProgramData\OpenNoFrp\client\client.toml`,
		StateDir:    `C:\ProgramData\OpenNoFrp\client`,
		RunAsDaemon: false,
	})
	wantClient := []string{"-c", `C:\ProgramData\OpenNoFrp\client\client.toml`, "-state-dir", `C:\ProgramData\OpenNoFrp\client`}
	if !reflect.DeepEqual(clientArgs, wantClient) {
		t.Fatalf("client args = %#v, want %#v", clientArgs, wantClient)
	}

	defaultNamedArgs := BuildServiceArgs(ServiceInstallOptions{
		Name:        DefaultServiceName,
		ConfigPath:  `D:\OpenNoFrp\client.toml`,
		RunAsDaemon: true,
	})
	wantDefaultNamed := []string{"daemon", "-c", `D:\OpenNoFrp\client.toml`}
	if !reflect.DeepEqual(defaultNamedArgs, wantDefaultNamed) {
		t.Fatalf("default named args = %#v, want %#v", defaultNamedArgs, wantDefaultNamed)
	}

	customArgs := BuildServiceArgs(ServiceInstallOptions{
		Name:        "OpenNoFrpCustom",
		ConfigPath:  `D:\OpenNoFrp\client.toml`,
		StateDir:    `D:\OpenNoFrp`,
		RunAsDaemon: true,
	})
	wantCustom := []string{"daemon", "-name", "OpenNoFrpCustom", "-c", `D:\OpenNoFrp\client.toml`, "-state-dir", `D:\OpenNoFrp`}
	if !reflect.DeepEqual(customArgs, wantCustom) {
		t.Fatalf("custom args = %#v, want %#v", customArgs, wantCustom)
	}
}

func TestValidateHTTPURL(t *testing.T) {
	validURLs := []string{
		"https://panel.example.com",
		"http://127.0.0.1:8080/dashboard?tab=rules",
		"HTTPS://EXAMPLE.COM/path#frag",
		"  https://github.com/org/repo  ",
	}
	for _, raw := range validURLs {
		got, err := ValidateHTTPURL(raw)
		if err != nil {
			t.Fatalf("ValidateHTTPURL(%q) unexpected error: %v", raw, err)
		}
		if got == "" {
			t.Fatalf("ValidateHTTPURL(%q) returned empty string", raw)
		}
	}

	invalidURLs := []string{
		"",
		"   ",
		"javascript:alert(1)",
		"file:///C:/Windows/System32/calc.exe",
		"cmd://whoami",
		"ftp://example.com/file",
		"http://",
		"https:///missing-host",
		"https://example.com/\r\ncalc.exe",
		"example.com/no-scheme",
	}
	for _, raw := range invalidURLs {
		if got, err := ValidateHTTPURL(raw); err == nil {
			t.Fatalf("ValidateHTTPURL(%q) = %q, expected error", raw, got)
		}
	}
}

func TestFormatAutoStartCommand(t *testing.T) {
	if got := formatAutoStartCommand(`C:\Program Files\OpenNoFrp\app.exe`, "--minimized"); got != `"C:\Program Files\OpenNoFrp\app.exe" --minimized` {
		t.Fatalf("got %q", got)
	}
	if got := formatAutoStartCommand(`"C:\app.exe"`, ""); got != `"C:\app.exe"` {
		t.Fatalf("got %q", got)
	}
	if got := formatAutoStartCommand("", "--tray"); got != "" {
		t.Fatalf("got %q, want empty", got)
	}
}

func TestServiceManagerNonWindowsBehavior(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("non-Windows behavior test")
	}

	sm := NewServiceManager()
	st, err := sm.Status("")
	if err != nil {
		t.Fatalf("Status() error: %v", err)
	}
	if st.Installed || st.Name != DefaultServiceName || st.State != ServiceStateNotInstalled || st.Platform != runtime.GOOS {
		t.Fatalf("unexpected status: %+v", st)
	}

	if _, err := sm.Install(ServiceInstallOptions{}); !errors.Is(err, ErrUnsupportedPlatform) {
		t.Fatalf("Install() err = %v, want ErrUnsupportedPlatform", err)
	}
	if err := sm.Uninstall(DefaultServiceName); !errors.Is(err, ErrUnsupportedPlatform) {
		t.Fatalf("Uninstall() err = %v, want ErrUnsupportedPlatform", err)
	}
	if err := sm.Start(DefaultServiceName); !errors.Is(err, ErrUnsupportedPlatform) {
		t.Fatalf("Start() err = %v, want ErrUnsupportedPlatform", err)
	}
	if err := sm.Stop(DefaultServiceName); !errors.Is(err, ErrUnsupportedPlatform) {
		t.Fatalf("Stop() err = %v, want ErrUnsupportedPlatform", err)
	}
	if err := sm.Restart(DefaultServiceName); !errors.Is(err, ErrUnsupportedPlatform) {
		t.Fatalf("Restart() err = %v, want ErrUnsupportedPlatform", err)
	}
	if err := sm.RunElevated("/bin/true", nil); !errors.Is(err, ErrUnsupportedPlatform) {
		t.Fatalf("RunElevated() err = %v, want ErrUnsupportedPlatform", err)
	}
	if enabled, err := sm.GetAutoStart("OpenNoFrp"); err != nil || enabled {
		t.Fatalf("GetAutoStart() = (%v, %v), want (false, nil)", enabled, err)
	}
	if err := sm.SetAutoStart("OpenNoFrp", "/bin/true", "", true); !errors.Is(err, ErrUnsupportedPlatform) {
		t.Fatalf("SetAutoStart() err = %v, want ErrUnsupportedPlatform", err)
	}
	if err := sm.OpenURL("javascript:alert(1)"); err == nil {
		t.Fatalf("OpenURL accepted javascript: scheme")
	}
	if IsWindowsServiceProcess() {
		t.Fatalf("IsWindowsServiceProcess() = true on %s", runtime.GOOS)
	}
	if err := RunAsWindowsService(DefaultServiceName, func(context.Context, chan<- struct{}) error { return nil }); !errors.Is(err, ErrUnsupportedPlatform) {
		t.Fatalf("RunAsWindowsService() err = %v, want ErrUnsupportedPlatform", err)
	}
}
