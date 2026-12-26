package app

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"opennofrp-windowsdesktop/internal/core/config"
	"opennofrp-windowsdesktop/internal/core/tempvpn"
	"opennofrp-windowsdesktop/internal/core/winsec"
)

type storedProfileMeta struct {
	ID               string `json:"id"`
	Name             string `json:"name"`
	ConfigPath       string `json:"config_path"`
	StateDir         string `json:"state_dir"`
	PanelURL         string `json:"panel_url,omitempty"`
	PanelAPIToken    string `json:"panel_api_token,omitempty"`
	PanelAPIReadOnly bool   `json:"panel_api_read_only,omitempty"`
}

type storedVPNLease struct {
	ID        string            `json:"id"`
	Label     string            `json:"label"`
	Config    tempvpn.Config    `json:"config"`
	Bookmarks []VPNPortBookmark `json:"bookmarks,omitempty"`
}

type desktopStoreFile struct {
	Preferences DesktopPreferences  `json:"preferences"`
	Profiles    []storedProfileMeta `json:"profiles"`
	VPNLeases   []storedVPNLease    `json:"vpn_leases"`
}

type cachedHydration struct {
	cfgExists  bool
	cfgMtime   time.Time
	credExists bool
	credMtime  time.Time
	pinExists  bool
	pinMtime   time.Time
	base       Profile
}

// DesktopStore persists desktop-only metadata (profiles index, UI preferences,
// Panel API bindings, and saved Temporary VPN leases) in an ACL-protected JSON
// file while keeping actual tunnel configuration in OpenNoFrp-compatible
// client.toml / client_credentials.toml / server-pin.toml files.
type DesktopStore struct {
	mu           sync.RWMutex
	baseDir      string
	path         string
	data         desktopStoreFile
	hydrateMu    sync.Mutex
	hydrateCache map[string]cachedHydration
}

// IsPortableMode reports whether portable.flag exists alongside the running executable.
func IsPortableMode() bool {
	exe, err := os.Executable()
	if err != nil || exe == "" {
		return false
	}
	flagPath := filepath.Join(filepath.Dir(exe), "portable.flag")
	info, err := os.Stat(flagPath)
	return err == nil && !info.IsDir()
}

// DefaultDesktopStoreDir returns the per-user directory for desktop UI metadata.
func DefaultDesktopStoreDir() string {
	if v := strings.TrimSpace(os.Getenv("OPENNOFRP_DESKTOP_DIR")); v != "" {
		return v
	}
	if IsPortableMode() {
		if exe, err := os.Executable(); err == nil && exe != "" {
			return filepath.Join(filepath.Dir(exe), "data")
		}
	}
	if custom := getCustomDataDirPreference(); custom != "" {
		return custom
	}
	if cfgDir, err := os.UserConfigDir(); err == nil && cfgDir != "" {
		return filepath.Join(cfgDir, "OpenNoFrp-windowsDesktop")
	}
	return filepath.Join(config.DefaultStateDir(), "desktop")
}

// OpenDesktopStore loads or initializes the desktop store in baseDir.
func OpenDesktopStore(baseDir string) (*DesktopStore, error) {
	if strings.TrimSpace(baseDir) == "" {
		baseDir = DefaultDesktopStoreDir()
	}
	if err := winsec.EnsurePrivateDir(baseDir); err != nil {
		return nil, fmt.Errorf("create desktop store dir: %w", err)
	}
	s := &DesktopStore{
		baseDir:      baseDir,
		path:         filepath.Join(baseDir, "desktop-state.json"),
		hydrateCache: make(map[string]cachedHydration),
		data: desktopStoreFile{
			Preferences: DesktopPreferences{
				Theme:         "system",
				Density:       "comfortable",
				AutoStartTray: false,
				CloseToTray:   true,
				PreferredMode: "auto",
			},
		},
	}
	if raw, err := os.ReadFile(s.path); err == nil {
		if err := json.Unmarshal(raw, &s.data); err != nil {
			return nil, fmt.Errorf("decode desktop state %s: %w", s.path, err)
		}
		for i := range s.data.Profiles {
			if tok := s.data.Profiles[i].PanelAPIToken; tok != "" {
				if plain, decErr := winsec.UnprotectString(tok); decErr == nil {
					s.data.Profiles[i].PanelAPIToken = plain
				}
			}
		}
		for i := range s.data.VPNLeases {
			if tok := s.data.VPNLeases[i].Config.Token; tok != "" {
				if plain, decErr := winsec.UnprotectString(tok); decErr == nil {
					s.data.VPNLeases[i].Config.Token = plain
				}
			}
		}
	} else if !os.IsNotExist(err) {
		return nil, err
	}
	s.normalizeDefaultsLocked()
	return s, nil
}

