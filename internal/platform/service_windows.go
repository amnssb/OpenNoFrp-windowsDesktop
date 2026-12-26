//go:build windows

package platform

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"syscall"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/registry"
	"golang.org/x/sys/windows/svc"
	"golang.org/x/sys/windows/svc/mgr"
)

const (
	serviceControlTimeout         = 15 * time.Second
	servicePollInterval           = 250 * time.Millisecond
	servicePendingWaitHintMS      = 10000
	serviceStopCheckPointInterval = 2 * time.Second
	hkcuRunRegistryPath           = `Software\Microsoft\Windows\CurrentVersion\Run`
	seeMaskNoCloseProcess         = 0x00000040
)

var (
	svcShell32          = windows.NewLazySystemDLL("shell32.dll")
	procShellExecuteExW = svcShell32.NewProc("ShellExecuteExW")
)

type shellExecuteInfoW struct {
	cbSize       uint32
	fMask        uint32
	hwnd         windows.Handle
	lpVerb       *uint16
	lpFile       *uint16
	lpParameters *uint16
	lpDirectory  *uint16
	nShow        int32
	hInstApp     windows.Handle
	lpIDList     uintptr
	lpClass      *uint16
	hkeyClass    windows.Handle
	dwHotKey     uint32
	hIcon        windows.Handle
	hProcess     windows.Handle
}

type windowsServiceManager struct{}

// NewServiceManager returns the Windows SCM-backed ServiceManager implementation.
func NewServiceManager() ServiceManager {
	return &windowsServiceManager{}
}

func (m *windowsServiceManager) Status(name string) (ServiceStatus, error) {
	svcName := normalizeServiceName(name)
	status := ServiceStatus{
		Installed: false,
		Name:      svcName,
		State:     ServiceStateNotInstalled,
		Elevated:  m.IsElevated(),
		Platform:  runtime.GOOS,
	}

	hMgr, err := windows.OpenSCManager(nil, nil, windows.SC_MANAGER_CONNECT)
	if err != nil {
		return status, fmt.Errorf("connect Windows SCM: %w", err)
	}
	defer windows.CloseServiceHandle(hMgr)

	namePtr, err := windows.UTF16PtrFromString(svcName)
	if err != nil {
		return status, fmt.Errorf("invalid service name %q: %w", svcName, err)
	}

	canQueryConfig := true
	hSvc, err := windows.OpenService(hMgr, namePtr, windows.SERVICE_QUERY_STATUS|windows.SERVICE_QUERY_CONFIG)
	if err != nil {
		if errors.Is(err, windows.ERROR_SERVICE_DOES_NOT_EXIST) {
			return status, nil
		}
		if errors.Is(err, windows.ERROR_ACCESS_DENIED) {
			canQueryConfig = false
			hSvc, err = windows.OpenService(hMgr, namePtr, windows.SERVICE_QUERY_STATUS)
		}
		if err != nil {
			if errors.Is(err, windows.ERROR_SERVICE_DOES_NOT_EXIST) {
				return status, nil
			}
			return status, fmt.Errorf("open Windows service %s: %w", svcName, err)
		}
	}
	defer windows.CloseServiceHandle(hSvc)

	var raw windows.SERVICE_STATUS_PROCESS
	var needed uint32
	if err := windows.QueryServiceStatusEx(
		hSvc,
		windows.SC_STATUS_PROCESS_INFO,
		(*byte)(unsafe.Pointer(&raw)),
		uint32(unsafe.Sizeof(raw)),
		&needed,
	); err != nil {
		return status, fmt.Errorf("query Windows service %s status: %w", svcName, err)
	}

	status.Installed = true
	status.State = mapWin32ServiceState(svc.State(raw.CurrentState))
	status.PID = raw.ProcessId

	if canQueryConfig {
		if cfg, cfgErr := queryServiceConfigReadOnly(hSvc); cfgErr == nil {
			status.DisplayName = cfg.displayName
			status.Account = cfg.account
			status.StartType = cfg.startType
			exe, cfgPath, stateDir := ParseServiceBinaryArgs(cfg.binaryPathName)
			status.BinaryPath = exe
			status.ConfigPath = cfgPath
			status.StateDir = stateDir
		}
	}

	return status, nil
}

