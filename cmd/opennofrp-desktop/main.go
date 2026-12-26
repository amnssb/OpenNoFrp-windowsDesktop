package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"

	"opennofrp-windowsdesktop/internal/app"
	"opennofrp-windowsdesktop/internal/core/config"
	"opennofrp-windowsdesktop/internal/core/updater"
	"opennofrp-windowsdesktop/internal/core/version"
	"opennofrp-windowsdesktop/internal/core/winsec"
	"opennofrp-windowsdesktop/internal/platform"
)

func main() {
	if exe, err := os.Executable(); err == nil {
		updater.CleanupStaleBackup(exe)
	}

	// If launched directly by Windows SCM without an explicit "daemon" subcommand,
	// enter daemon mode transparently so legacy service registrations keep working.
	if platform.IsWindowsServiceProcess() {
		args := os.Args[1:]
		if len(args) > 0 && args[0] == "daemon" {
			args = args[1:]
		}
		if err := runDaemonCommand(args); err != nil {
			fmt.Fprintf(os.Stderr, "opennofrp-desktop daemon: %v\n", err)
			os.Exit(1)
		}
		return
	}

	if len(os.Args) > 1 {
		switch os.Args[1] {
		case "version", "-v", "--version":
			attachParentConsole()
			fmt.Println(version.String("opennofrp-desktop"))
			return
		case "daemon":
			attachParentConsole()
			if err := runDaemonCommand(os.Args[2:]); err != nil {
				fmt.Fprintf(os.Stderr, "opennofrp-desktop daemon: %v\n", err)
				os.Exit(1)
			}
			return
		case "service":
			attachParentConsole()
			if err := runServiceCommand(os.Args[2:]); err != nil {
				fmt.Fprintf(os.Stderr, "opennofrp-desktop service: %v\n", err)
				os.Exit(1)
			}
			return
		case "update":
			attachParentConsole()
			if err := runUpdateCommand(os.Args[2:]); err != nil {
				fmt.Fprintf(os.Stderr, "opennofrp-desktop update: %v\n", err)
				os.Exit(1)
			}
			return
		case "_restart-service":
			if err := runRestartServiceCommand(os.Args[2:]); err != nil {
				fmt.Fprintf(os.Stderr, "opennofrp-desktop _restart-service: %v\n", err)
				os.Exit(1)
			}
			return
		case "dev-server":
			attachParentConsole()
			if err := runDevServerCommand(os.Args[2:]); err != nil {
				fmt.Fprintf(os.Stderr, "opennofrp-desktop dev-server: %v\n", err)
				os.Exit(1)
			}
			return
		case "-h", "--help", "help":
			attachParentConsole()
			printUsage()
			return
		}
	}

	if pid := parseWaitPIDFlag(os.Args[1:]); pid > 0 {
		waitForPIDExit(pid, 10*time.Second)
	}

	application, err := app.NewApp(app.AppOptions{})
	if err != nil {
		reportGUIFatal("OpenNoFrp Desktop 启动失败", fmt.Errorf("init failed: %w", err))
		os.Exit(1)
	}
	if err := runGUI(application); err != nil {
		reportGUIFatal("OpenNoFrp Desktop 运行失败", fmt.Errorf("gui failed: %w", err))
		os.Exit(1)
	}
}

func reportGUIFatal(title string, err error) {
	if err == nil {
		return
	}
	msg := err.Error()
	fmt.Fprintf(os.Stderr, "opennofrp-desktop %s: %v\n", title, err)

	line := fmt.Sprintf("[%s] %s: %s\n", time.Now().Format(time.RFC3339), title, msg)
	appendFatalLog := func(logPath string) error {
		if err := os.MkdirAll(filepath.Dir(logPath), 0o755); err != nil {
			return err
		}
		f, err := os.OpenFile(logPath, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o644)
		if err != nil {
			return err
		}
		defer f.Close()
		_, err = f.WriteString(line)
		return err
	}

	primaryPath := filepath.Join(app.DefaultDesktopStoreDir(), "logs", "gui-error.log")
	if writeErr := appendFatalLog(primaryPath); writeErr != nil {
		fallbackPath := filepath.Join(os.TempDir(), "opennofrp-gui-error.log")
		_ = appendFatalLog(fallbackPath)
	}

	showGUIFatalBox(title, msg)
}

func printUsage() {
	fmt.Printf(`%s

Usage:
  opennofrp-desktop                              Launch desktop GUI (Windows Wails v2 / dev-server elsewhere)
  opennofrp-desktop daemon [flags]               Run privileged tunnel + VPN + local IPC daemon
  opennofrp-desktop service <action> [flags]     Manage OpenNoFrpClient Windows SCM service
  opennofrp-desktop dev-server [-addr host:port] Run HTTP+SSE preview server with embedded UI
  opennofrp-desktop update                       Check and apply verified self-update
  opennofrp-desktop version                      Print version information
`, version.String("opennofrp-desktop"))
}

