package app

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
)

// PanelTestResult summarizes a /api/v1/* connectivity and permission check.
type PanelTestResult struct {
	OK          bool   `json:"ok"`
	ClientCount int    `json:"client_count"`
	ReadOnly    bool   `json:"read_only"`
	Message     string `json:"message"`
}

// PanelRuleStat mirrors one entry from GET /api/v1/stats.
type PanelRuleStat struct {
	RuleID        uint32 `json:"rule_id"`
	ActiveConns   int64  `json:"active_connections"`
	TotalConns    uint64 `json:"connections_total"`
	Rejected      uint64 `json:"rejected_total"`
	BytesIn       uint64 `json:"bytes_in"`
	BytesOut      uint64 `json:"bytes_out"`
	BackendErrors uint64 `json:"backend_errors"`
	LastError     string `json:"last_error,omitempty"`
	LastErrorAt   int64  `json:"last_error_at,omitempty"`
	LastActive    int64  `json:"last_active_at,omitempty"`
}

// PanelAPIClient calls the upstream OpenNoFrp Server REST API (/api/v1/*) using
// a Bearer API token (onfr_*). All calls are optional and additive: the core
// tunnel and temporary VPN never depend on Panel API access.
type PanelAPIClient struct {
	baseURL    string
	token      string
	httpClient *http.Client
}

// NewPanelAPIClient validates and creates a client for the given panel URL and API token.
func NewPanelAPIClient(baseURL, token string, httpClient *http.Client) (*PanelAPIClient, error) {
	u, err := normalizePanelURL(baseURL)
	if err != nil {
		return nil, err
	}
	token = strings.TrimSpace(token)
	if token == "" {
		return nil, errors.New("API 令牌不能为空")
	}
	if httpClient == nil {
		httpClient = &http.Client{
			Timeout: 12 * time.Second,
			CheckRedirect: func(*http.Request, []*http.Request) error {
				return http.ErrUseLastResponse
			},
		}
	}
	return &PanelAPIClient{
		baseURL:    u,
		token:      token,
		httpClient: httpClient,
	}, nil
}

func normalizePanelURL(raw string) (string, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return "", errors.New("面板地址不能为空")
	}
	u, err := url.Parse(raw)
	if err != nil || u.Host == "" || (u.Scheme != "http" && u.Scheme != "https") {
		return "", fmt.Errorf("无效的面板地址 %q（需以 https:// 或 http:// 开头）", raw)
	}
	u.RawQuery = ""
	u.Fragment = ""
	return strings.TrimRight(u.String(), "/"), nil
}

type apiBaseResponse struct {
	OK      bool   `json:"ok"`
	Error   string `json:"error,omitempty"`
	Message string `json:"message,omitempty"`
}

type apiRuleWire struct {
	ID               int64    `json:"id"`
	ClientID         string   `json:"client_id"`
	Name             string   `json:"name"`
	Protocol         string   `json:"protocol"`
	LocalIP          string   `json:"local_ip"`
	LocalPort        uint16   `json:"local_port"`
	RemotePort       uint16   `json:"remote_port"`
	RemotePortEnd    uint16   `json:"remote_port_end,omitempty"`
	PreserveSourceIP bool     `json:"preserve_source_ip"`
	ProxyProtocol    int      `json:"proxy_protocol,omitempty"`
	Enabled          bool     `json:"enabled"`
	Domains          string   `json:"domains,omitempty"`
	PathPrefix       string   `json:"path_prefix,omitempty"`
	TLSMode          string   `json:"tls_mode,omitempty"`
	RedirectHTTPS    bool     `json:"redirect_https,omitempty"`
	StripPrefix      bool     `json:"strip_prefix,omitempty"`
	HostRewrite      string   `json:"host_rewrite,omitempty"`
	GuardAllow       string   `json:"guard_allow,omitempty"`
	GuardDeny        string   `json:"guard_deny,omitempty"`
	MaxConnsPerIP    int      `json:"max_conns_per_ip,omitempty"`
	ConnRatePerMin   int      `json:"conn_rate_per_min,omitempty"`
	BandwidthKBps    int      `json:"bandwidth_kbps,omitempty"`
}