type readOnlyServiceConfig struct {
	displayName    string
	account        string
	startType      string
	binaryPathName string
}

func queryServiceConfigReadOnly(hSvc windows.Handle) (readOnlyServiceConfig, error) {
	n := uint32(4096)
	var buf []uint64
	for attempt := 0; attempt < 4; attempt++ {
		words := (uint64(n) + 7) / 8
		if words == 0 {
			words = 1
		}
		buf = make([]uint64, words)
		bufBytes := uint32(len(buf) * 8)
		var needed uint32
		err := windows.QueryServiceConfig(
			hSvc,
			(*windows.QUERY_SERVICE_CONFIG)(unsafe.Pointer(&buf[0])),
			bufBytes,
			&needed,
		)
		if err == nil {
			qsc := (*windows.QUERY_SERVICE_CONFIG)(unsafe.Pointer(&buf[0]))
			res := readOnlyServiceConfig{
				displayName:    windows.UTF16PtrToString(qsc.DisplayName),
				account:        windows.UTF16PtrToString(qsc.ServiceStartName),
				startType:      mapWin32StartType(qsc.StartType),
				binaryPathName: windows.UTF16PtrToString(qsc.BinaryPathName),
			}
			runtime.KeepAlive(buf)
			return res, nil
		}
		if !errors.Is(err, windows.ERROR_INSUFFICIENT_BUFFER) || needed <= bufBytes {
			return readOnlyServiceConfig{}, err
		}
		n = needed
	}
	return readOnlyServiceConfig{}, fmt.Errorf("query service config: buffer remained insufficient")
}

func mapWin32ServiceState(state svc.State) ServiceState {
	switch state {
	case svc.Stopped:
		return ServiceStateStopped
	case svc.StartPending:
		return ServiceStateStartPending
	case svc.Running:
		return ServiceStateRunning
	case svc.StopPending:
		return ServiceStateStopPending
	case svc.Paused:
		return ServiceStatePaused
	default:
		return ServiceStateUnknown
	}
}

func mapWin32StartType(startType uint32) string {
	switch startType {
	case windows.SERVICE_AUTO_START:
		return "automatic"
	case windows.SERVICE_DEMAND_START:
		return "manual"
	case windows.SERVICE_DISABLED:
		return "disabled"
	case windows.SERVICE_BOOT_START:
		return "boot"
	case windows.SERVICE_SYSTEM_START:
		return "system"
	default:
		return "unknown"
	}
}

func buildServiceBinaryPathName(execPath string, args ...string) string {
	cmd := syscall.EscapeArg(execPath)
	if !strings.HasPrefix(cmd, `"`) {
		cmd = `"` + cmd + `"`
	}
	for _, arg := range args {
		cmd += " " + syscall.EscapeArg(arg)
	}
	return cmd
}

