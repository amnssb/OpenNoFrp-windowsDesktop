package app

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/BurntSushi/toml"
)

var (
	reInstallScriptURL = regexp.MustCompile(`https?://[^\s'"` + "`" + `<>]+/install_client\.(?:ps1|sh)\?token=[A-Za-z0-9._-]+`)
	rePS1Host          = regexp.MustCompile(`(?m)^\s*\$ServerHost\s*=\s*'([^']+)'`)
	rePS1Port          = regexp.MustCompile(`(?m)^\s*\$ServerPort\s*=\s*(\d+)`)
	rePS1Token         = regexp.MustCompile(`(?m)^\s*\$Token\s*=\s*'([^']+)'`)
	rePS1Fingerprint   = regexp.MustCompile(`(?m)^\s*\$Fingerprint\s*=\s*'([^']+)'`)
	rePS1BaseURL       = regexp.MustCompile(`(?mi)^\s*\$BaseUrl\s*=\s*'([^']+)'`)
	reSHHost           = regexp.MustCompile(`(?m)^\s*SERVER_HOST=(?:'([^']*)'|"([^"]*)"|(\S+))`)
	reSHPort           = regexp.MustCompile(`(?m)^\s*SERVER_PORT=(\d+)`)
	reSHToken          = regexp.MustCompile(`(?m)^\s*TOKEN=(?:'([^']*)'|"([^"]*)"|(\S+))`)
	reSHFingerprint    = regexp.MustCompile(`(?m)^\s*FINGERPRINT=(?:'([^']*)'|"([^"]*)"|(\S+))`)
	reSHBaseURL        = regexp.MustCompile(`(?m)^\s*BASE_URL=(?:'([^']*)'|"([^"]*)"|(\S+))`)
)

// ParseSmartOnboardInput safely extracts server connection parameters from:
//  1. A pasted client.toml snippet (with or without the [server] section header);
//  2. A pasted OpenNoFrp panel bootstrap command or URL (HTTPS /install_client.ps1
//     or /install_client.sh?token=...) by fetching the script text read-only without
//     ever executing it and without consuming the single-use registration token.
func ParseSmartOnboardInput(ctx context.Context, raw string, httpClient *http.Client) (OnboardParseResult, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return OnboardParseResult{}, errors.New("请输入面板生成的 client.toml 片段或一键接入命令")
	}

	// 1. Detect an install_client.ps1 / install_client.sh URL inside a pasted command or raw URL.
	if scriptURL := reInstallScriptURL.FindString(trimmed); scriptURL != "" {
		return parseFromBootstrapURL(ctx, scriptURL, httpClient)
	}

	// 2. Detect if the user pasted the downloaded install script text directly.
	if res, ok := parseInstallScriptBody(trimmed, ""); ok {
		return res, nil
	}

	// 3. Parse as client.toml (allowing bare key=value lines without [server]).
	return parseFromTOMLSnippet(trimmed)
}

func parseFromBootstrapURL(ctx context.Context, rawURL string, httpClient *http.Client) (OnboardParseResult, error) {
	u, err := url.Parse(rawURL)
	if err != nil || u.Host == "" {
		return OnboardParseResult{}, fmt.Errorf("无效的一键接入链接: %s", rawURL)
	}
	if u.Scheme != "https" {
		// Allow plain HTTP only for localhost/127.0.0.1 unit tests; warn/block public HTTP bootstrap.
		host := u.Hostname()
		if host != "127.0.0.1" && host != "::1" && !strings.EqualFold(host, "localhost") {
			return OnboardParseResult{}, errors.New("出于安全考虑，自动拉取安装脚本仅支持 HTTPS 链接；HTTP 面板请直接复制粘贴 client.toml 配置文本")
		}
	}

	if httpClient == nil {
		httpClient = &http.Client{
			Timeout: 10 * time.Second,
			CheckRedirect: func(*http.Request, []*http.Request) error {
				return http.ErrUseLastResponse
			},
		}
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, rawURL, nil)
	if err != nil {
		return OnboardParseResult{}, err
	}
	resp, err := httpClient.Do(req)
	if err != nil {
		return OnboardParseResult{}, fmt.Errorf("无法从面板获取接入信息: %w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		if resp.StatusCode == http.StatusForbidden {
			return OnboardParseResult{}, errors.New("一次性注册令牌无效、已过期或已被使用，请在面板重新生成")
		}
		return OnboardParseResult{}, fmt.Errorf("面板返回 HTTP %d，无法读取接入参数", resp.StatusCode)
	}

	body, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		return OnboardParseResult{}, fmt.Errorf("读取面板响应失败: %w", err)
	}

	source := "ps1_url"
	if strings.Contains(u.Path, "install_client.sh") {
		source = "sh_url"
	}
	res, ok := parseInstallScriptBody(string(body), source)
	if !ok {
		return OnboardParseResult{}, errors.New("已获取脚本但未能识别服务端地址或令牌，请尝试直接复制 client.toml")
	}
	if res.PanelURL == "" {
		res.PanelURL = u.Scheme + "://" + u.Host
	}
	return res, nil
}