func runDaemonCommand(args []string) error {
	fs := flag.NewFlagSet("daemon", flag.ContinueOnError)
	cfgPath := fs.String("c", "", "Path to client.toml configuration file")
	stateDir := fs.String("state-dir", "", "Path to client state/data directory")
	ipcAddr := fs.String("ipc", platform.DefaultIPCAddress(platform.DefaultIPCName), "Local IPC endpoint address")
	serviceName := fs.String("name", platform.DefaultServiceName, "Windows SCM service name")
	logLevel := fs.String("log-level", "info", "Daemon log level (debug, info, warn, error)")
	logFile := fs.String("log-file", "", "Optional rotating log file path")
	allowRemoteUpdate := fs.Bool("allow-remote-update", false, "Allow server-triggered remote self-update")

	if err := fs.Parse(args); err != nil {
		return err
	}

	resolvedCfg := strings.TrimSpace(*cfgPath)
	resolvedState := strings.TrimSpace(*stateDir)
	if resolvedCfg == "" {
		if resolvedState != "" {
			resolvedCfg = filepath.Join(resolvedState, "client.toml")
		} else {
			resolvedCfg = config.DefaultConfigPath()
		}
	}
	if resolvedState == "" {
		if resolvedCfg != "" {
			resolvedState = filepath.Dir(resolvedCfg)
		} else {
			resolvedState = config.DefaultStateDir()
		}
	}

	isWinSvc := platform.IsWindowsServiceProcess()
	resolvedLogFile := strings.TrimSpace(*logFile)
	if resolvedLogFile == "" && isWinSvc {
		resolvedLogFile = filepath.Join(resolvedState, "logs", "daemon.log")
	}

	svcMgr := platform.NewServiceManager()
	engOpts := app.EngineOptions{
		LogLevel:    *logLevel,
		LogFile:     resolvedLogFile,
		AlsoStdout:  !isWinSvc,
		ServiceName: *serviceName,
		DefaultMode: app.RuntimeModeService,
		SvcMgr:      svcMgr,
	}
	remoteUpdateEnabled := *allowRemoteUpdate || strings.TrimSpace(os.Getenv("OPENNOFRP_ALLOW_REMOTE_UPDATE")) == "1"
	if isWinSvc {
		svcNameCopy := *serviceName
		stateDirCopy := resolvedState
		if remoteUpdateEnabled {
			engOpts.UpdateFn = func(ctx context.Context) (updater.Result, error) {
				return updater.SelfUpdateWithResult(ctx, "opennofrp-desktop")
			}
		}
		engOpts.RestartFn = func() error {
			return triggerDetachedServiceRestart(svcNameCopy, stateDirCopy)
		}
	}

	type bootProfile struct {
		ProfileID   string `json:"profile_id"`
		ProfileName string `json:"profile_name"`
		ConfigPath  string `json:"config_path"`
	}
	var bootProfiles []bootProfile
	if profilesRaw, err := os.ReadFile(filepath.Join(resolvedState, "active-profiles.json")); err == nil {
		var list struct {
			Profiles []bootProfile `json:"profiles"`
		}
		if json.Unmarshal(profilesRaw, &list) == nil && len(list.Profiles) > 0 {
			for _, p := range list.Profiles {
				cfg := strings.TrimSpace(p.ConfigPath)
				if cfg == "" {
					continue
				}
				if ok, pathErr := winsec.IsPathWithinDir(cfg, resolvedState); pathErr == nil && ok {
					if info, statErr := os.Stat(cfg); statErr == nil && !info.IsDir() {
						bootProfiles = append(bootProfiles, p)
					}
				}
			}
		}
	}

	bootCfg := resolvedCfg
	if len(bootProfiles) == 0 {
		if activeRaw, err := os.ReadFile(filepath.Join(resolvedState, "active-profile.json")); err == nil {
			var meta bootProfile
			if json.Unmarshal(activeRaw, &meta) == nil && strings.TrimSpace(meta.ConfigPath) != "" {
				if ok, pathErr := winsec.IsPathWithinDir(meta.ConfigPath, resolvedState); pathErr == nil && ok {
					if info, statErr := os.Stat(meta.ConfigPath); statErr == nil && !info.IsDir() {
						bootCfg = meta.ConfigPath
						if strings.TrimSpace(meta.ProfileID) != "" {
							bootProfiles = append(bootProfiles, meta)
							if migratedRaw, mErr := json.MarshalIndent(struct {
								Profiles []bootProfile `json:"profiles"`
							}{Profiles: bootProfiles}, "", "  "); mErr == nil {
								_ = os.WriteFile(filepath.Join(resolvedState, "active-profiles.json"), migratedRaw, 0o600)
							}
						}
					}
				}
			}
		}
	}

	run := func(ctx context.Context, readyCh chan<- struct{}) error {
		engine := app.NewEngine(engOpts)
		defer engine.Close()

		ln, err := platform.ListenLocalIPC(*ipcAddr)
		if err != nil {
			return fmt.Errorf("listen local IPC %s: %w", *ipcAddr, err)
		}

		srv := &http.Server{
			Handler: app.NewLocalIPCServerWithOptions(engine, svcMgr, app.LocalIPCServerOptions{
				AllowedStateDir:   resolvedState,
				AllowedConfigPath: resolvedCfg,
				RequirePeerCheck:  true,
			}),
			ConnContext:       app.WithIPCConnContext,
			ReadHeaderTimeout: 10 * time.Second,
		}

		serveErrCh := make(chan error, 1)
		go func() {
			serveErrCh <- srv.Serve(ln)
		}()

		engine.Logger().Info("opennofrp-desktop daemon listening",
			"ipc", *ipcAddr,
			"config", bootCfg,
			"state_dir", resolvedState,
			"windows_service", isWinSvc,
		)

		if readyCh != nil {
			select {
			case readyCh <- struct{}{}:
			default:
			}
		}

		// Auto-start configured profile tunnels if available; otherwise fall back to bootCfg.
		if len(bootProfiles) > 0 {
			for _, p := range bootProfiles {
				if startErr := engine.StartProfileTunnel(p.ProfileID, p.ProfileName, p.ConfigPath, resolvedState); startErr != nil {
					engine.Logger().Warn("daemon did not auto-start profile tunnel",
						"profile", p.ProfileID, "config", p.ConfigPath, "error", startErr)
				}
			}
		} else if info, statErr := os.Stat(bootCfg); statErr == nil && !info.IsDir() {
			if startErr := engine.StartTunnel(bootCfg, resolvedState); startErr != nil {
				engine.Logger().Warn("daemon did not auto-start tunnel; waiting for UI configuration",
					"config", bootCfg, "error", startErr)
			}
		}

		select {
		case <-ctx.Done():
			shutdownCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			_ = srv.Shutdown(shutdownCtx)
			engine.Close()
			if err := <-serveErrCh; err != nil && !errors.Is(err, http.ErrServerClosed) {
				return err
			}
			return nil
		case err := <-serveErrCh:
			engine.Close()
			if err != nil && !errors.Is(err, http.ErrServerClosed) {
				return err
			}
			return nil
		}
	}

	if isWinSvc {
		return platform.RunAsWindowsService(*serviceName, run)
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	return run(ctx, nil)
}

func parseWaitPIDFlag(args []string) int {
	for i := 0; i < len(args); i++ {
		arg := strings.TrimSpace(args[i])
		if arg == "--wait-pid" || arg == "-wait-pid" {
			if i+1 < len(args) {
				if pid, err := strconv.Atoi(strings.TrimSpace(args[i+1])); err == nil && pid > 0 {
					return pid
				}
			}
		} else if strings.HasPrefix(arg, "--wait-pid=") {
			if pid, err := strconv.Atoi(strings.TrimSpace(strings.TrimPrefix(arg, "--wait-pid="))); err == nil && pid > 0 {
				return pid
			}
		} else if strings.HasPrefix(arg, "-wait-pid=") {
			if pid, err := strconv.Atoi(strings.TrimSpace(strings.TrimPrefix(arg, "-wait-pid="))); err == nil && pid > 0 {
				return pid
			}
		}
	}
	return 0
}

func runUpdateCommand(args []string) error {
	fs := flag.NewFlagSet("update", flag.ContinueOnError)
	component := fs.String("component", "opennofrp-desktop", "Upstream release component name")
	resultFile := fs.String("result-file", "", "Optional path to write JSON update result")
	if err := fs.Parse(args); err != nil {
		return err
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	res, err := updater.SelfUpdateWithResult(ctx, *component)
	if rf := strings.TrimSpace(*resultFile); rf != "" {
		payload := struct {
			Updated bool   `json:"updated"`
			Version string `json:"version,omitempty"`
			Error   string `json:"error,omitempty"`
		}{
			Updated: res.Updated,
			Version: res.Version,
		}
		if err != nil {
			payload.Error = err.Error()
		}
		if raw, mErr := json.Marshal(payload); mErr == nil {
			_ = os.WriteFile(rf, raw, 0o600)
		}
	}
	return err
}