func (m *windowsServiceManager) Install(opts ServiceInstallOptions) (bool, error) {
	svcName := normalizeServiceName(opts.Name)

	execPath := strings.TrimSpace(opts.BinaryPath)
	if execPath == "" {
		exe, err := os.Executable()
		if err != nil {
			return false, fmt.Errorf("resolve executable path: %w", err)
		}
		execPath = exe
	}
	if abs, err := filepath.Abs(execPath); err == nil {
		execPath = abs
	}

	normOpts := opts
	normOpts.Name = svcName
	normOpts.BinaryPath = execPath
	if cfg := strings.TrimSpace(normOpts.ConfigPath); cfg != "" {
		if abs, err := filepath.Abs(cfg); err == nil {
			normOpts.ConfigPath = abs
		} else {
			normOpts.ConfigPath = cfg
		}
	}
	if sd := strings.TrimSpace(normOpts.StateDir); sd != "" {
		if abs, err := filepath.Abs(sd); err == nil {
			normOpts.StateDir = abs
		} else {
			normOpts.StateDir = sd
		}
	}

	serviceArgs := BuildServiceArgs(normOpts)

	scm, err := mgr.Connect()
	if err != nil {
		return false, fmt.Errorf("connect Windows SCM (Administrator privileges required): %w", err)
	}
	defer scm.Disconnect()

	var (
		s       *mgr.Service
		updated bool
	)

	existing, openErr := scm.OpenService(svcName)
	if openErr == nil {
		s = existing
		updated = true
		defer s.Close()

		cfg, cfgErr := s.Config()
		if cfgErr != nil {
			return false, fmt.Errorf("read existing Windows service %s config: %w", svcName, cfgErr)
		}
		if cfg.ServiceType == 0 {
			cfg.ServiceType = windows.SERVICE_WIN32_OWN_PROCESS
		}
		if cfg.ErrorControl == 0 {
			cfg.ErrorControl = mgr.ErrorNormal
		}
		cfg.BinaryPathName = buildServiceBinaryPathName(execPath, serviceArgs...)
		cfg.DisplayName = defaultServiceDisplayName
		cfg.Description = defaultServiceDescription
		cfg.StartType = mgr.StartAutomatic
		// Clear account & password so ChangeServiceConfig preserves existing logon credentials.
		cfg.ServiceStartName = ""
		cfg.Password = ""
		if err := s.UpdateConfig(cfg); err != nil {
			return false, fmt.Errorf("update Windows service %s config: %w", svcName, err)
		}
	} else if !errors.Is(openErr, windows.ERROR_SERVICE_DOES_NOT_EXIST) {
		return false, fmt.Errorf("check Windows service %s: %w", svcName, openErr)
	} else {
		s, err = scm.CreateService(
			svcName,
			execPath,
			mgr.Config{
				DisplayName: defaultServiceDisplayName,
				Description: defaultServiceDescription,
				StartType:   mgr.StartAutomatic,
			},
			serviceArgs...,
		)
		if err != nil {
			return false, fmt.Errorf("create Windows service %s: %w", svcName, err)
		}
		defer s.Close()
	}

	recoveryActions := []mgr.RecoveryAction{
		{Type: mgr.ServiceRestart, Delay: 2 * time.Second},
		{Type: mgr.ServiceRestart, Delay: 5 * time.Second},
		{Type: mgr.ServiceRestart, Delay: 10 * time.Second},
	}
	if err := s.SetRecoveryActions(recoveryActions, 86400); err != nil {
		if !updated {
			if delErr := s.Delete(); delErr != nil {
				return false, errors.Join(
					fmt.Errorf("configure recovery actions for %s: %w", svcName, err),
					fmt.Errorf("cleanup partially created service %s: %w", svcName, delErr),
				)
			}
		}
		return false, fmt.Errorf("configure recovery actions for %s: %w", svcName, err)
	}
	_ = s.SetRecoveryActionsOnNonCrashFailures(true)
	return updated, nil
}

func (m *windowsServiceManager) Uninstall(name string) error {
	svcName := normalizeServiceName(name)
	scm, err := mgr.Connect()
	if err != nil {
		return fmt.Errorf("connect Windows SCM (Administrator privileges required): %w", err)
	}
	defer scm.Disconnect()

	s, err := scm.OpenService(svcName)
	if err != nil {
		return fmt.Errorf("open Windows service %s: %w", svcName, err)
	}
	defer s.Close()

	if err := waitStopService(s, svcName, serviceControlTimeout); err != nil {
		return err
	}
	if err := s.Delete(); err != nil {
		return fmt.Errorf("delete Windows service %s: %w", svcName, err)
	}
	return nil
}

func (m *windowsServiceManager) Start(name string) error {
	svcName := normalizeServiceName(name)
	scm, err := mgr.Connect()
	if err != nil {
		return fmt.Errorf("connect Windows SCM (Administrator privileges required): %w", err)
	}
	defer scm.Disconnect()

	s, err := scm.OpenService(svcName)
	if err != nil {
		return fmt.Errorf("open Windows service %s: %w", svcName, err)
	}
	defer s.Close()

	return startAndWaitService(s, svcName, serviceControlTimeout)
}

func (m *windowsServiceManager) Stop(name string) error {
	svcName := normalizeServiceName(name)
	scm, err := mgr.Connect()
	if err != nil {
		return fmt.Errorf("connect Windows SCM (Administrator privileges required): %w", err)
	}
	defer scm.Disconnect()

	s, err := scm.OpenService(svcName)
	if err != nil {
		return fmt.Errorf("open Windows service %s: %w", svcName, err)
	}
	defer s.Close()

	return waitStopService(s, svcName, serviceControlTimeout)
}