func parseInstallScriptBody(body, sourceHint string) (OnboardParseResult, bool) {
	// PowerShell template extraction
	if mHost := rePS1Host.FindStringSubmatch(body); len(mHost) == 2 {
		res := OnboardParseResult{
			Source:     firstNonEmpty(sourceHint, "ps1_script"),
			ServerAddr: unescapePS1SingleQuote(mHost[1]),
			ServerPort: 17000,
		}
		if mPort := rePS1Port.FindStringSubmatch(body); len(mPort) == 2 {
			if p, err := strconv.Atoi(mPort[1]); err == nil && p > 0 && p <= 65535 {
				res.ServerPort = p
			}
		}
		if mTok := rePS1Token.FindStringSubmatch(body); len(mTok) == 2 {
			res.Token = unescapePS1SingleQuote(mTok[1])
		}
		if mFP := rePS1Fingerprint.FindStringSubmatch(body); len(mFP) == 2 {
			res.Fingerprint = unescapePS1SingleQuote(mFP[1])
		}
		if mBase := rePS1BaseURL.FindStringSubmatch(body); len(mBase) == 2 {
			res.PanelURL = unescapePS1SingleQuote(mBase[1])
		}
		return res, res.ServerAddr != ""
	}

	// Shell template extraction
	if mHost := reSHHost.FindStringSubmatch(body); len(mHost) == 4 {
		host := firstNonEmpty(mHost[1], mHost[2], mHost[3])
		res := OnboardParseResult{
			Source:     firstNonEmpty(sourceHint, "sh_script"),
			ServerAddr: host,
			ServerPort: 17000,
		}
		if mPort := reSHPort.FindStringSubmatch(body); len(mPort) == 2 {
			if p, err := strconv.Atoi(mPort[1]); err == nil && p > 0 && p <= 65535 {
				res.ServerPort = p
			}
		}
		if mTok := reSHToken.FindStringSubmatch(body); len(mTok) == 4 {
			res.Token = firstNonEmpty(mTok[1], mTok[2], mTok[3])
		}
		if mFP := reSHFingerprint.FindStringSubmatch(body); len(mFP) == 4 {
			res.Fingerprint = firstNonEmpty(mFP[1], mFP[2], mFP[3])
		}
		if mBase := reSHBaseURL.FindStringSubmatch(body); len(mBase) == 4 {
			res.PanelURL = firstNonEmpty(mBase[1], mBase[2], mBase[3])
		}
		return res, res.ServerAddr != ""
	}
	return OnboardParseResult{}, false
}

func parseFromTOMLSnippet(snippet string) (OnboardParseResult, error) {
	candidate := snippet
	if !strings.Contains(candidate, "[server]") {
		candidate = "[server]\n" + candidate
	}
	var doc struct {
		Server struct {
			Addr        string `toml:"addr"`
			Port        int    `toml:"port"`
			Token       string `toml:"token"`
			Fingerprint string `toml:"fingerprint"`
		} `toml:"server"`
	}
	if _, err := toml.Decode(candidate, &doc); err != nil {
		return OnboardParseResult{}, fmt.Errorf("无法解析粘贴的内容（请确认是完整的 client.toml 片段或面板接入命令）: %w", err)
	}
	addr := strings.TrimSpace(doc.Server.Addr)
	if addr == "" || strings.EqualFold(addr, "YOUR_SERVER_IP") {
		return OnboardParseResult{}, errors.New("未识别到有效的服务器地址 (addr)")
	}
	port := doc.Server.Port
	if port <= 0 {
		port = 17000
	}
	if port > 65535 {
		return OnboardParseResult{}, fmt.Errorf("控制端口超出范围: %d", port)
	}
	res := OnboardParseResult{
		Source:      "toml",
		ServerAddr:  addr,
		ServerPort:  port,
		Token:       strings.TrimSpace(doc.Server.Token),
		Fingerprint: strings.TrimSpace(doc.Server.Fingerprint),
	}
	if res.Fingerprint == "" {
		res.Warnings = append(res.Warnings, "未提供服务端证书指纹，首次连接时将弹出 TOFU 指纹核对确认框")
	}
	return res, nil
}

func unescapePS1SingleQuote(s string) string {
	return strings.ReplaceAll(s, "''", "'")
}

func firstNonEmpty(vals ...string) string {
	for _, v := range vals {
		if t := strings.TrimSpace(v); t != "" {
			return t
		}
	}
	return ""
}
