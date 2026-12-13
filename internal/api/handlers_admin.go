package api

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"

	"subman/internal/crypto"
	"subman/internal/db"
	"subman/internal/sub"
	"subman/internal/xray"
)

type nodePreset struct {
	ID       string `json:"id"`
	Label    string `json:"label"`
	Summary  string `json:"summary"`
	Template string `json:"template"`
}

var defaultNodePresets = []nodePreset{
	{
		ID:      "vless-reality-vision",
		Label:   "VLESS + REALITY + Vision",
		Summary: "TCP 直连 + REALITY 伪装 + Vision 流控",
		Template: `name: "JP-Reality"
type: vless
server: jp.example.com
port: 443
uuid: {{UUID}}
network: tcp
tls: true
udp: true
flow: xtls-rprx-vision
servername: www.microsoft.com
reality-opts:
  public-key: "<填入 REALITY PublicKey>"
  short-id: "<填入 ShortID>"
client-fingerprint: chrome`,
	},
	{
		ID:      "vless-xhttp-reality",
		Label:   "VLESS + XHTTP + REALITY",
		Summary: "XHTTP 传输 + REALITY（无 flow）",
		Template: `name: "JP-XHTTP-Reality"
type: vless
server: jp.example.com
port: 443
uuid: {{UUID}}
network: xhttp
tls: true
udp: true
servername: www.microsoft.com
reality-opts:
  public-key: "<填入 REALITY PublicKey>"
  short-id: "<填入 ShortID>"
xhttp-opts:
  path: "/xhttp"
  mode: auto
client-fingerprint: chrome`,
	},
	{
		ID:      "vless-ws-tls",
		Label:   "VLESS + WebSocket + TLS",
		Summary: "适合过 CDN / 反向代理",
		Template: `name: "CF-WS-TLS"
type: vless
server: cdn.example.com
port: 443
uuid: {{UUID}}
network: ws
tls: true
udp: true
servername: ws.example.com
ws-opts:
  path: /ws
  headers:
    Host: ws.example.com
client-fingerprint: chrome`,
	},
	{
		ID:      "vless-grpc-tls",
		Label:   "VLESS + gRPC + TLS",
		Summary: "HTTP/2 多路复用 + TLS",
		Template: `name: "JP-gRPC"
type: vless
server: grpc.example.com
port: 443
uuid: {{UUID}}
network: grpc
tls: true
udp: true
servername: grpc.example.com
grpc-opts:
  grpc-service-name: "gun"
client-fingerprint: chrome`,
	},
	{
		ID:      "vmess-ws-tls",
		Label:   "VMess + WebSocket + TLS",
		Summary: "VMess 通用兼容模板",
		Template: `name: "JP-VMess-WS"
type: vmess
server: vmess.example.com
port: 443
uuid: {{UUID}}
alterId: 0
cipher: auto
network: ws
tls: true
udp: true
servername: vmess.example.com
ws-opts:
  path: /vmess
  headers:
    Host: vmess.example.com`,
	},
}

