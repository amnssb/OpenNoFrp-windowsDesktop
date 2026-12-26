package platform

import (
	"errors"
	"fmt"
	"net/url"
	"strings"
)

// DefaultServiceName is the standard Windows SCM service name used by OpenNoFrp.
const DefaultServiceName = "OpenNoFrpClient"

const (
	defaultServiceDisplayName = "OpenNoFrp Client"
	defaultServiceDescription = "OpenNoFrp 内网穿透客户端服务"
)

// ErrUnsupportedPlatform is returned when an OS-specific action is invoked on an unsupported platform.
var ErrUnsupportedPlatform = errors.New("operation is not supported on this platform")

// ServiceManager abstracts OS background service management, elevation, auto-start, and shell launchers.
type ServiceManager interface {
	Status(name string) (ServiceStatus, error)
	Install(opts ServiceInstallOptions) (updated bool, err error)
	Uninstall(name string) error
	Start(name string) error
	Stop(name string) error
	Restart(name string) error
	IsElevated() bool
	RunElevated(exe string, args []string) error
	GetAutoStart(appName string) (bool, error)
	SetAutoStart(appName, exePath string, args string, enable bool) error
	OpenFolder(path string) error
	OpenURL(rawURL string) error
}

func normalizeServiceName(name string) string {
	trimmed := strings.TrimSpace(name)
	if trimmed == "" {
		return DefaultServiceName
	}
	return trimmed
}

// BuildServiceArgs constructs the CLI argument list passed to the registered Windows service binary.
// When opts.RunAsDaemon is true, it prepends the "daemon" subcommand.
func BuildServiceArgs(opts ServiceInstallOptions) []string {
	args := make([]string, 0, 7)
	if opts.RunAsDaemon {
		args = append(args, "daemon")
	}
	if svcName := strings.TrimSpace(opts.Name); svcName != "" && !strings.EqualFold(svcName, DefaultServiceName) {
		args = append(args, "-name", svcName)
	}
	if cfg := strings.TrimSpace(opts.ConfigPath); cfg != "" {
		args = append(args, "-c", cfg)
	}
	if sd := strings.TrimSpace(opts.StateDir); sd != "" {
		args = append(args, "-state-dir", sd)
	}
	return args
}

// ValidateHTTPURL validates that rawURL is a well-formed http:// or https:// URL safe to open.
func ValidateHTTPURL(rawURL string) (string, error) {
	trimmed := strings.TrimSpace(rawURL)
	if trimmed == "" {
		return "", errors.New("URL cannot be empty")
	}
	for _, r := range trimmed {
		if r < 0x20 || r == 0x7f {
			return "", errors.New("URL contains invalid control characters")
		}
	}
	u, err := url.Parse(trimmed)
	if err != nil {
		return "", fmt.Errorf("invalid URL: %w", err)
	}
	scheme := strings.ToLower(u.Scheme)
	if scheme != "http" && scheme != "https" {
		return "", fmt.Errorf("unsupported URL scheme %q (only http and https are allowed)", u.Scheme)
	}
	if strings.TrimSpace(u.Host) == "" || strings.TrimSpace(u.Hostname()) == "" {
		return "", errors.New("URL host cannot be empty")
	}
	return u.String(), nil
}

// formatAutoStartCommand formats an executable path and optional arguments for HKCU Run registry values.
func formatAutoStartCommand(exePath, args string) string {
	exe := strings.TrimSpace(exePath)
	if exe == "" {
		return ""
	}
	if !strings.HasPrefix(exe, `"`) || !strings.HasSuffix(exe, `"`) {
		exe = `"` + strings.Trim(exe, `"`) + `"`
	}
	trimmedArgs := strings.TrimSpace(args)
	if trimmedArgs == "" {
		return exe
	}
	return exe + " " + trimmedArgs
}