func (s *DesktopStore) normalizeDefaultsLocked() {
	if s.data.Preferences.Theme == "" {
		s.data.Preferences.Theme = "system"
	}
	if s.data.Preferences.Density == "" {
		s.data.Preferences.Density = "comfortable"
	}
	if s.data.Preferences.PreferredMode == "" {
		s.data.Preferences.PreferredMode = "auto"
	}
	if len(s.data.Profiles) == 0 {
		defaultCfgPath := config.DefaultConfigPath()
		defaultStateDir := config.DefaultStateDir()
		// In non-elevated portable use on Unix or custom dirs where DefaultConfigPath
		// isn't writable/present, keep a local fallback inside baseDir if default does not exist
		// or cannot be read due to permissions.
		if _, err := os.Stat(defaultCfgPath); os.IsNotExist(err) || errors.Is(err, os.ErrPermission) {
			defaultStateDir = filepath.Join(s.baseDir, "profiles", "default")
			defaultCfgPath = filepath.Join(defaultStateDir, "client.toml")
		}
		s.data.Profiles = []storedProfileMeta{{
			ID:         "default",
			Name:       "默认节点",
			ConfigPath: defaultCfgPath,
			StateDir:   defaultStateDir,
		}}
	}
	if s.data.Preferences.ActiveProfile == "" || s.findProfileLocked(s.data.Preferences.ActiveProfile) < 0 {
		s.data.Preferences.ActiveProfile = s.data.Profiles[0].ID
	}
}

func (s *DesktopStore) saveLocked() error {
	snapshot := desktopStoreFile{
		Preferences: s.data.Preferences,
		Profiles:    make([]storedProfileMeta, len(s.data.Profiles)),
		VPNLeases:   make([]storedVPNLease, len(s.data.VPNLeases)),
	}
	for i, p := range s.data.Profiles {
		if p.PanelAPIToken != "" {
			enc, err := winsec.ProtectString(p.PanelAPIToken)
			if err != nil {
				return fmt.Errorf("protect panel api token: %w", err)
			}
			p.PanelAPIToken = enc
		}
		snapshot.Profiles[i] = p
	}
	for i, l := range s.data.VPNLeases {
		if l.Config.Token != "" {
			enc, err := winsec.ProtectString(l.Config.Token)
			if err != nil {
				return fmt.Errorf("protect vpn lease token: %w", err)
			}
			l.Config.Token = enc
		}
		l.Config.Hosts = append([]string(nil), l.Config.Hosts...)
		l.Bookmarks = append([]VPNPortBookmark(nil), l.Bookmarks...)
		snapshot.VPNLeases[i] = l
	}

	raw, err := json.MarshalIndent(snapshot, "", "  ")
	if err != nil {
		return err
	}
	tmp, err := os.CreateTemp(s.baseDir, ".desktop-state-*")
	if err != nil {
		return err
	}
	tmpPath := tmp.Name()
	defer os.Remove(tmpPath)
	if _, err := tmp.Write(raw); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Sync(); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	if err := winsec.RestrictFile(tmpPath); err != nil {
		return fmt.Errorf("restrict temp desktop state: %w", err)
	}
	var renameErr error
	for attempt := 0; attempt < 5; attempt++ {
		renameErr = os.Rename(tmpPath, s.path)
		if renameErr == nil {
			break
		}
		time.Sleep(100 * time.Millisecond)
	}
	if renameErr != nil {
		return renameErr
	}
	if err := winsec.RestrictFile(s.path); err != nil {
		return fmt.Errorf("restrict desktop state: %w", err)
	}
	return nil
}

func (s *DesktopStore) findProfileLocked(id string) int {
	for i, p := range s.data.Profiles {
		if p.ID == id {
			return i
		}
	}
	return -1
}