func (s *Server) handleAdminOverview(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	tzOffset := parseTZOffsetMinutes(r)
	today, month, since30d := db.DatesForTZOffset(tzOffset, 29)

	servers, err := s.store.ListServers(ctx)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "读取服务器列表失败")
		return
	}
	if servers == nil {
		servers = []db.Server{}
	}

	nodes, err := s.store.ListNodes(ctx, false)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "读取节点列表失败")
		return
	}
	if nodes == nil {
		nodes = []db.Node{}
	}

	users, err := s.store.ListUsersAdminView(ctx, month, tzOffset)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "读取用户列表失败")
		return
	}
	for i := range users {
		users[i].IsSeedAdmin = s.cfg.IsSeedAdmin(users[i].Email)
	}
	if users == nil {
		users = []db.UserAdminView{}
	}

	globalTotals, err := s.store.GetGlobalTrafficTotals(ctx, today, month, tzOffset)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "读取全局流量失败")
		return
	}
	globalDaily, err := s.store.GetGlobalDailyTraffic(ctx, since30d, tzOffset)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "读取全局每日流量失败")
		return
	}
	if globalDaily == nil {
		globalDaily = []db.DailyTrafficPoint{}
	}

	inboundTraffic, err := s.store.ListInboundTrafficSummary(ctx, today, month, tzOffset)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "读取入站流量失败")
		return
	}
	if inboundTraffic == nil {
		inboundTraffic = []db.InboundTrafficSummary{}
	}

	auditLogs, err := s.store.ListAuditLogs(ctx, 60)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "读取审计日志失败")
		return
	}
	if auditLogs == nil {
		auditLogs = []db.AuditLog{}
	}

	var discoveredInbounds []xray.DiscoveredInbound
	var discoveredErrs []string
	var serverRuntime map[int64]xray.ServerRuntimeInfo
	var latestXray xray.LatestReleaseInfo
	if s.xrayMgr != nil {
		discoveredInbounds, discoveredErrs = s.xrayMgr.ListDiscoveredInbounds(ctx)
		serverRuntime = s.xrayMgr.ListServerRuntimeInfo(ctx, servers)
		relCtx, cancel := context.WithTimeout(ctx, 3*time.Second)
		latestXray = s.xrayMgr.GetLatestXrayRelease(relCtx)
		cancel()
	}
	if discoveredInbounds == nil {
		discoveredInbounds = []xray.DiscoveredInbound{}
	}
	if serverRuntime == nil {
		serverRuntime = map[int64]xray.ServerRuntimeInfo{}
	}

	writeJSON(w, http.StatusOK, map[string]any{
		"servers":                    servers,
		"server_runtime":             serverRuntime,
		"xray_latest_release":        latestXray,
		"nodes":                      nodes,
		"users":                      users,
		"global_traffic_totals":      globalTotals,
		"global_traffic_daily":       globalDaily,
		"tz_offset_minutes":          tzOffset,
		"inbound_traffic":            inboundTraffic,
		"audit_logs":                 auditLogs,
		"node_presets":               defaultNodePresets,
		"discovered_inbounds":        discoveredInbounds,
		"discovered_inbounds_errors": discoveredErrs,
	})
}

func (s *Server) handleAdminToggleUser(w http.ResponseWriter, r *http.Request) {
	actor := userFromContext(r.Context())
	targetID, err := parsePathID(r)
	if err != nil {
		writeError(w, http.StatusBadRequest, "无效的用户 ID")
		return
	}
	var req struct {
		Enabled bool `json:"enabled"`
	}
	if err := decodeJSON(r, &req); err != nil {
		writeError(w, http.StatusBadRequest, "请求格式错误")
		return
	}

	target, err := s.store.GetUserByID(r.Context(), targetID)
	if err != nil {
		if errors.Is(err, db.ErrNotFound) {
			writeError(w, http.StatusNotFound, "用户不存在")
			return
		}
		writeError(w, http.StatusInternalServerError, "查询用户失败")
		return
	}

	if !req.Enabled && s.cfg.IsSeedAdmin(target.Email) {
		writeError(w, http.StatusForbidden, "配置文件 ADMIN_EMAILS 中的种子超管不可被禁用")
		return
	}
	if !req.Enabled && target.ID == actor.ID {
		writeError(w, http.StatusForbidden, "不可禁用当前登录管理员账号")
		return
	}

	updated, err := s.store.SetUserEnabled(r.Context(), targetID, req.Enabled)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "更新用户状态失败")
		return
	}

	var syncWarning string
	if s.xrayMgr != nil {
		if err := s.xrayMgr.SyncUser(r.Context(), updated, false); err != nil {
			syncWarning = "状态已更新，但 Xray 同步部分失败，后台将自动对账补偿"
		}
	}
	_ = s.store.AddAuditLog(r.Context(), &actor.ID, "user_toggle", target.Email, fmt.Sprintf("enabled=%v", req.Enabled))

	writeJSON(w, http.StatusOK, map[string]any{
		"user":         updated,
		"sync_warning": syncWarning,
	})
}

