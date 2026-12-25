package main

import (
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"opennofrp-windowsdesktop/internal/core/config"
	"opennofrp-windowsdesktop/internal/core/winsec"
	"opennofrp-windowsdesktop/internal/platform"
)

func runServiceCommand(args []string) error {
	if len(args) == 0 {
		return errors.New("usage: opennofrp-desktop service <install|uninstall|start|stop|restart|status> [flags]")
	}

	action := ""
	flagArgs := args
	if !strings.HasPrefix(args[0], "-") {
		action = strings.ToLower(strings.TrimSpace(args[0]))
		flagArgs = args[1:]
	}

	fs := flag.NewFlagSet("service", flag.ContinueOnError)
	svcName := fs.String("name", platform.DefaultServiceName, "Windows SCM service name")
	cfgPath := fs.String("c", "", "Path to client.toml configuration file")
	stateDir := fs.String("state-dir", "", "Path to client state/data directory")
	installDir := fs.String("install-dir", "", "Optional target installation directory for service executable")
	runAsDaemon := fs.Bool("daemon", true, "Run registered service with daemon subcommand")
	autoStart := fs.Bool("start", false, "Immediately start service after install")

	if err := fs.Parse(flagArgs); err != nil {
		return err
	}
	if action == "" && fs.NArg() > 0 {
		action = strings.ToLower(strings.TrimSpace(fs.Arg(0)))
	}
	if action == "" {
		return errors.New("missing service action (install|uninstall|start|stop|restart|status)")
	}

	svcMgr := platform.NewServiceManager()
	name := strings.TrimSpace(*svcName)
	if name == "" {
		name = platform.DefaultServiceName
	}

	switch action {
	case "install":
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

		if err := winsec.EnsurePrivateDir(resolvedState); err != nil {
			return fmt.Errorf("prepare state directory %s: %w", resolvedState, err)
		}

		binPath, err := prepareServiceBinary(strings.TrimSpace(*installDir))
		if err != nil {
			return err
		}

		updated, err := svcMgr.Install(platform.ServiceInstallOptions{
			Name:        name,
			BinaryPath:  binPath,
			ConfigPath:  resolvedCfg,
			StateDir:    resolvedState,
			RunAsDaemon: *runAsDaemon,
		})
		if err != nil {
			return err
		}
		if updated {
			fmt.Printf("Updated Windows service %s (%s)\n", name, binPath)
		} else {
			fmt.Printf("Installed Windows service %s (%s)\n", name, binPath)
		}
		if *autoStart {
			if err := svcMgr.Start(name); err != nil {
				return err
			}
			fmt.Printf("Started Windows service %s\n", name)
		}
		return nil

	case "uninstall":
		if err := svcMgr.Uninstall(name); err != nil {
			return err
		}
		fmt.Printf("Uninstalled Windows service %s\n", name)
		return nil

	case "start":
		if err := svcMgr.Start(name); err != nil {
			return err
		}
		fmt.Printf("Started Windows service %s\n", name)
		return nil

	case "stop":
		if err := svcMgr.Stop(name); err != nil {
			return err
		}
		fmt.Printf("Stopped Windows service %s\n", name)
		return nil

	case "restart":
		if err := svcMgr.Restart(name); err != nil {
			return err
		}
		fmt.Printf("Restarted Windows service %s\n", name)
		return nil

	case "status":
		st, err := svcMgr.Status(name)
		if err != nil {
			return err
		}
		fmt.Printf("Service: %s\nInstalled: %v\nState: %s\nPID: %d\nBinary: %s\nConfig: %s\nStateDir: %s\nElevated: %v\n",
			st.Name, st.Installed, st.State, st.PID, st.BinaryPath, st.ConfigPath, st.StateDir, st.Elevated)
		return nil

	default:
		return fmt.Errorf("unknown service action %q (expected install|uninstall|start|stop|restart|status)", action)
	}
}

func prepareServiceBinary(installDir string) (string, error) {
	curExe, err := os.Executable()
	if err != nil {
		return "", fmt.Errorf("resolve current executable: %w", err)
	}
	if eval, err := filepath.EvalSymlinks(curExe); err == nil {
		curExe = eval
	}
	if installDir == "" {
		return curExe, nil
	}

	targetPath := installDir
	if !strings.HasSuffix(strings.ToLower(targetPath), ".exe") {
		if err := os.MkdirAll(installDir, 0o755); err != nil {
			return "", fmt.Errorf("create install dir %s: %w", installDir, err)
		}
		targetPath = filepath.Join(installDir, filepath.Base(curExe))
	} else {
		if err := os.MkdirAll(filepath.Dir(targetPath), 0o755); err != nil {
			return "", fmt.Errorf("create install dir %s: %w", filepath.Dir(targetPath), err)
		}
	}

	cleanCur := filepath.Clean(curExe)
	cleanTarget := filepath.Clean(targetPath)
	if strings.EqualFold(cleanCur, cleanTarget) {
		return cleanTarget, nil
	}

	in, err := os.Open(cleanCur)
	if err != nil {
		return "", err
	}
	defer in.Close()

	tmp, err := os.CreateTemp(filepath.Dir(cleanTarget), ".opennofrp-install-*")
	if err != nil {
		return "", err
	}
	tmpPath := tmp.Name()
	defer os.Remove(tmpPath)

	if _, err := io.Copy(tmp, in); err != nil {
		_ = tmp.Close()
		return "", err
	}
	if err := tmp.Sync(); err != nil {
		_ = tmp.Close()
		return "", err
	}
	if err := tmp.Close(); err != nil {
		return "", err
	}
	_ = os.Chmod(tmpPath, 0o755)
	if err := os.Rename(tmpPath, cleanTarget); err != nil {
		return "", err
	}
	return cleanTarget, nil
}