func (w apiRuleWire) toRuleView() RuleView {
	return RuleView{
		ID:               w.ID,
		ClientID:         w.ClientID,
		Name:             w.Name,
		Protocol:         w.Protocol,
		LocalIP:          w.LocalIP,
		LocalPort:        w.LocalPort,
		RemotePort:       w.RemotePort,
		RemotePortEnd:    w.RemotePortEnd,
		Domains:          w.Domains,
		PathPrefix:       w.PathPrefix,
		TLSMode:          w.TLSMode,
		RedirectHTTPS:    w.RedirectHTTPS,
		StripPrefix:      w.StripPrefix,
		HostRewrite:      w.HostRewrite,
		GuardAllow:       w.GuardAllow,
		GuardDeny:        w.GuardDeny,
		MaxConnsPerIP:    w.MaxConnsPerIP,
		ConnRatePerMin:   w.ConnRatePerMin,
		BandwidthKBps:    w.BandwidthKBps,
		PreserveSourceIP: w.PreserveSourceIP,
		ProxyProtocol:    w.ProxyProtocol,
		Enabled:          w.Enabled,
	}
}

func (c *PanelAPIClient) doJSON(ctx context.Context, method, path string, reqBody any, dst any) (int, []byte, error) {
	var bodyReader io.Reader
	if reqBody != nil {
		payload, err := json.Marshal(reqBody)
		if err != nil {
			return 0, nil, err
		}
		bodyReader = bytes.NewReader(payload)
	}
	req, err := http.NewRequestWithContext(ctx, method, c.baseURL+path, bodyReader)
	if err != nil {
		return 0, nil, err
	}
	req.Header.Set("Authorization", "Bearer "+c.token)
	req.Header.Set("Accept", "application/json")
	if reqBody != nil {
		req.Header.Set("Content-Type", "application/json")
	}

	resp, err := c.httpClient.Do(req)
	if err != nil {
		return 0, nil, fmt.Errorf("连接面板失败: %w", err)
	}
	defer resp.Body.Close()

	data, err := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
	if err != nil {
		return resp.StatusCode, nil, fmt.Errorf("读取面板响应失败: %w", err)
	}
	if resp.StatusCode >= 300 {
		var apiErr apiBaseResponse
		if json.Unmarshal(data, &apiErr) == nil && (apiErr.Message != "" || apiErr.Error != "") {
			msg := apiErr.Message
			if msg == "" {
				msg = apiErr.Error
			}
			return resp.StatusCode, data, fmt.Errorf("面板 API 错误 (%d): %s", resp.StatusCode, msg)
		}
		return resp.StatusCode, data, fmt.Errorf("面板 API 返回状态码 %d", resp.StatusCode)
	}
	if dst != nil {
		if err := json.Unmarshal(data, dst); err != nil {
			return resp.StatusCode, data, fmt.Errorf("解析面板响应失败: %w", err)
		}
	}
	return resp.StatusCode, data, nil
}

// TestConnection verifies credentials, fetches client count, and safely checks
// whether the token is read-only without mutating any existing resource.
func (c *PanelAPIClient) TestConnection(ctx context.Context) (PanelTestResult, error) {
	clients, err := c.ListClients(ctx)
	if err != nil {
		return PanelTestResult{OK: false, Message: err.Error()}, err
	}
	// Non-mutating write capability probe: rule ID 0 never exists, so a read-only
	// token receives HTTP 403 ("read-only api token") before lookup, whereas a
	// read-write token receives HTTP 404 ("rule not found").
	status, raw, _ := c.doJSON(ctx, http.MethodPost, "/api/v1/rules/0/enable", nil, nil)
	readOnly := false
	if status == http.StatusForbidden {
		var apiErr apiBaseResponse
		if json.Unmarshal(raw, &apiErr) == nil && strings.Contains(strings.ToLower(apiErr.Error), "read-only") {
			readOnly = true
		} else {
			readOnly = true
		}
	}
	modeDesc := "读写权限"
	if readOnly {
		modeDesc = "只读权限"
	}
	return PanelTestResult{
		OK:          true,
		ClientCount: len(clients),
		ReadOnly:    readOnly,
		Message:     fmt.Sprintf("连接成功（%s，发现 %d 台机器）", modeDesc, len(clients)),
	}, nil
}