// GetPreferences returns a copy of desktop preferences.
func (s *DesktopStore) GetPreferences() DesktopPreferences {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.data.Preferences
}

// SavePreferences persists updated desktop preferences.
func (s *DesktopStore) SavePreferences(prefs DesktopPreferences) (DesktopPreferences, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if prefs.Theme == "" {
		prefs.Theme = "system"
	}
	if prefs.Density == "" {
		prefs.Density = "comfortable"
	}
	if prefs.PreferredMode == "" {
		prefs.PreferredMode = "auto"
	}
	if prefs.ActiveProfile == "" {
		prefs.ActiveProfile = s.data.Preferences.ActiveProfile
	}
	s.data.Preferences = prefs
	s.normalizeDefaultsLocked()
	if err := s.saveLocked(); err != nil {
		return DesktopPreferences{}, err
	}
	return s.data.Preferences, nil
}

// ListProfiles hydrates all saved profiles with their client.toml / credentials state.
func (s *DesktopStore) ListProfiles() []Profile {
	s.mu.RLock()
	metas := append([]storedProfileMeta(nil), s.data.Profiles...)
	s.mu.RUnlock()

	out := make([]Profile, 0, len(metas))
	for _, m := range metas {
		out = append(out, s.hydrateProfile(m))
	}
	return out
}

// ActiveProfile returns the active profile view and raw metadata (including panel token).
func (s *DesktopStore) ActiveProfile() (Profile, storedProfileMeta) {
	s.mu.RLock()
	idx := s.findProfileLocked(s.data.Preferences.ActiveProfile)
	if idx < 0 {
		idx = 0
	}
	meta := s.data.Profiles[idx]
	s.mu.RUnlock()
	return s.hydrateProfile(meta), meta
}

// GetProfile returns a hydrated profile and its stored metadata by ID.
func (s *DesktopStore) GetProfile(id string) (Profile, storedProfileMeta, bool) {
	s.mu.RLock()
	idx := s.findProfileLocked(id)
	if idx < 0 {
		s.mu.RUnlock()
		return Profile{}, storedProfileMeta{}, false
	}
	meta := s.data.Profiles[idx]
	s.mu.RUnlock()
	return s.hydrateProfile(meta), meta, true
}

// SetActiveProfile switches the active profile ID.
func (s *DesktopStore) SetActiveProfile(id string) (Profile, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	idx := s.findProfileLocked(id)
	if idx < 0 {
		return Profile{}, fmt.Errorf("未找到配置档案 %q", id)
	}
	s.data.Preferences.ActiveProfile = id
	if err := s.saveLocked(); err != nil {
		return Profile{}, err
	}
	return s.hydrateProfile(s.data.Profiles[idx]), nil
}

