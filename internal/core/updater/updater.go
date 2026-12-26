// Package updater 负责检查 GitHub Releases 最新版本并支持在线一键自更新 (Self-Update)。
package updater

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"time"

	"opennofrp-windowsdesktop/internal/core/version"
)

const (
	GitHubRepo = "amnssb/OpenNoFrp-windowsDesktop"

	WindowsClientServiceName = "OpenNoFrpClient"
	WindowsServerServiceName = "OpenNoFrpServer"
)

var (
	githubAPIBaseURL         = "https://api.github.com"
	githubWebBaseURL         = "https://github.com"
	envProxyFunc             = http.ProxyFromEnvironment
	windowsProxyConfigReader = readWindowsProxyConfig
)

func configuredMirrorPrefix() string {
	return strings.TrimSpace(os.Getenv("OPENNOFRP_UPDATE_MIRROR"))
}

func systemProxyFunc(req *http.Request) (*url.URL, error) {
	if req == nil || req.URL == nil {
		return nil, nil
	}
	if u, err := envProxyFunc(req); err != nil || u != nil {
		return u, err
	}
	enabled, proxyServer, proxyOverride := windowsProxyConfigReader()
	if !enabled || strings.TrimSpace(proxyServer) == "" {
		return nil, nil
	}
	return resolveWindowsProxyURL(req.URL, proxyServer, proxyOverride)
}

func resolveWindowsProxyURL(target *url.URL, proxyServer, proxyOverride string) (*url.URL, error) {
	if target == nil {
		return nil, nil
	}
	if shouldBypassProxy(target.Hostname(), proxyOverride) {
		return nil, nil
	}
	proxyServer = strings.TrimSpace(proxyServer)
	if proxyServer == "" {
		return nil, nil
	}

	var rawProxy string
	defaultScheme := "http"
	if strings.Contains(proxyServer, "=") {
		byScheme := make(map[string]string)
		for _, entry := range strings.Split(proxyServer, ";") {
			entry = strings.TrimSpace(entry)
			if entry == "" {
				continue
			}
			k, v, ok := strings.Cut(entry, "=")
			if !ok {
				continue
			}
			k = strings.ToLower(strings.TrimSpace(k))
			v = strings.TrimSpace(v)
			if k != "" && v != "" {
				byScheme[k] = v
			}
		}
		scheme := strings.ToLower(target.Scheme)
		if v, ok := byScheme[scheme]; ok {
			rawProxy = v
		} else if v, ok := byScheme["socks"]; ok {
			rawProxy = v
			defaultScheme = "socks5"
		}
	} else {
		rawProxy = proxyServer
	}

	rawProxy = strings.TrimSpace(rawProxy)
	if rawProxy == "" {
		return nil, nil
	}
	if !strings.Contains(rawProxy, "://") {
		rawProxy = defaultScheme + "://" + rawProxy
	}
	return url.Parse(rawProxy)
}

func shouldBypassProxy(host, proxyOverride string) bool {
	if host == "" || strings.TrimSpace(proxyOverride) == "" {
		return false
	}
	host = strings.Trim(host, "[]")
	for _, entry := range strings.Split(proxyOverride, ";") {
		pattern := strings.TrimSpace(entry)
		if pattern == "" {
			continue
		}
		if strings.EqualFold(pattern, "<local>") {
			if !strings.Contains(host, ".") || strings.EqualFold(host, "localhost") {
				return true
			}
			if ip := net.ParseIP(host); ip != nil && ip.IsLoopback() {
				return true
			}
			continue
		}
		if matchProxyOverridePattern(host, pattern) {
			return true
		}
	}
	return false
}

func matchProxyOverridePattern(host, pattern string) bool {
	pattern = strings.TrimSpace(pattern)
	if idx := strings.Index(pattern, "://"); idx != -1 {
		pattern = pattern[idx+3:]
	}
	if h, _, err := net.SplitHostPort(pattern); err == nil {
		pattern = h
	}
	pattern = strings.Trim(pattern, "[]")
	if pattern == "" {
		return false
	}
	if !strings.Contains(pattern, "*") {
		return strings.EqualFold(host, pattern)
	}
	parts := strings.Split(strings.ToLower(pattern), "*")
	lowerHost := strings.ToLower(host)
	if !strings.HasPrefix(lowerHost, parts[0]) {
		return false
	}
	rest := lowerHost[len(parts[0]):]
	for i := 1; i < len(parts)-1; i++ {
		if parts[i] == "" {
			continue
		}
		idx := strings.Index(rest, parts[i])
		if idx < 0 {
			return false
		}
		rest = rest[idx+len(parts[i]):]
	}
	return strings.HasSuffix(rest, parts[len(parts)-1])
}