// ParseServiceBinaryArgs extracts the executable path, -c/--config path, and -state-dir path
// from a Windows SCM BinaryPathName command line (quoted or unquoted, with or without "daemon").
func ParseServiceBinaryArgs(binaryPathName string) (exePath, configPath, stateDir string) {
	s := strings.TrimSpace(binaryPathName)
	if s == "" {
		return "", "", ""
	}

	var args []string
	if unquotedExe, rest, ok := extractUnquotedExePrefix(s); ok {
		exePath = unquotedExe
		args = splitWindowsCommandLine(rest)
	} else {
		tokens := splitWindowsCommandLine(s)
		if len(tokens) == 0 {
			return "", "", ""
		}
		exePath = tokens[0]
		args = tokens[1:]
	}

	for i := 0; i < len(args); i++ {
		arg := args[i]
		switch {
		case arg == "-c" || arg == "--c" || arg == "-config" || arg == "--config":
			if i+1 < len(args) {
				configPath = args[i+1]
				i++
			}
		case arg == "-state-dir" || arg == "--state-dir":
			if i+1 < len(args) {
				stateDir = args[i+1]
				i++
			}
		case strings.HasPrefix(arg, "-c="):
			configPath = arg[len("-c="):]
		case strings.HasPrefix(arg, "--c="):
			configPath = arg[len("--c="):]
		case strings.HasPrefix(arg, "-config="):
			configPath = arg[len("-config="):]
		case strings.HasPrefix(arg, "--config="):
			configPath = arg[len("--config="):]
		case strings.HasPrefix(arg, "-state-dir="):
			stateDir = arg[len("-state-dir="):]
		case strings.HasPrefix(arg, "--state-dir="):
			stateDir = arg[len("--state-dir="):]
		}
	}

	return exePath, configPath, stateDir
}

// extractUnquotedExePrefix handles unquoted Windows SCM paths that may contain spaces,
// such as `C:\Program Files\OpenNoFrp\opennofrp-client.exe -c C:\cfg.toml`.
func extractUnquotedExePrefix(s string) (exePath, rest string, ok bool) {
	if s == "" || s[0] == '"' {
		return "", "", false
	}
	lower := strings.ToLower(s)
	offset := 0
	for {
		idx := strings.Index(lower[offset:], ".exe")
		if idx < 0 {
			return "", "", false
		}
		end := offset + idx + len(".exe")
		if end == len(s) || s[end] == ' ' || s[end] == '\t' {
			prefix := s[:end]
			// If a quote or CLI flag precedes this .exe, it's likely an argument, not the binary path.
			if strings.ContainsRune(prefix, '"') || strings.Contains(prefix, " -") || strings.Contains(prefix, "\t-") {
				return "", "", false
			}
			return prefix, strings.TrimSpace(s[end:]), true
		}
		offset = end
	}
}

// splitWindowsCommandLine splits a Windows command line into arguments following
// standard CommandLineToArgvW quoting and backslash escaping rules.
func splitWindowsCommandLine(cmdLine string) []string {
	var args []string
	n := len(cmdLine)
	i := 0
	for i < n {
		for i < n && (cmdLine[i] == ' ' || cmdLine[i] == '\t') {
			i++
		}
		if i >= n {
			break
		}

		var buf strings.Builder
		inQuotes := false
		for i < n {
			ch := cmdLine[i]
			if !inQuotes && (ch == ' ' || ch == '\t') {
				break
			}
			if ch == '\\' {
				bsCount := 0
				for i < n && cmdLine[i] == '\\' {
					bsCount++
					i++
				}
				if i < n && cmdLine[i] == '"' {
					for j := 0; j < bsCount/2; j++ {
						buf.WriteByte('\\')
					}
					if bsCount%2 == 1 {
						buf.WriteByte('"')
					} else {
						inQuotes = !inQuotes
					}
					i++
				} else {
					for j := 0; j < bsCount; j++ {
						buf.WriteByte('\\')
					}
				}
				continue
			}
			if ch == '"' {
				if inQuotes && i+1 < n && cmdLine[i+1] == '"' {
					buf.WriteByte('"')
					i += 2
				} else {
					inQuotes = !inQuotes
					i++
				}
				continue
			}
			buf.WriteByte(ch)
			i++
		}
		args = append(args, buf.String())
	}
	return args
}