func (s *Server) handleAdminSetUserRole(w http.ResponseWriter, r *http.Request) {
	actor := userFromContext(r.Context())
	targetID, err := parsePathID(r)
	if err != nil {
		writeError(w, http.StatusBadRequest, "无效的用户 ID")
		return
	}
	var req struct {
		Role string `json:"role"`
	}
	if err := decodeJSON(r, &req); err != nil {
		writeError(w, http.StatusBadRequest, "请求格式错误")
		return
	}
	req.Role = strings.ToLower(strings.TrimSpace(req.Role))
	if req.Role != "user" && req.Role != "admin" {
		writeError(w, http.StatusBadRequest, "角色仅支持 user 或 admin")
		return
	}

	target, err := s.store.GetUserByID(r.Context(), targetID)
	if err != nil {
		if errors.Is(err, db.ErrNotFound) {
			writeError(w, http.StatusNotFound, "用户不存在")
			return
		}
		writeError(w, http.StatusInternalServerError, "查询用户失败")
		return
	}

	if req.Role != "admin" && s.cfg.IsSeedAdmin(target.Email) {
		writeError(w, http.StatusForbidden, "配置文件 ADMIN_EMAILS 中的种子超管不可降级")
		return
	}
	if req.Role != "admin" && target.ID == actor.ID {
		writeError(w, http.StatusForbidden, "不可降级当前登录管理员账号")
		return
	}

	updated, err := s.store.SetUserRole(r.Context(), targetID, req.Role)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "更新用户角色失败")
		return
	}
	_ = s.store.AddAuditLog(r.Context(), &actor.ID, "user_role", target.Email, "role="+req.Role)
	writeJSON(w, http.StatusOK, map[string]any{"user": updated})
}

func (s *Server) handleAdminResetUserUUID(w http.ResponseWriter, r *http.Request) {
	actor := userFromContext(r.Context())
	targetID, err := parsePathID(r)
	if err != nil {
		writeError(w, http.StatusBadRequest, "无效的用户 ID")
		return
	}
	updated, err := s.store.UpdateUserUUID(r.Context(), targetID, crypto.GenerateUUID(), false)
	if err != nil {
		if errors.Is(err, db.ErrNotFound) {
			writeError(w, http.StatusNotFound, "用户不存在")
			return
		}
		writeError(w, http.StatusInternalServerError, "重置 UUID 失败")
		return
	}
	var syncWarning string
	if s.xrayMgr != nil && updated.Enabled {
		if err := s.xrayMgr.SyncUser(r.Context(), updated, true); err != nil {
			syncWarning = "UUID 已更新，但 Xray 同步部分失败，后台将自动对账补偿"
		}
	}
	_ = s.store.AddAuditLog(r.Context(), &actor.ID, "uuid_reset", updated.Email, "admin_forced")
	writeJSON(w, http.StatusOK, map[string]any{
		"xray_uuid":    updated.XrayUUID,
		"sync_warning": syncWarning,
	})
}

func (s *Server) handleAdminResetUserSubToken(w http.ResponseWriter, r *http.Request) {
	actor := userFromContext(r.Context())
	targetID, err := parsePathID(r)
	if err != nil {
		writeError(w, http.StatusBadRequest, "无效的用户 ID")
		return
	}
	newTok, err := crypto.GenerateSubToken()
	if err != nil {
		writeError(w, http.StatusInternalServerError, "生成 Token 失败")
		return
	}
	updated, err := s.store.UpdateUserSubToken(r.Context(), targetID, newTok)
	if err != nil {
		if errors.Is(err, db.ErrNotFound) {
			writeError(w, http.StatusNotFound, "用户不存在")
			return
		}
		writeError(w, http.StatusInternalServerError, "重置订阅 Token 失败")
		return
	}
	_ = s.store.AddAuditLog(r.Context(), &actor.ID, "sub_token_reset", updated.Email, "admin_forced")
	writeJSON(w, http.StatusOK, map[string]bool{"reset": true})
}

type nodeRequest struct {
	Name               string `json:"name"`
	MihomoYAMLTemplate string `json:"mihomo_yaml_template"`
	SortOrder          int    `json:"sort_order"`
	Enabled            bool   `json:"enabled"`
}

func validateNodeRequest(req nodeRequest) (name, protocol string, err error) {
	yamlName, yamlProto, err := sub.ParseNodeTemplateMeta(req.MihomoYAMLTemplate)
	if err != nil {
		return "", "", err
	}
	name = strings.TrimSpace(req.Name)
	if name == "" {
		name = yamlName
	}
	if name == "" {
		return "", "", errors.New("节点名称不能为空（或在 YAML 中填写 name 字段）")
	}
	return name, yamlProto, nil
}