// ListClients returns all clients registered on the server.
func (c *PanelAPIClient) ListClients(ctx context.Context) ([]PanelClientSummary, error) {
	var resp struct {
		OK      bool                 `json:"ok"`
		Clients []PanelClientSummary `json:"clients"`
	}
	if _, _, err := c.doJSON(ctx, http.MethodGet, "/api/v1/clients", nil, &resp); err != nil {
		return nil, err
	}
	if resp.Clients == nil {
		return []PanelClientSummary{}, nil
	}
	return resp.Clients, nil
}

// ListRules returns all rules belonging to a specific client ID.
func (c *PanelAPIClient) ListRules(ctx context.Context, clientID string) ([]RuleView, error) {
	clientID = strings.TrimSpace(clientID)
	if clientID == "" {
		return nil, errors.New("client_id 不能为空")
	}
	var resp struct {
		OK    bool          `json:"ok"`
		Rules []apiRuleWire `json:"rules"`
	}
	path := "/api/v1/clients/" + url.PathEscape(clientID) + "/rules"
	if _, _, err := c.doJSON(ctx, http.MethodGet, path, nil, &resp); err != nil {
		return nil, err
	}
	out := make([]RuleView, 0, len(resp.Rules))
	for _, r := range resp.Rules {
		out = append(out, r.toRuleView())
	}
	return out, nil
}

func ruleMutationPayload(req PanelRuleMutationRequest, isUpdate bool) map[string]any {
	payload := map[string]any{
		"name":               strings.TrimSpace(req.Name),
		"protocol":           strings.TrimSpace(req.Protocol),
		"local_ip":           strings.TrimSpace(req.LocalIP),
		"local_port":         req.LocalPort,
		"remote_port":        req.RemotePort,
		"preserve_source_ip": req.PreserveSourceIP,
		"enabled":            req.Enabled,
	}
	if isUpdate {
		payload["remote_port_end"] = req.RemotePortEnd
		payload["proxy_protocol"] = req.ProxyProtocol
		payload["domains"] = req.Domains
		payload["path_prefix"] = req.PathPrefix
		payload["tls_mode"] = req.TLSMode
		payload["redirect_https"] = req.RedirectHTTPS
		payload["strip_prefix"] = req.StripPrefix
		payload["host_rewrite"] = req.HostRewrite
		payload["guard_allow"] = req.GuardAllow
		payload["guard_deny"] = req.GuardDeny
		payload["max_conns_per_ip"] = req.MaxConnsPerIP
		payload["conn_rate_per_min"] = req.ConnRatePerMin
		payload["bandwidth_kbps"] = req.BandwidthKBps
		return payload
	}
	if req.RemotePortEnd > 0 {
		payload["remote_port_end"] = req.RemotePortEnd
	}
	if req.ProxyProtocol > 0 {
		payload["proxy_protocol"] = req.ProxyProtocol
	}
	if req.Domains != "" {
		payload["domains"] = req.Domains
	}
	if req.PathPrefix != "" {
		payload["path_prefix"] = req.PathPrefix
	}
	if req.TLSMode != "" {
		payload["tls_mode"] = req.TLSMode
	}
	if req.RedirectHTTPS {
		payload["redirect_https"] = true
	}
	if req.StripPrefix {
		payload["strip_prefix"] = true
	}
	if req.HostRewrite != "" {
		payload["host_rewrite"] = req.HostRewrite
	}
	if req.GuardAllow != "" {
		payload["guard_allow"] = req.GuardAllow
	}
	if req.GuardDeny != "" {
		payload["guard_deny"] = req.GuardDeny
	}
	if req.MaxConnsPerIP > 0 {
		payload["max_conns_per_ip"] = req.MaxConnsPerIP
	}
	if req.ConnRatePerMin > 0 {
		payload["conn_rate_per_min"] = req.ConnRatePerMin
	}
	if req.BandwidthKBps > 0 {
		payload["bandwidth_kbps"] = req.BandwidthKBps
	}
	return payload
}