func hasProxyForURL(rawURL string) bool {
	u, err := url.Parse(rawURL)
	if err != nil {
		return false
	}
	proxyURL, err := systemProxyFunc(&http.Request{URL: u})
	return err == nil && proxyURL != nil
}

func newHTTPClient(timeout time.Duration, useSystemProxy bool) *http.Client {
	dialer := &net.Dialer{
		Timeout:   12 * time.Second,
		KeepAlive: 30 * time.Second,
	}
	tr := &http.Transport{
		DialContext:           dialer.DialContext,
		TLSHandshakeTimeout:   15 * time.Second,
		ResponseHeaderTimeout: 20 * time.Second,
		ForceAttemptHTTP2:     true,
		MaxIdleConns:          10,
		IdleConnTimeout:       30 * time.Second,
	}
	if useSystemProxy {
		tr.Proxy = systemProxyFunc
	}
	return &http.Client{
		Timeout:   timeout,
		Transport: tr,
	}
}

// WindowsServiceName returns the standard Windows SCM service name for the
// given OpenNoFrp component, or "" if the component does not map to a managed
// Windows service.
func WindowsServiceName(componentName string) string {
	switch componentName {
	case "opennofrp-client", "opennofrp-desktop":
		return WindowsClientServiceName
	case "opennofrp-server":
		return WindowsServerServiceName
	default:
		return ""
	}
}

// ReleaseAsset 代表 GitHub Release 中的一个二进制资源文件
type ReleaseAsset struct {
	Name               string `json:"name"`
	BrowserDownloadURL string `json:"browser_download_url"`
	Size               int64  `json:"size"`
}

// GitHubRelease 代表 GitHub API 返回的 Release 结构
type GitHubRelease struct {
	TagName     string         `json:"tag_name"`
	Name        string         `json:"name"`
	Body        string         `json:"body"`
	PublishedAt time.Time      `json:"published_at"`
	HTMLURL     string         `json:"html_url"`
	Assets      []ReleaseAsset `json:"assets"`
}

// UpdateInfo 汇总后的更新检测结果
type UpdateInfo struct {
	CurrentVersion string    `json:"current_version"`
	LatestVersion  string    `json:"latest_version"`
	HasUpdate      bool      `json:"has_update"`
	ReleaseNotes   string    `json:"release_notes"`
	ReleaseURL     string    `json:"release_url"`
	PublishedAt    time.Time `json:"published_at"`
	DownloadURL    string    `json:"download_url"`
	AssetName      string    `json:"asset_name"`
}

// CheckUpdate 查询 GitHub API 获取最新版本信息
func CheckUpdate(ctx context.Context, currentVersion string) (*UpdateInfo, error) {
	rel, err := fetchLatestRelease(ctx)
	if err != nil {
		return nil, err
	}

	latestTag := strings.TrimSpace(rel.TagName)
	hasUpdate := compareVersions(currentVersion, latestTag)

	info := &UpdateInfo{
		CurrentVersion: currentVersion,
		LatestVersion:  latestTag,
		HasUpdate:      hasUpdate,
		ReleaseNotes:   rel.Body,
		ReleaseURL:     rel.HTMLURL,
		PublishedAt:    rel.PublishedAt,
	}

	return info, nil
}