// SaveProfile creates or updates a profile and writes its OpenNoFrp client.toml.
func (s *DesktopStore) SaveProfile(req ProfileUpdateRequest) (Profile, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	name := strings.TrimSpace(req.Name)
	if name == "" {
		name = strings.TrimSpace(req.ServerAddr)
	}
	if name == "" {
		name = "未命名节点"
	}

	id := strings.TrimSpace(req.ID)
	idx := -1
	if id != "" {
		idx = s.findProfileLocked(id)
	}
	if id == "" {
		id = "prof_" + randomShortID(6)
	}

	var meta storedProfileMeta
	if idx >= 0 {
		meta = s.data.Profiles[idx]
	} else {
		stateDir := strings.TrimSpace(req.StateDir)
		cfgPath := strings.TrimSpace(req.ConfigPath)
		if stateDir == "" && cfgPath != "" {
			stateDir = filepath.Dir(cfgPath)
		}
		if stateDir == "" {
			stateDir = filepath.Join(s.baseDir, "profiles", id)
		}
		if cfgPath == "" {
			cfgPath = filepath.Join(stateDir, "client.toml")
		}
		meta = storedProfileMeta{
			ID:         id,
			ConfigPath: cfgPath,
			StateDir:   stateDir,
		}
	}

	meta.Name = name
	if v := strings.TrimSpace(req.ConfigPath); v != "" {
		meta.ConfigPath = v
	}
	if v := strings.TrimSpace(req.StateDir); v != "" {
		meta.StateDir = v
	}
	if meta.StateDir == "" && meta.ConfigPath != "" {
		meta.StateDir = filepath.Dir(meta.ConfigPath)
	}
	if req.ClearPanel {
		meta.PanelURL = ""
		meta.PanelAPIToken = ""
		meta.PanelAPIReadOnly = false
	} else {
		if u := strings.TrimSpace(req.PanelURL); u != "" {
			meta.PanelURL = u
		}
		if tok := strings.TrimSpace(req.PanelAPIToken); tok != "" {
			meta.PanelAPIToken = tok
		}
	}
	if meta.PanelURL == "" {
		meta.PanelAPIToken = ""
		meta.PanelAPIReadOnly = false
	}

	// Load existing client.toml so we preserve token/log.file when not overwritten.
	existingCfg, loadErr := config.Load(meta.ConfigPath)
	if loadErr != nil && !errors.Is(loadErr, os.ErrNotExist) {
		return Profile{}, fmt.Errorf("load existing client.toml: %w", loadErr)
	}
	cfg := &config.Config{}
	if existingCfg != nil {
		*cfg = *existingCfg
		addrChanged := strings.TrimSpace(req.ServerAddr) != "" && !strings.EqualFold(strings.TrimSpace(existingCfg.Server.Addr), strings.TrimSpace(req.ServerAddr))
		portChanged := req.ServerPort > 0 && req.ServerPort <= 65535 && existingCfg.Server.Port != req.ServerPort
		if addrChanged || portChanged {
			_ = os.Remove(config.ServerPinPath(meta.ConfigPath))
		}
	}
	if addr := strings.TrimSpace(req.ServerAddr); addr != "" {
		cfg.Server.Addr = addr
	}
	if req.ServerPort > 0 && req.ServerPort <= 65535 {
		cfg.Server.Port = req.ServerPort
	} else if cfg.Server.Port <= 0 {
		cfg.Server.Port = 17000
	}
	if tok := strings.TrimSpace(req.Token); tok != "" {
		cfg.Server.Token = tok
	}
	cfg.Server.Fingerprint = strings.TrimSpace(req.Fingerprint)
	cfg.Server.StrictSourceIP = req.StrictSourceIP
	if req.HeartbeatSeconds > 0 {
		cfg.Server.HeartbeatIntervalSeconds = req.HeartbeatSeconds
	} else if cfg.Server.HeartbeatIntervalSeconds <= 0 {
		cfg.Server.HeartbeatIntervalSeconds = 10
	}
	if req.ReconnectMinSec > 0 {
		cfg.Server.ReconnectMinSeconds = req.ReconnectMinSec
	} else if cfg.Server.ReconnectMinSeconds <= 0 {
		cfg.Server.ReconnectMinSeconds = 1
	}
	if req.ReconnectMaxSec > 0 {
		cfg.Server.ReconnectMaxSeconds = req.ReconnectMaxSec
	} else if cfg.Server.ReconnectMaxSeconds <= 0 {
		cfg.Server.ReconnectMaxSeconds = 60
	}
	if lvl := strings.TrimSpace(req.LogLevel); lvl != "" {
		cfg.Log.Level = lvl
	} else if cfg.Log.Level == "" {
		cfg.Log.Level = "info"
	}

	if cfg.Server.Addr != "" {
		if err := winsec.EnsurePrivateDir(filepath.Dir(meta.ConfigPath)); err != nil {
			return Profile{}, fmt.Errorf("create config dir: %w", err)
		}
		if err := config.Save(meta.ConfigPath, cfg); err != nil {
			return Profile{}, fmt.Errorf("save client.toml: %w", err)
		}
	}

	if idx >= 0 {
		s.data.Profiles[idx] = meta
	} else {
		s.data.Profiles = append(s.data.Profiles, meta)
	}
	if err := s.saveLocked(); err != nil {
		return Profile{}, err
	}
	s.invalidateHydrateCache(meta.ConfigPath)
	return s.hydrateProfile(meta), nil
}

// UpdatePanelReadOnly caches whether the active profile's API token is read-only.
func (s *DesktopStore) UpdatePanelReadOnly(profileID string, readOnly bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if idx := s.findProfileLocked(profileID); idx >= 0 {
		s.data.Profiles[idx].PanelAPIReadOnly = readOnly
		_ = s.saveLocked()
	}
}