// CreateRule creates a forwarding rule on the specified client.
func (c *PanelAPIClient) CreateRule(ctx context.Context, req PanelRuleMutationRequest) (RuleView, error) {
	if strings.TrimSpace(req.ClientID) == "" {
		return RuleView{}, errors.New("client_id 不能为空")
	}
	var resp struct {
		OK   bool        `json:"ok"`
		ID   int64       `json:"id"`
		Rule apiRuleWire `json:"rule"`
	}
	path := "/api/v1/clients/" + url.PathEscape(req.ClientID) + "/rules"
	if _, _, err := c.doJSON(ctx, http.MethodPost, path, ruleMutationPayload(req, false), &resp); err != nil {
		return RuleView{}, err
	}
	if resp.Rule.ID == 0 && resp.ID != 0 {
		resp.Rule.ID = resp.ID
	}
	return resp.Rule.toRuleView(), nil
}

// UpdateRule replaces mutable fields on an existing rule.
func (c *PanelAPIClient) UpdateRule(ctx context.Context, ruleID int64, req PanelRuleMutationRequest) (RuleView, error) {
	if ruleID <= 0 {
		return RuleView{}, errors.New("rule_id 无效")
	}
	var resp struct {
		OK   bool        `json:"ok"`
		Rule apiRuleWire `json:"rule"`
	}
	path := "/api/v1/rules/" + strconv.FormatInt(ruleID, 10)
	if _, _, err := c.doJSON(ctx, http.MethodPut, path, ruleMutationPayload(req, true), &resp); err != nil {
		return RuleView{}, err
	}
	return resp.Rule.toRuleView(), nil
}

// SetRuleEnabled enables or disables an existing rule.
func (c *PanelAPIClient) SetRuleEnabled(ctx context.Context, ruleID int64, enabled bool) error {
	if ruleID <= 0 {
		return errors.New("rule_id 无效")
	}
	action := "disable"
	if enabled {
		action = "enable"
	}
	path := "/api/v1/rules/" + strconv.FormatInt(ruleID, 10) + "/" + action
	_, _, err := c.doJSON(ctx, http.MethodPost, path, nil, nil)
	return err
}

// DeleteRule permanently deletes an existing rule.
func (c *PanelAPIClient) DeleteRule(ctx context.Context, ruleID int64) error {
	if ruleID <= 0 {
		return errors.New("rule_id 无效")
	}
	path := "/api/v1/rules/" + strconv.FormatInt(ruleID, 10)
	_, _, err := c.doJSON(ctx, http.MethodDelete, path, nil, nil)
	return err
}

// GetStats returns server-side per-rule statistics indexed by rule_id.
func (c *PanelAPIClient) GetStats(ctx context.Context) (map[uint32]PanelRuleStat, error) {
	var resp struct {
		OK    bool            `json:"ok"`
		Stats []PanelRuleStat `json:"stats"`
	}
	if _, _, err := c.doJSON(ctx, http.MethodGet, "/api/v1/stats", nil, &resp); err != nil {
		return nil, err
	}
	out := make(map[uint32]PanelRuleStat, len(resp.Stats))
	for _, s := range resp.Stats {
		out[s.RuleID] = s
	}
	return out, nil
}