func fetchLatestRelease(ctx context.Context) (*GitHubRelease, error) {
	apiURL := fmt.Sprintf("%s/repos/%s/releases/latest", githubAPIBaseURL, GitHubRepo)

	tryAPI := func(useProxy bool) (*GitHubRelease, error) {
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, apiURL, nil)
		if err != nil {
			return nil, fmt.Errorf("updater: 创建请求失败: %w", err)
		}
		req.Header.Set("User-Agent", "OpenNoFrp-Updater/"+version.Version)
		req.Header.Set("Accept", "application/vnd.github.v3+json")

		client := newHTTPClient(15*time.Second, useProxy)
		resp, err := client.Do(req)
		if err != nil {
			return nil, fmt.Errorf("updater: 请求 GitHub API 失败: %w", err)
		}
		defer resp.Body.Close()

		if resp.StatusCode == http.StatusNotFound {
			return nil, &httpStatusError{StatusCode: resp.StatusCode, URL: apiURL}
		}
		if resp.StatusCode != http.StatusOK {
			body, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
			return nil, fmt.Errorf("updater: %w (%s)", &httpStatusError{StatusCode: resp.StatusCode, URL: apiURL}, strings.TrimSpace(string(body)))
		}

		var rel GitHubRelease
		if err := json.NewDecoder(io.LimitReader(resp.Body, 2<<20)).Decode(&rel); err != nil {
			return nil, fmt.Errorf("updater: 解析 Release JSON 失败: %w", err)
		}
		return &rel, nil
	}

	var apiErr error
	if hasProxyForURL(apiURL) {
		rel, err := tryAPI(true)
		if err == nil {
			return rel, nil
		}
		if isHTTPNotFound(err) {
			return nil, fmt.Errorf("updater: 尚未找到任何已发布的 Release")
		}
		apiErr = err
	}

	rel, err := tryAPI(false)
	if err == nil {
		return rel, nil
	}
	if isHTTPNotFound(err) {
		return nil, fmt.Errorf("updater: 尚未找到任何已发布的 Release")
	}
	if apiErr == nil {
		apiErr = err
	}

	// Fallback: resolve latest tag via GitHub web redirect (avoids api.github.com 403/429 rate limits).
	webURL := fmt.Sprintf("%s/%s/releases/latest", githubWebBaseURL, GitHubRepo)
	tryWeb := func(useProxy bool) (*GitHubRelease, error) {
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, webURL, nil)
		if err != nil {
			return nil, err
		}
		req.Header.Set("User-Agent", "OpenNoFrp-Updater/"+version.Version)
		client := newHTTPClient(15*time.Second, useProxy)
		client.CheckRedirect = func(next *http.Request, via []*http.Request) error {
			return http.ErrUseLastResponse
		}
		resp, err := client.Do(req)
		if err != nil {
			return nil, err
		}
		defer resp.Body.Close()

		loc := strings.TrimSpace(resp.Header.Get("Location"))
		tag := parseReleaseTagFromLocation(loc)
		if tag == "" {
			return nil, fmt.Errorf("unexpected redirect status %d location %q", resp.StatusCode, loc)
		}
		return buildMinimalRelease(tag), nil
	}

	var webErr error
	if hasProxyForURL(webURL) {
		if rel, err := tryWeb(true); err == nil {
			return rel, nil
		} else {
			webErr = err
		}
	}
	if rel, err := tryWeb(false); err == nil {
		return rel, nil
	} else if webErr == nil {
		webErr = err
	}

	return nil, fmt.Errorf("%w (web fallback failed: %v)", apiErr, webErr)
}

func parseReleaseTagFromLocation(location string) string {
	const marker = "/releases/tag/"
	idx := strings.Index(location, marker)
	if idx < 0 {
		return ""
	}
	tag := location[idx+len(marker):]
	if q := strings.IndexAny(tag, "?#"); q >= 0 {
		tag = tag[:q]
	}
	tag = strings.Trim(tag, "/ ")
	if tag == "" || strings.Contains(tag, "/") {
		return ""
	}
	return tag
}

func buildMinimalRelease(tag string) *GitHubRelease {
	components := []string{"opennofrp-desktop", "opennofrp-client", "opennofrp-server"}
	assets := make([]ReleaseAsset, 0, len(components))
	for _, comp := range components {
		name := fmt.Sprintf("%s-%s-%s", comp, runtime.GOOS, runtime.GOARCH)
		if runtime.GOOS == "windows" {
			name += ".exe"
		}
		assets = append(assets, ReleaseAsset{
			Name:               name,
			BrowserDownloadURL: fmt.Sprintf("%s/%s/releases/download/%s/%s", githubWebBaseURL, GitHubRepo, tag, name),
		})
	}
	return &GitHubRelease{
		TagName: tag,
		HTMLURL: fmt.Sprintf("%s/%s/releases/tag/%s", githubWebBaseURL, GitHubRepo, tag),
		Assets:  assets,
	}
}

// FindMatchingAsset 在 Release 中查找与当前操作系统和架构匹配的二进制文件
func (info *UpdateInfo) FindMatchingAsset(componentName string, assets []ReleaseAsset) string {
	// 例如：opennofrp-server-linux-amd64 或 opennofrp-client-linux-arm64
	targetSuffix := fmt.Sprintf("%s-%s-%s", componentName, runtime.GOOS, runtime.GOARCH)
	if runtime.GOOS == "windows" {
		targetSuffix += ".exe"
	}

	for _, a := range assets {
		if strings.EqualFold(a.Name, targetSuffix) {
			return a.BrowserDownloadURL
		}
	}
	return ""
}