// DeleteProfile removes a saved profile metadata entry (keeps client.toml on disk for safety).
func (s *DesktopStore) DeleteProfile(id string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if len(s.data.Profiles) <= 1 {
		return errors.New("至少需保留一个配置档案")
	}
	idx := s.findProfileLocked(id)
	if idx < 0 {
		return fmt.Errorf("未找到配置档案 %q", id)
	}
	s.data.Profiles = append(s.data.Profiles[:idx], s.data.Profiles[idx+1:]...)
	if s.data.Preferences.ActiveProfile == id {
		s.data.Preferences.ActiveProfile = s.data.Profiles[0].ID
	}
	if len(s.data.Preferences.EnabledProfiles) > 0 {
		filtered := make([]string, 0, len(s.data.Preferences.EnabledProfiles))
		for _, pid := range s.data.Preferences.EnabledProfiles {
			if pid != id {
				filtered = append(filtered, pid)
			}
		}
		s.data.Preferences.EnabledProfiles = filtered
	}
	return s.saveLocked()
}

// --- Temporary VPN Lease Store ---

func defaultVPNBookmarks() []VPNPortBookmark {
	return []VPNPortBookmark{
		{Label: "Web 调试服务", Port: 8080, Protocol: "http"},
		{Label: "SSH 终端", Port: 22, Protocol: "ssh"},
		{Label: "远程桌面 RDP", Port: 3389, Protocol: "rdp"},
		{Label: "PostgreSQL", Port: 5432, Protocol: "tcp"},
	}
}

// ListVPNLeases returns all saved temporary VPN leases with masked tokens.
func (s *DesktopStore) ListVPNLeases() []VPNLeaseEntry {
	s.mu.RLock()
	defer s.mu.RUnlock()
	now := time.Now().Unix()
	out := make([]VPNLeaseEntry, 0, len(s.data.VPNLeases))
	for _, l := range s.data.VPNLeases {
		out = append(out, toVPNLeaseEntry(l, now))
	}
	return out
}

// GetVPNLeaseConfig fetches the raw tempvpn.Config for connecting.
func (s *DesktopStore) GetVPNLeaseConfig(id string) (storedVPNLease, bool) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	for _, l := range s.data.VPNLeases {
		if l.ID == id {
			return l, true
		}
	}
	return storedVPNLease{}, false
}

// ImportVPNLease stores a validated temporary VPN config.
func (s *DesktopStore) ImportVPNLease(label string, cfg tempvpn.Config) (VPNLeaseEntry, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	label = strings.TrimSpace(label)
	if label == "" {
		label = "临时 VPN (" + cfg.Server + ")"
	}
	lease := storedVPNLease{
		ID:        "vpn_" + randomShortID(6),
		Label:     label,
		Config:    cfg,
		Bookmarks: defaultVPNBookmarks(),
	}
	// Prepend newest first
	s.data.VPNLeases = append([]storedVPNLease{lease}, s.data.VPNLeases...)
	if err := s.saveLocked(); err != nil {
		return VPNLeaseEntry{}, err
	}
	return toVPNLeaseEntry(lease, time.Now().Unix()), nil
}

// DeleteVPNLease deletes a saved lease by ID.
func (s *DesktopStore) DeleteVPNLease(id string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	for i, l := range s.data.VPNLeases {
		if l.ID == id {
			s.data.VPNLeases = append(s.data.VPNLeases[:i], s.data.VPNLeases[i+1:]...)
			return s.saveLocked()
		}
	}
	return fmt.Errorf("未找到临时 VPN 配置 %q", id)
}