func (m *windowsServiceManager) Restart(name string) error {
	svcName := normalizeServiceName(name)
	scm, err := mgr.Connect()
	if err != nil {
		return fmt.Errorf("connect Windows SCM (Administrator privileges required): %w", err)
	}
	defer scm.Disconnect()

	s, err := scm.OpenService(svcName)
	if err != nil {
		return fmt.Errorf("open Windows service %s: %w", svcName, err)
	}
	defer s.Close()

	if err := waitStopService(s, svcName, serviceControlTimeout); err != nil {
		return err
	}
	return startAndWaitService(s, svcName, serviceControlTimeout)
}

func startAndWaitService(s *mgr.Service, name string, timeout time.Duration) error {
	status, err := s.Query()
	if err != nil {
		return fmt.Errorf("query service %s status: %w", name, err)
	}
	if status.State == svc.Running {
		return nil
	}

	if err := s.Start(); err != nil && !errors.Is(err, windows.ERROR_SERVICE_ALREADY_RUNNING) {
		return fmt.Errorf("start service %s: %w", name, err)
	}

	deadline := time.Now().Add(timeout)
	for {
		status, err = s.Query()
		if err != nil {
			return fmt.Errorf("query service %s startup status: %w", name, err)
		}
		if status.State == svc.Running {
			return nil
		}
		if status.State == svc.Stopped {
			return fmt.Errorf("service %s stopped immediately after start (win32_exit=%d, service_exit=%d)",
				name, status.Win32ExitCode, status.ServiceSpecificExitCode)
		}
		if time.Now().After(deadline) {
			return fmt.Errorf("timed out waiting for service %s to start (state=%s)",
				name, mapWin32ServiceState(status.State))
		}
		time.Sleep(servicePollInterval)
	}
}

func waitStopService(s *mgr.Service, name string, timeout time.Duration) error {
	deadline := time.Now().Add(timeout)
	stopSent := false
	for {
		status, err := s.Query()
		if err != nil {
			return fmt.Errorf("query service %s status: %w", name, err)
		}
		switch status.State {
		case svc.Stopped:
			return nil
		case svc.StopPending:
			stopSent = true
		case svc.StartPending, svc.ContinuePending, svc.PausePending:
			stopSent = false
		default:
			if !stopSent {
				if _, err := s.Control(svc.Stop); err != nil {
					if errors.Is(err, windows.ERROR_SERVICE_NOT_ACTIVE) {
						return nil
					}
					if !errors.Is(err, windows.ERROR_SERVICE_CANNOT_ACCEPT_CTRL) {
						return fmt.Errorf("send stop control to service %s: %w", name, err)
					}
				} else {
					stopSent = true
				}
			}
		}
		if time.Now().After(deadline) {
			return fmt.Errorf("timed out waiting for service %s to stop (state=%s)",
				name, mapWin32ServiceState(status.State))
		}
		time.Sleep(servicePollInterval)
	}
}

func (m *windowsServiceManager) IsElevated() bool {
	tok, err := windows.OpenCurrentProcessToken()
	if err != nil {
		return false
	}
	defer tok.Close()

	if tu, err := tok.GetTokenUser(); err == nil && tu != nil && tu.User.Sid != nil {
		if tu.User.Sid.IsWellKnown(windows.WinLocalSystemSid) {
			return true
		}
	}
	return tok.IsElevated()
}

