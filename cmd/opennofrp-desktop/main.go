package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"opennofrp-windowsdesktop/frontend"
	"opennofrp-windowsdesktop/internal/app"
	"opennofrp-windowsdesktop/internal/core/config"
	"opennofrp-windowsdesktop/internal/core/updater"
	"opennofrp-windowsdesktop/internal/core/version"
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
			fmt.Println(version.String("opennofrp-desktop"))
			return
		case "daemon":
			if err := runDaemonCommand(os.Args[2:]); err != nil {
				fmt.Fprintf(os.Stderr, "opennofrp-desktop daemon: %v\n", err)
				os.Exit(1)
			}
			return
		case "service":
			if err := runServiceCommand(os.Args[2:]); err != nil {
				fmt.Fprintf(os.Stderr, "opennofrp-desktop service: %v\n", err)
				os.Exit(1)
			}
			return
		case "update":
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
			if err := runDevServerCommand(os.Args[2:]); err != nil {
				fmt.Fprintf(os.Stderr, "opennofrp-desktop dev-server: %v\n", err)
				os.Exit(1)
			}
			return
		case "-h", "--help", "help":
			printUsage()
			return
		}
	}

	application, err := app.NewApp(app.AppOptions{})
	if err != nil {
		fmt.Fprintf(os.Stderr, "opennofrp-desktop init failed: %v\n", err)
		os.Exit(1)
	}
	if err := runGUI(application); err != nil {
		fmt.Fprintf(os.Stderr, "opennofrp-desktop gui failed: %v\n", err)
		os.Exit(1)
	}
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
		SvcMgr:      svcMgr,
	}
	if isWinSvc {
		svcNameCopy := *serviceName
		stateDirCopy := resolvedState
		engOpts.UpdateFn = func(ctx context.Context) (updater.Result, error) {
			return updater.SelfUpdateWithResult(ctx, "opennofrp-client")
		}
		engOpts.RestartFn = func() error {
			return triggerDetachedServiceRestart(svcNameCopy, stateDirCopy)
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
			Handler:           app.NewLocalIPCServer(engine, svcMgr),
			ReadHeaderTimeout: 10 * time.Second,
		}

		serveErrCh := make(chan error, 1)
		go func() {
			serveErrCh <- srv.Serve(ln)
		}()

		engine.Logger().Info("opennofrp-desktop daemon listening",
			"ipc", *ipcAddr,
			"config", resolvedCfg,
			"state_dir", resolvedState,
			"windows_service", isWinSvc,
		)

		if readyCh != nil {
			select {
			case readyCh <- struct{}{}:
			default:
			}
		}

		// Auto-start tunnel if client.toml already exists and is valid.
		if info, statErr := os.Stat(resolvedCfg); statErr == nil && !info.IsDir() {
			if startErr := engine.StartTunnel(resolvedCfg, resolvedState); startErr != nil {
				engine.Logger().Warn("daemon did not auto-start tunnel; waiting for UI configuration",
					"config", resolvedCfg, "error", startErr)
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

func runUpdateCommand(args []string) error {
	fs := flag.NewFlagSet("update", flag.ContinueOnError)
	component := fs.String("component", "opennofrp-client", "Upstream release component name")
	if err := fs.Parse(args); err != nil {
		return err
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	return updater.SelfUpdate(ctx, *component)
}

func runDevServerCommand(args []string) error {
	fs := flag.NewFlagSet("dev-server", flag.ContinueOnError)
	addr := fs.String("addr", "127.0.0.1:18492", "HTTP listen address for dev/preview bridge")
	storeDir := fs.String("store-dir", "", "Optional desktop store directory override")
	ipcAddr := fs.String("ipc", "", "Optional local daemon IPC address override")
	if err := fs.Parse(args); err != nil {
		return err
	}

	application, err := app.NewApp(app.AppOptions{
		StoreDir: *storeDir,
		IPCAddr:  *ipcAddr,
	})
	if err != nil {
		return err
	}
	return runDevServer(application, *addr)
}

func runDevServer(application *app.App, addr string) error {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	application.Startup(ctx, nil, nil)
	defer application.Shutdown(context.Background())

	srv := &http.Server{
		Addr:              addr,
		Handler:           app.NewHTTPBridge(application, frontend.Assets()),
		ReadHeaderTimeout: 10 * time.Second,
	}

	errCh := make(chan error, 1)
	go func() {
		fmt.Printf("[OpenNoFrp Desktop] Preview server listening at http://%s\n", addr)
		errCh <- srv.ListenAndServe()
	}()

	select {
	case <-ctx.Done():
		fmt.Println("\n[OpenNoFrp Desktop] Shutting down preview server...")
		shutdownCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = srv.Shutdown(shutdownCtx)
		if err := <-errCh; err != nil && !errors.Is(err, http.ErrServerClosed) {
			return err
		}
		return nil
	case err := <-errCh:
		if errors.Is(err, http.ErrServerClosed) {
			return nil
		}
		return err
	}
}