func (s *Server) handleAdminCreateNode(w http.ResponseWriter, r *http.Request) {
	actor := userFromContext(r.Context())
	var req nodeRequest
	if err := decodeJSON(r, &req); err != nil {
		writeError(w, http.StatusBadRequest, "请求格式错误")
		return
	}
	name, proto, err := validateNodeRequest(req)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}

	node, err := s.store.CreateNode(r.Context(), db.Node{
		Name:               name,
		Protocol:           proto,
		MihomoYAMLTemplate: req.MihomoYAMLTemplate,
		SortOrder:          req.SortOrder,
		Enabled:            req.Enabled,
	})
	if err != nil {
		writeError(w, http.StatusInternalServerError, "创建节点模板失败: "+err.Error())
		return
	}
	_ = s.store.AddAuditLog(r.Context(), &actor.ID, "node_create", node.Name, "protocol="+node.Protocol)
	writeJSON(w, http.StatusCreated, node)
}

func (s *Server) handleAdminUpdateNode(w http.ResponseWriter, r *http.Request) {
	actor := userFromContext(r.Context())
	nodeID, err := parsePathID(r)
	if err != nil {
		writeError(w, http.StatusBadRequest, "无效的节点 ID")
		return
	}
	var req nodeRequest
	if err := decodeJSON(r, &req); err != nil {
		writeError(w, http.StatusBadRequest, "请求格式错误")
		return
	}
	name, proto, err := validateNodeRequest(req)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}

	node, err := s.store.UpdateNode(r.Context(), db.Node{
		ID:                 nodeID,
		Name:               name,
		Protocol:           proto,
		MihomoYAMLTemplate: req.MihomoYAMLTemplate,
		SortOrder:          req.SortOrder,
		Enabled:            req.Enabled,
	})
	if err != nil {
		if errors.Is(err, db.ErrNotFound) {
			writeError(w, http.StatusNotFound, "节点模板不存在")
			return
		}
		writeError(w, http.StatusInternalServerError, "更新节点模板失败: "+err.Error())
		return
	}
	_ = s.store.AddAuditLog(r.Context(), &actor.ID, "node_update", node.Name, fmt.Sprintf("enabled=%v", node.Enabled))
	writeJSON(w, http.StatusOK, node)
}

func (s *Server) handleAdminDeleteNode(w http.ResponseWriter, r *http.Request) {
	actor := userFromContext(r.Context())
	nodeID, err := parsePathID(r)
	if err != nil {
		writeError(w, http.StatusBadRequest, "无效的节点 ID")
		return
	}
	existing, err := s.store.GetNode(r.Context(), nodeID)
	if err != nil {
		if errors.Is(err, db.ErrNotFound) {
			writeError(w, http.StatusNotFound, "节点模板不存在")
			return
		}
		writeError(w, http.StatusInternalServerError, "查询节点模板失败")
		return
	}
	if err := s.store.DeleteNode(r.Context(), nodeID); err != nil {
		writeError(w, http.StatusInternalServerError, "删除节点模板失败")
		return
	}
	_ = s.store.AddAuditLog(r.Context(), &actor.ID, "node_delete", existing.Name, "protocol="+existing.Protocol)
	writeJSON(w, http.StatusOK, map[string]bool{"deleted": true})
}

func (s *Server) handleAdminSetInboundFlow(w http.ResponseWriter, r *http.Request) {
	actor := userFromContext(r.Context())
	var req struct {
		ServerID   int64  `json:"server_id"`
		InboundTag string `json:"inbound_tag"`
		Flow       string `json:"flow"`
	}
	if err := decodeJSON(r, &req); err != nil {
		writeError(w, http.StatusBadRequest, "请求格式错误")
		return
	}
	if req.ServerID <= 0 || strings.TrimSpace(req.InboundTag) == "" {
		writeError(w, http.StatusBadRequest, "server_id 与 inbound_tag 不能为空")
		return
	}
	if err := s.store.UpsertInboundFlow(r.Context(), req.ServerID, req.InboundTag, req.Flow); err != nil {
		writeError(w, http.StatusInternalServerError, "保存 Inbound flow 配置失败")
		return
	}
	_ = s.store.AddAuditLog(r.Context(), &actor.ID, "inbound_flow", req.InboundTag, "flow="+strings.TrimSpace(req.Flow))
	var rep xray.SyncReport
	if s.xrayMgr != nil {
		rep = s.xrayMgr.SyncAll(r.Context())
	}
	writeJSON(w, http.StatusOK, map[string]any{"updated": true, "sync_report": rep})
}