func (m *windowsServiceManager) RunElevated(exe string, args []string) error {
	exe = strings.TrimSpace(exe)
	if exe == "" {
		return errors.New("executable path cannot be empty")
	}

	verbPtr, err := windows.UTF16PtrFromString("runas")
	if err != nil {
		return err
	}
	exePtr, err := windows.UTF16PtrFromString(exe)
	if err != nil {
		return err
	}

	var argsPtr *uint16
	if len(args) > 0 {
		escaped := make([]string, len(args))
		for i, a := range args {
			escaped[i] = syscall.EscapeArg(a)
		}
		argsPtr, err = windows.UTF16PtrFromString(strings.Join(escaped, " "))
		if err != nil {
			return err
		}
	}

	var cwdPtr *uint16
	if dir := filepath.Dir(exe); dir != "" && dir != "." {
		cwdPtr, _ = windows.UTF16PtrFromString(dir)
	}

	sei := shellExecuteInfoW{
		cbSize:       uint32(unsafe.Sizeof(shellExecuteInfoW{})),
		fMask:        seeMaskNoCloseProcess,
		lpVerb:       verbPtr,
		lpFile:       exePtr,
		lpParameters: argsPtr,
		lpDirectory:  cwdPtr,
		nShow:        windows.SW_SHOWNORMAL,
	}
	ok, _, callErr := procShellExecuteExW.Call(uintptr(unsafe.Pointer(&sei)))
	runtime.KeepAlive(verbPtr)
	runtime.KeepAlive(exePtr)
	runtime.KeepAlive(argsPtr)
	runtime.KeepAlive(cwdPtr)
	if ok == 0 {
		return fmt.Errorf("ShellExecuteExW runas %s: %w", exe, callErr)
	}
	if sei.hProcess == 0 {
		return nil
	}
	defer windows.CloseHandle(sei.hProcess)

	event, waitErr := windows.WaitForSingleObject(sei.hProcess, windows.INFINITE)
	if waitErr != nil {
		return fmt.Errorf("wait elevated process %s: %w", exe, waitErr)
	}
	if event != windows.WAIT_OBJECT_0 {
		return fmt.Errorf("wait elevated process %s returned state %d", exe, event)
	}

	var exitCode uint32
	if err := windows.GetExitCodeProcess(sei.hProcess, &exitCode); err != nil {
		return fmt.Errorf("query elevated process %s exit code: %w", exe, err)
	}
	if exitCode != 0 {
		return fmt.Errorf("elevated process %s exited with code %d", exe, exitCode)
	}
	return nil
}

func (m *windowsServiceManager) GetAutoStart(appName string) (bool, error) {
	appName = strings.TrimSpace(appName)
	if appName == "" {
		return false, errors.New("app name cannot be empty")
	}
	k, err := registry.OpenKey(registry.CURRENT_USER, hkcuRunRegistryPath, registry.QUERY_VALUE)
	if err != nil {
		if errors.Is(err, registry.ErrNotExist) {
			return false, nil
		}
		return false, fmt.Errorf("open HKCU Run key: %w", err)
	}
	defer k.Close()

	val, _, err := k.GetStringValue(appName)
	if err != nil {
		if errors.Is(err, registry.ErrNotExist) {
			return false, nil
		}
		return false, fmt.Errorf("read HKCU Run value %q: %w", appName, err)
	}
	return strings.TrimSpace(val) != "", nil
}

func (m *windowsServiceManager) SetAutoStart(appName, exePath string, args string, enable bool) error {
	appName = strings.TrimSpace(appName)
	if appName == "" {
		return errors.New("app name cannot be empty")
	}
	if !enable {
		k, err := registry.OpenKey(registry.CURRENT_USER, hkcuRunRegistryPath, registry.SET_VALUE)
		if err != nil {
			if errors.Is(err, registry.ErrNotExist) {
				return nil
			}
			return fmt.Errorf("open HKCU Run key: %w", err)
		}
		defer k.Close()
		if err := k.DeleteValue(appName); err != nil && !errors.Is(err, registry.ErrNotExist) {
			return fmt.Errorf("delete HKCU Run value %q: %w", appName, err)
		}
		return nil
	}

	cmdVal := formatAutoStartCommand(exePath, args)
	if cmdVal == "" {
		return errors.New("executable path cannot be empty when enabling auto-start")
	}

	k, _, err := registry.CreateKey(registry.CURRENT_USER, hkcuRunRegistryPath, registry.SET_VALUE)
	if err != nil {
		return fmt.Errorf("open/create HKCU Run key: %w", err)
	}
	defer k.Close()

	if err := k.SetStringValue(appName, cmdVal); err != nil {
		return fmt.Errorf("write HKCU Run value %q: %w", appName, err)
	}
	return nil
}