// UpdateVPNLeaseHosts validates and updates the HOST aliases of a saved lease.
func (s *DesktopStore) UpdateVPNLeaseHosts(id string, hosts []string) (VPNLeaseEntry, error) {
	norm, err := tempvpn.NormalizeHosts(hosts)
	if err != nil {
		return VPNLeaseEntry{}, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	for i, l := range s.data.VPNLeases {
		if l.ID == id {
			s.data.VPNLeases[i].Config.Hosts = norm
			if err := s.saveLocked(); err != nil {
				return VPNLeaseEntry{}, err
			}
			return toVPNLeaseEntry(s.data.VPNLeases[i], time.Now().Unix()), nil
		}
	}
	return VPNLeaseEntry{}, fmt.Errorf("未找到临时 VPN 配置 %q", id)
}

// AddVPNBookmark appends a custom port bookmark to a saved lease.
func (s *DesktopStore) AddVPNBookmark(leaseID string, bm VPNPortBookmark) (VPNLeaseEntry, error) {
	if bm.Port == 0 {
		return VPNLeaseEntry{}, errors.New("端口号必须为 1-65535")
	}
	bm.Label = strings.TrimSpace(bm.Label)
	if bm.Label == "" {
		bm.Label = fmt.Sprintf("端口 %d", bm.Port)
	}
	if bm.Protocol == "" {
		bm.Protocol = "tcp"
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	for i, l := range s.data.VPNLeases {
		if l.ID == leaseID {
			s.data.VPNLeases[i].Bookmarks = append(s.data.VPNLeases[i].Bookmarks, bm)
			if err := s.saveLocked(); err != nil {
				return VPNLeaseEntry{}, err
			}
			return toVPNLeaseEntry(s.data.VPNLeases[i], time.Now().Unix()), nil
		}
	}
	return VPNLeaseEntry{}, fmt.Errorf("未找到临时 VPN 配置 %q", leaseID)
}

// DeleteVPNBookmark removes a port bookmark matching port from a saved lease.
func (s *DesktopStore) DeleteVPNBookmark(leaseID string, port int) error {
	if port <= 0 || port > 65535 {
		return errors.New("端口号必须为 1-65535")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	for i, l := range s.data.VPNLeases {
		if l.ID == leaseID {
			filtered := make([]VPNPortBookmark, 0, len(l.Bookmarks))
			removed := false
			for _, bm := range l.Bookmarks {
				if int(bm.Port) == port {
					removed = true
					continue
				}
				filtered = append(filtered, bm)
			}
			if !removed {
				return fmt.Errorf("未找到端口 %d 的书签", port)
			}
			s.data.VPNLeases[i].Bookmarks = filtered
			return s.saveLocked()
		}
	}
	return fmt.Errorf("未找到临时 VPN 配置 %q", leaseID)
}

// FindStoredPanelToken looks up a stored Panel API token matching panelURL across saved profiles.
func (s *DesktopStore) FindStoredPanelToken(panelURL string) string {
	normTarget, err := normalizePanelURL(panelURL)
	if err != nil {
		return ""
	}
	s.mu.RLock()
	defer s.mu.RUnlock()

	if idx := s.findProfileLocked(s.data.Preferences.ActiveProfile); idx >= 0 {
		m := s.data.Profiles[idx]
		if m.PanelAPIToken != "" {
			if normSaved, err := normalizePanelURL(m.PanelURL); err == nil && strings.EqualFold(normTarget, normSaved) {
				return m.PanelAPIToken
			}
		}
	}
	for _, m := range s.data.Profiles {
		if m.PanelAPIToken == "" {
			continue
		}
		if normSaved, err := normalizePanelURL(m.PanelURL); err == nil && strings.EqualFold(normTarget, normSaved) {
			return m.PanelAPIToken
		}
	}
	return ""
}

func statMtime(path string) (bool, time.Time) {
	if strings.TrimSpace(path) == "" {
		return false, time.Time{}
	}
	info, err := os.Stat(path)
	if err != nil {
		return false, time.Time{}
	}
	return true, info.ModTime()
}

func (s *DesktopStore) invalidateHydrateCache(configPath string) {
	if s.hydrateCache == nil {
		return
	}
	s.hydrateMu.Lock()
	delete(s.hydrateCache, configPath)
	s.hydrateMu.Unlock()
}

func (s *DesktopStore) hydrateProfile(m storedProfileMeta) Profile {
	p := Profile{
		ID:               m.ID,
		Name:             m.Name,
		ServerPort:       17000,
		HeartbeatSeconds: 10,
		ReconnectMinSec:  1,
		ReconnectMaxSec:  60,
		LogLevel:         "info",
		ConfigPath:       m.ConfigPath,
		StateDir:         m.StateDir,
		PanelURL:         m.PanelURL,
		HasPanelAPIToken: strings.TrimSpace(m.PanelAPIToken) != "",
		PanelAPIReadOnly: m.PanelAPIReadOnly,
	}

	credPath := config.CredentialsPath(m.ConfigPath)
	pinPath := config.ServerPinPath(m.ConfigPath)

	cfgExists, cfgMtime := statMtime(m.ConfigPath)
	credExists, credMtime := statMtime(credPath)
	pinExists, pinMtime := statMtime(pinPath)

	if s.hydrateCache != nil {
		s.hydrateMu.Lock()
		cached, ok := s.hydrateCache[m.ConfigPath]
		s.hydrateMu.Unlock()
		if ok &&
			cached.cfgExists == cfgExists && cached.cfgMtime.Equal(cfgMtime) &&
			cached.credExists == credExists && cached.credMtime.Equal(credMtime) &&
			cached.pinExists == pinExists && cached.pinMtime.Equal(pinMtime) {
			p.ServerAddr = cached.base.ServerAddr
			p.ServerPort = cached.base.ServerPort
			p.Fingerprint = cached.base.Fingerprint
			p.HasToken = cached.base.HasToken
			p.HasCredentials = cached.base.HasCredentials
			p.ClientID = cached.base.ClientID
			p.StrictSourceIP = cached.base.StrictSourceIP
			p.HeartbeatSeconds = cached.base.HeartbeatSeconds
			p.ReconnectMinSec = cached.base.ReconnectMinSec
			p.ReconnectMaxSec = cached.base.ReconnectMaxSec
			p.LogLevel = cached.base.LogLevel
			return p
		}
	}

	if cfg, err := config.Load(m.ConfigPath); err == nil {
		p.ServerAddr = cfg.Server.Addr
		p.ServerPort = cfg.Server.Port
		p.Fingerprint = cfg.Server.Fingerprint
		p.HasToken = strings.TrimSpace(cfg.Server.Token) != ""
		p.StrictSourceIP = cfg.Server.StrictSourceIP
		p.HeartbeatSeconds = cfg.Server.HeartbeatIntervalSeconds
		p.ReconnectMinSec = cfg.Server.ReconnectMinSeconds
		p.ReconnectMaxSec = cfg.Server.ReconnectMaxSeconds
		p.LogLevel = cfg.Log.Level
	}
	if creds, err := config.LoadCredentials(credPath); err == nil && creds != nil {
		p.HasCredentials = true
		p.ClientID = creds.ClientID
		if p.Fingerprint == "" && creds.Fingerprint != "" {
			p.Fingerprint = creds.Fingerprint
		}
	}
	if p.Fingerprint == "" {
		if pin, err := config.LoadServerPin(pinPath); err == nil && pin.Fingerprint != "" {
			p.Fingerprint = pin.Fingerprint
		}
	}

	if s.hydrateCache != nil {
		s.hydrateMu.Lock()
		s.hydrateCache[m.ConfigPath] = cachedHydration{
			cfgExists:  cfgExists,
			cfgMtime:   cfgMtime,
			credExists: credExists,
			credMtime:  credMtime,
			pinExists:  pinExists,
			pinMtime:   pinMtime,
			base:       p,
		}
		s.hydrateMu.Unlock()
	}
	return p
}

func toVPNLeaseEntry(l storedVPNLease, nowUnix int64) VPNLeaseEntry {
	preview := "onfr_vpn_••••"
	if len(l.Config.Token) > 13 {
		preview = l.Config.Token[:13] + "••••"
	}
	hosts := append([]string(nil), l.Config.Hosts...)
	if hosts == nil {
		hosts = []string{}
	}
	bms := append([]VPNPortBookmark(nil), l.Bookmarks...)
	if bms == nil {
		bms = defaultVPNBookmarks()
	}
	return VPNLeaseEntry{
		ID:           l.ID,
		Label:        l.Label,
		Server:       l.Config.Server,
		Fingerprint:  l.Config.Fingerprint,
		TokenPreview: preview,
		ExpiresAt:    l.Config.ExpiresAt,
		Hosts:        hosts,
		Expired:      l.Config.ExpiresAt <= nowUnix,
		Bookmarks:    bms,
	}
}

func randomShortID(bytesLen int) string {
	b := make([]byte, bytesLen)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}