// Result distinguishes an installed update from an already-current executable.
type Result struct {
	Updated bool
	Version string
}

// SelfUpdate 执行当前二进制文件的在线一键更新。
func SelfUpdate(ctx context.Context, componentName string) error {
	path, err := executablePath()
	if err != nil {
		return err
	}
	result, err := SelfUpdateWithResult(ctx, componentName)
	if err != nil || !result.Updated {
		return err
	}
	restarted, err := maybeRestartInstalledService(ctx, componentName, path)
	if err != nil {
		return err
	}
	if !restarted {
		fmt.Printf("[OpenNoFrp] Restart %s to use the new executable. A backup is available at %s.bak.\n", componentName, path)
	}
	return nil
}

// SelfUpdateWithResult reports whether a new executable was actually installed.
func SelfUpdateWithResult(ctx context.Context, componentName string) (Result, error) {
	result := Result{Version: version.Version}
	err := selfUpdate(ctx, componentName, func(tag string) { result = Result{Updated: true, Version: tag} })
	return result, err
}

func selfUpdate(ctx context.Context, componentName string, installed func(string)) error {
	fmt.Printf("[OpenNoFrp] 正在检查最新版本 (当前版本: %s)...\n", version.Version)

	rel, err := fetchLatestRelease(ctx)
	if err != nil {
		return err
	}

	latestTag := strings.TrimSpace(rel.TagName)
	if !compareVersions(version.Version, latestTag) {
		fmt.Printf("[OpenNoFrp] 当前已是最新版本 (%s)，无需更新。\n", version.Version)
		return nil
	}

	fmt.Printf("[OpenNoFrp] 发现新版本: %s (当前: %s)\n", latestTag, version.Version)
	if rel.Body != "" {
		fmt.Printf("--- 更新说明 ---\n%s\n----------------\n", rel.Body)
	}

	// 查找当前系统与架构匹配的文件
	targetName := fmt.Sprintf("%s-%s-%s", componentName, runtime.GOOS, runtime.GOARCH)
	if runtime.GOOS == "windows" {
		targetName += ".exe"
	}

	releaseURL := "https://github.com/" + GitHubRepo + "/releases/download/" + latestTag
	digest, err := fetchVerifiedDigest(ctx, releaseURL, latestTag, targetName)
	if err != nil {
		return err
	}
	downloadURL := releaseURL + "/" + targetName

	execPath, err := executablePath()
	if err != nil {
		return err
	}

	// 创建临时文件写入
	tmpFile, err := os.CreateTemp(filepath.Dir(execPath), "opennofrp-update-*"+filepath.Ext(targetName))
	if err != nil {
		return fmt.Errorf("创建临时文件失败: %w", err)
	}
	defer os.Remove(tmpFile.Name())

	fmt.Printf("[OpenNoFrp] 正在下载最新版本: %s ...\n", downloadURL)
	if err := downloadAssetToFile(ctx, tmpFile, downloadURL, configuredMirrorPrefix()); err != nil {
		_ = tmpFile.Close()
		return err
	}

	if err := digest.verify(tmpFile.Name()); err != nil {
		_ = tmpFile.Close()
		return err
	}
	if err := tmpFile.Sync(); err != nil {
		_ = tmpFile.Close()
		return fmt.Errorf("同步升级文件失败: %w", err)
	}
	if err := tmpFile.Close(); err != nil {
		return fmt.Errorf("关闭升级文件失败: %w", err)
	}

	// 完整性校验：验证二进制文件头魔数，防止将网络拦截返回的 HTML 页面误写入可执行文件
	checkFile, err := os.Open(tmpFile.Name())
	if err != nil {
		return fmt.Errorf("校验升级文件失败: %w", err)
	}
	var magic [4]byte
	n, _ := io.ReadFull(checkFile, magic[:])
	checkFile.Close()
	if runtime.GOOS == "windows" {
		if n < 2 || !bytes.Equal(magic[:2], []byte("MZ")) {
			return fmt.Errorf("下载的文件不是有效的 Windows 可执行程序（可能包含 HTML 错误页或被篡改）")
		}
	} else if runtime.GOOS == "linux" {
		if n < 4 || !bytes.Equal(magic[:4], []byte("\x7fELF")) {
			return fmt.Errorf("下载的文件不是有效的 Linux 可执行程序（可能包含 HTML 错误页或被篡改）")
		}
	} else if runtime.GOOS == "darwin" {
		if n < 4 || (!bytes.Equal(magic[:], []byte("\xcf\xfa\xed\xfe")) &&
			!bytes.Equal(magic[:], []byte("\xfe\xed\xfa\xcf"))) {
			return fmt.Errorf("download is not a supported macOS executable")
		}
	}

	// 赋予可执行权限
	if err := os.Chmod(tmpFile.Name(), 0o755); err != nil {
		return fmt.Errorf("修改权限失败: %w", err)
	}

	if err := probeVersion(ctx, tmpFile.Name(), componentName, latestTag); err != nil {
		return err
	}
	if err := installExecutable(tmpFile.Name(), execPath); err != nil {
		return err
	}

	fmt.Printf("[OpenNoFrp] 恭喜！已成功将 %s 更新至 %s\n", componentName, latestTag)
	installed(latestTag)

	return nil
}