func (m *windowsServiceManager) OpenFolder(path string) error {
	cleaned := strings.TrimSpace(path)
	if cleaned == "" {
		return errors.New("folder path cannot be empty")
	}
	cleaned = filepath.Clean(cleaned)
	cmd := exec.Command("explorer.exe", cleaned)
	if err := cmd.Start(); err != nil {
		return fmt.Errorf("open folder %s: %w", cleaned, err)
	}
	if cmd.Process != nil {
		_ = cmd.Process.Release()
	}
	return nil
}

func (m *windowsServiceManager) OpenURL(rawURL string) error {
	validated, err := ValidateHTTPURL(rawURL)
	if err != nil {
		return err
	}
	verbPtr, err := windows.UTF16PtrFromString("open")
	if err != nil {
		return err
	}
	urlPtr, err := windows.UTF16PtrFromString(validated)
	if err != nil {
		return err
	}
	if err := windows.ShellExecute(0, verbPtr, urlPtr, nil, nil, windows.SW_SHOWNORMAL); err != nil {
		return fmt.Errorf("open URL %s: %w", validated, err)
	}
	return nil
}

// IsWindowsServiceProcess reports whether the current process was started by the Windows SCM.
func IsWindowsServiceProcess() bool {
	isSvc, err := svc.IsWindowsService()
	return err == nil && isSvc
}

// RunAsWindowsService runs runFn under the Windows Service Control Manager lifecycle,
// reporting StartPending, Running (after readyCh signals), and StopPending checkpoints.
func RunAsWindowsService(serviceName string, runFn func(ctx context.Context, readyCh chan<- struct{}) error) error {
	if runFn == nil {
		return errors.New("runFn cannot be nil")
	}
	return svc.Run(normalizeServiceName(serviceName), &windowsServiceHandler{runFn: runFn})
}

type windowsServiceHandler struct {
	runFn func(ctx context.Context, readyCh chan<- struct{}) error
}

func (h *windowsServiceHandler) Execute(_ []string, r <-chan svc.ChangeRequest, changes chan<- svc.Status) (bool, uint32) {
	const cmdsAccepted = svc.AcceptStop | svc.AcceptShutdown
	changes <- svc.Status{
		State:      svc.StartPending,
		CheckPoint: 1,
		WaitHint:   servicePendingWaitHintMS,
	}

	runCtx, cancel := context.WithCancel(context.Background())
	defer cancel()

	errCh := make(chan error, 1)
	readyCh := make(chan struct{}, 1)
	go func() {
		errCh <- h.runFn(runCtx, readyCh)
	}()

	waitStop := func() (bool, uint32) {
		checkPoint := uint32(1)
		changes <- svc.Status{
			State:      svc.StopPending,
			CheckPoint: checkPoint,
			WaitHint:   servicePendingWaitHintMS,
		}
		cancel()
		ticker := time.NewTicker(serviceStopCheckPointInterval)
		defer ticker.Stop()
		for {
			select {
			case err := <-errCh:
				if err != nil {
					return false, 1
				}
				return false, 0
			case <-ticker.C:
				checkPoint++
				changes <- svc.Status{
					State:      svc.StopPending,
					CheckPoint: checkPoint,
					WaitHint:   servicePendingWaitHintMS,
				}
			}
		}
	}

	// Wait for startup readiness while still responding to early SCM control requests.
	started := false
	for !started {
		select {
		case <-readyCh:
			changes <- svc.Status{State: svc.Running, Accepts: cmdsAccepted}
			started = true
		case err := <-errCh:
			if err != nil {
				return false, 1
			}
			return false, 0
		case c := <-r:
			switch c.Cmd {
			case svc.Interrogate:
				changes <- c.CurrentStatus
			case svc.Stop, svc.Shutdown:
				return waitStop()
			}
		}
	}

	for {
		select {
		case err := <-errCh:
			changes <- svc.Status{
				State:      svc.StopPending,
				CheckPoint: 1,
				WaitHint:   servicePendingWaitHintMS,
			}
			if err != nil {
				return false, 1
			}
			return false, 0
		case c := <-r:
			switch c.Cmd {
			case svc.Interrogate:
				changes <- c.CurrentStatus
			case svc.Stop, svc.Shutdown:
				return waitStop()
			}
		}
	}
}