type serverRequest struct {
	Name     string `json:"name"`
	GRPCAddr string `json:"grpc_addr"`
	Enabled  bool   `json:"enabled"`
}

func (s *Server) handleAdminCreateServer(w http.ResponseWriter, r *http.Request) {
	actor := userFromContext(r.Context())
	var req serverRequest
	if err := decodeJSON(r, &req); err != nil {
		writeError(w, http.StatusBadRequest, "请求格式错误")
		return
	}
	if strings.TrimSpace(req.Name) == "" || strings.TrimSpace(req.GRPCAddr) == "" {
		writeError(w, http.StatusBadRequest, "服务器名称与 gRPC 地址不能为空")
		return
	}
	sv, err := s.store.CreateServer(r.Context(), req.Name, req.GRPCAddr, req.Enabled)
	if err != nil {
		if errors.Is(err, db.ErrDuplicate) {
			writeError(w, http.StatusConflict, "服务器名称已存在")
			return
		}
		writeError(w, http.StatusInternalServerError, "创建服务器失败")
		return
	}
	_ = s.store.AddAuditLog(r.Context(), &actor.ID, "server_create", sv.Name, "grpc="+sv.GRPCAddr)
	writeJSON(w, http.StatusCreated, sv)
}

func (s *Server) handleAdminUpdateServer(w http.ResponseWriter, r *http.Request) {
	actor := userFromContext(r.Context())
	svID, err := parsePathID(r)
	if err != nil {
		writeError(w, http.StatusBadRequest, "无效的服务器 ID")
		return
	}
	var req serverRequest
	if err := decodeJSON(r, &req); err != nil {
		writeError(w, http.StatusBadRequest, "请求格式错误")
		return
	}
	if strings.TrimSpace(req.Name) == "" || strings.TrimSpace(req.GRPCAddr) == "" {
		writeError(w, http.StatusBadRequest, "服务器名称与 gRPC 地址不能为空")
		return
	}
	sv, err := s.store.UpdateServer(r.Context(), svID, req.Name, req.GRPCAddr, req.Enabled)
	if err != nil {
		if errors.Is(err, db.ErrNotFound) {
			writeError(w, http.StatusNotFound, "服务器不存在")
			return
		}
		if errors.Is(err, db.ErrDuplicate) {
			writeError(w, http.StatusConflict, "服务器名称已存在")
			return
		}
		writeError(w, http.StatusInternalServerError, "更新服务器失败")
		return
	}
	_ = s.store.AddAuditLog(r.Context(), &actor.ID, "server_update", sv.Name, fmt.Sprintf("grpc=%s enabled=%v", sv.GRPCAddr, sv.Enabled))
	writeJSON(w, http.StatusOK, sv)
}

func (s *Server) handleAdminXraySync(w http.ResponseWriter, r *http.Request) {
	actor := userFromContext(r.Context())
	rep := s.xrayMgr.SyncAll(r.Context())
	statsErr := s.xrayMgr.CollectStatsAll(r.Context())
	_ = s.store.AddAuditLog(r.Context(), &actor.ID, "xray_resync", "manual", fmt.Sprintf("servers=%d", len(rep.Results)))

	resp := map[string]any{
		"sync_report": rep,
	}
	if statsErr != nil {
		resp["stats_error"] = statsErr.Error()
	}
	writeJSON(w, http.StatusOK, resp)
}

func (s *Server) handleAdminOnline(w http.ResponseWriter, r *http.Request) {
	if s.xrayMgr == nil {
		writeJSON(w, http.StatusOK, xray.OnlineSnapshot{Users: []xray.OnlineUser{}})
		return
	}
	snap := s.xrayMgr.GetOnlineSnapshot(r.Context())
	writeJSON(w, http.StatusOK, snap)
}