func versionProbeTimeoutForOS(goos string) time.Duration {
	if goos == "windows" {
		return 10 * time.Second
	}
	return 5 * time.Second
}

func probeVersion(ctx context.Context, binaryPath, componentName, expectedTag string) error {
	probeCtx, cancelProbe := context.WithTimeout(ctx, versionProbeTimeoutForOS(runtime.GOOS))
	defer cancelProbe()
	cmd := exec.CommandContext(probeCtx, binaryPath, "version")
	hideWindow(cmd)
	out, err := cmd.CombinedOutput()
	trimmed := strings.TrimSpace(string(out))
	if err != nil {
		return fmt.Errorf("verified binary failed executable version check: %w (output: %q)", err, trimmed)
	}
	if !strings.HasPrefix(trimmed, componentName+" "+expectedTag+" (") {
		return fmt.Errorf("verified binary failed executable version check: unexpected output %q", trimmed)
	}
	return nil
}

type httpStatusError struct {
	StatusCode int
	URL        string
}

func (e *httpStatusError) Error() string {
	return fmt.Sprintf("HTTP %d", e.StatusCode)
}

func isHTTPNotFound(err error) bool {
	var se *httpStatusError
	return errors.As(err, &se) && se.StatusCode == http.StatusNotFound
}

func shouldFallbackToMirror(err error) bool {
	if err == nil {
		return false
	}
	var se *httpStatusError
	if errors.As(err, &se) {
		return se.StatusCode >= 500
	}
	return true
}

var (
	directDownloadTimeout = 120 * time.Second
	mirrorDownloadTimeout = 180 * time.Second
)

func downloadAssetToFile(ctx context.Context, tmpFile *os.File, downloadURL, mirror string) error {
	return downloadFileWithMirrorFallback(ctx, tmpFile, downloadURL, mirror, directDownloadTimeout, mirrorDownloadTimeout, maxAssetSize)
}

func downloadFileWithMirrorFallback(ctx context.Context, tmpFile *os.File, downloadURL, mirror string, directTimeout, mirrorTimeout time.Duration, maxSize int64) error {
	downloadToFile := func(targetURL string, timeout time.Duration, useProxy bool) error {
		if _, err := tmpFile.Seek(0, io.SeekStart); err != nil {
			return err
		}
		if err := tmpFile.Truncate(0); err != nil {
			return err
		}
		return downloadBounded(ctx, tmpFile, targetURL, timeout, maxSize, useProxy)
	}

	downloadWithProxyFallback := func(targetURL string, timeout time.Duration) error {
		if hasProxyForURL(targetURL) {
			err := downloadToFile(targetURL, timeout, true)
			if err == nil || isHTTPNotFound(err) {
				return err
			}
		}
		return downloadToFile(targetURL, timeout, false)
	}

	downErr := downloadWithProxyFallback(downloadURL, directTimeout)
	if downErr == nil {
		return nil
	}
	if isHTTPNotFound(downErr) {
		return downErr
	}
	if mirror != "" && shouldFallbackToMirror(downErr) {
		mirrorURL := mirror + downloadURL
		fmt.Printf("[OpenNoFrp] 直连 GitHub 下载失败或超时（%v），正在自动切换至加速镜像: %s ...\n", downErr, mirrorURL)
		if mErr := downloadWithProxyFallback(mirrorURL, mirrorTimeout); mErr != nil {
			return fmt.Errorf("写入临时升级文件失败 (GitHub 直连: %v; 加速镜像: %w)", downErr, mErr)
		}
		return nil
	}
	return downErr
}

func downloadBounded(ctx context.Context, dst io.Writer, rawURL string, timeout time.Duration, maxSize int64, useSystemProxy bool) error {
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, rawURL, nil)
	if err != nil {
		return err
	}
	req.Header.Set("User-Agent", "OpenNoFrp-Updater/"+version.Version)
	client := newHTTPClient(timeout, useSystemProxy)
	client.CheckRedirect = func(next *http.Request, via []*http.Request) error {
		if len(via) >= 10 || (req.URL.Scheme == "https" && next.URL.Scheme != "https") {
			return fmt.Errorf("unexpected download redirect")
		}
		return nil
	}
	resp, err := client.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return &httpStatusError{StatusCode: resp.StatusCode, URL: rawURL}
	}
	if resp.ContentLength > maxSize {
		return fmt.Errorf("download exceeds %d bytes", maxSize)
	}
	written, err := io.Copy(dst, io.LimitReader(resp.Body, maxSize+1))
	if err != nil {
		return err
	}
	if written == 0 || written > maxSize {
		return errors.New("download is empty or exceeds size limit")
	}
	return nil
}

func executablePath() (string, error) {
	path, err := os.Executable()
	if err != nil {
		return "", err
	}
	return filepath.EvalSymlinks(path)
}

// compareVersions 比较两个语义化版本号，若 latest 比 current 新则返回 true
func compareVersions(current, latest string) bool {
	c := cleanVersion(current)
	l := cleanVersion(latest)
	if c == "" || l == "" {
		return false
	}
	latestParts, latestPre, validLatest := parseVersion(l)
	if !validLatest {
		return false
	}
	if c == "dev" {
		return true // 开发版本允许升级至正式发布版
	}
	currentParts, currentPre, validCurrent := parseVersion(c)
	if !validCurrent {
		return false
	}
	for i := range currentParts {
		if latestParts[i] != currentParts[i] {
			return latestParts[i] > currentParts[i]
		}
	}
	if currentPre == latestPre {
		return false
	}
	if currentPre == "" {
		return false
	}
	if latestPre == "" {
		return true
	}
	cids, lids := strings.Split(currentPre, "."), strings.Split(latestPre, ".")
	for i := 0; i < len(cids) && i < len(lids); i++ {
		if cids[i] == lids[i] {
			continue
		}
		cn := strings.Trim(cids[i], "0123456789") == ""
		ln := strings.Trim(lids[i], "0123456789") == ""
		if cn && ln {
			if len(lids[i]) != len(cids[i]) {
				return len(lids[i]) > len(cids[i])
			}
			return lids[i] > cids[i]
		}
		if cn {
			return true
		}
		if ln {
			return false
		}
		return lids[i] > cids[i]
	}
	return len(lids) > len(cids)
}

func parseVersion(v string) ([3]uint64, string, bool) {
	var parts [3]uint64
	core, build, hasBuild := strings.Cut(v, "+")
	if hasBuild && !validVersionIdentifiers(build, false) {
		return parts, "", false
	}
	core, pre, hasPre := strings.Cut(core, "-")
	if hasPre && !validVersionIdentifiers(pre, true) {
		return parts, "", false
	}
	numbers := strings.Split(core, ".")
	if len(numbers) != 3 {
		return parts, "", false
	}
	for i, s := range numbers {
		if s == "" || (len(s) > 1 && s[0] == '0') {
			return parts, "", false
		}
		for _, ch := range s {
			if ch < '0' || ch > '9' {
				return parts, "", false
			}
		}
		n, err := strconv.ParseUint(s, 10, 64)
		if err != nil {
			return parts, "", false
		}
		parts[i] = n
	}
	return parts, pre, true
}

func validVersionIdentifiers(s string, prerelease bool) bool {
	for _, id := range strings.Split(s, ".") {
		if id == "" {
			return false
		}
		numeric := true
		for _, ch := range id {
			if ch < '0' || ch > '9' {
				numeric = false
			}
			if !(ch >= '0' && ch <= '9' || ch >= 'a' && ch <= 'z' || ch >= 'A' && ch <= 'Z' || ch == '-') {
				return false
			}
		}
		if prerelease && numeric && len(id) > 1 && id[0] == '0' {
			return false
		}
	}
	return true
}

func cleanVersion(v string) string {
	v = strings.TrimSpace(v)
	v = strings.TrimPrefix(v, "v")
	return v
}
