package api

import (
	"errors"
	"fmt"
	"net"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"subman/internal/crypto"
	"subman/internal/db"
	"subman/internal/sub"
	"subman/internal/xray"
)

func (s *Server) publishAdminAndUsers(userIDs []int64, reason, target string) {
	s.events.publishAdmin(reason, target)
	seen := make(map[int64]struct{}, len(userIDs))
	for _, uid := range userIDs {
		if uid <= 0 {
			continue
		}
		if _, dup := seen[uid]; dup {
			continue
		}
		seen[uid] = struct{}{}
		s.events.publishUser(uid, reason)
	}
}

func parseRevokeOptions(mode string, delayMinutes *int) (string, time.Duration, error) {
	m := strings.ToLower(strings.TrimSpace(mode))
	if m == "" || m == db.RevokeModeImmediate {
		return db.RevokeModeImmediate, 0, nil
	}
	if m != db.RevokeModeDelayed {
		return "", 0, errors.New("断开模式仅支持 immediate（立即断开）或 delayed（延迟断开）")
	}
	if delayMinutes == nil {
		return db.RevokeModeDelayed, db.DefaultRevokeDelay, nil
	}
	mins := *delayMinutes
	minMins := int(db.MinRevokeDelay / time.Minute)
	maxMins := int(db.MaxRevokeDelay / time.Minute)
	if mins < minMins || mins > maxMins {
		return "", 0, fmt.Errorf("延迟断开时间必须在 %d 分钟至 %d 分钟（7 天）之间", minMins, maxMins)
	}
	return db.RevokeModeDelayed, time.Duration(mins) * time.Minute, nil
}

func (s *Server) handleAdminOverview(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	tzOffset := parseTZOffsetMinutes(r)
	today, month, since30d := db.DatesForTZOffset(tzOffset, 29)
	refreshXray := r.URL.Query().Get("refresh_xray") != "0"

	var discoveryErrs []string
	var serverRuntime map[int64]xray.ServerRuntimeInfo
	var latestXray xray.LatestReleaseInfo
	if s.xrayMgr != nil && refreshXray {
		discoveryErrs = s.xrayMgr.RefreshDiscoveredInbounds(ctx)
	}

	servers, err := s.store.ListServers(ctx)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "读取服务器列表失败")
		return
	}

	var (
		serverInbounds []db.ServerInbound
		inboundsErr    error
		nodes          []db.Node
		nodesErr       error
		users          []db.UserAdminView
		usersErr       error
		globalTotals   db.TrafficTotals
		totalsErr      error
		globalDaily    []db.DailyTrafficPoint
		dailyErr       error
		inboundTraffic []db.InboundTrafficSummary
		ibTrafficErr   error
		auditLogs      []db.AuditLog
		auditErr       error
		quotaByServer  map[int64]*db.ServerQuotaStatus
		quotaErr       error
	)

	var wg sync.WaitGroup
	wg.Go(func() {
		quotaByServer, quotaErr = s.store.ComputeServerQuotaStatuses(ctx, servers, time.Now())
	})
	wg.Go(func() {
		serverInbounds, inboundsErr = s.store.ListServerInbounds(ctx)
	})
	wg.Go(func() {
		nodes, nodesErr = s.store.ListNodes(ctx)
	})
	wg.Go(func() {
		users, usersErr = s.store.ListUsersAdminView(ctx, month, tzOffset)
	})
	wg.Go(func() {
		globalTotals, totalsErr = s.store.GetGlobalTrafficTotals(ctx, today, month, tzOffset)
	})
	wg.Go(func() {
		globalDaily, dailyErr = s.store.GetGlobalDailyTraffic(ctx, since30d, tzOffset)
	})
	wg.Go(func() {
		inboundTraffic, ibTrafficErr = s.store.ListInboundTrafficSummary(ctx, today, month, tzOffset)
	})
	wg.Go(func() {
		auditLogs, auditErr = s.store.ListAuditLogs(ctx, 60)
	})
	if s.xrayMgr != nil {
		wg.Go(func() {
			serverRuntime = s.xrayMgr.ListServerRuntimeInfo(ctx, servers, refreshXray)
			latestXray = s.xrayMgr.GetLatestXrayReleaseAsync()
		})
	}
	wg.Wait()

	if inboundsErr != nil {
		writeError(w, http.StatusInternalServerError, "读取 Inbound 列表失败")
		return
	}
	if nodesErr != nil {
		writeError(w, http.StatusInternalServerError, "读取节点列表失败")
		return
	}
	if usersErr != nil {
		writeError(w, http.StatusInternalServerError, "读取用户列表失败")
		return
	}
	for i := range users {
		users[i].IsSeedAdmin = s.cfg.IsSeedAdmin(users[i].Email)
	}
	if totalsErr != nil {
		writeError(w, http.StatusInternalServerError, "读取全局流量失败")
		return
	}
	if dailyErr != nil {
		writeError(w, http.StatusInternalServerError, "读取全局每日流量失败")
		return
	}
	if ibTrafficErr != nil {
		writeError(w, http.StatusInternalServerError, "读取入站流量失败")
		return
	}
	if auditErr != nil {
		writeError(w, http.StatusInternalServerError, "读取审计日志失败")
		return
	}
	if quotaErr != nil {
		writeError(w, http.StatusInternalServerError, "读取服务器流量配额失败")
		return
	}
	for i := range servers {
		servers[i].QuotaStatus = quotaByServer[servers[i].ID]
	}
	if s.xrayMgr != nil {
		s.xrayMgr.PopulateAgentStatuses(servers)
	}

	payload := map[string]any{
		"servers":               servers,
		"server_inbounds":       serverInbounds,
		"discovery_errors":      discoveryErrs,
		"server_runtime":        serverRuntime,
		"xray_latest_release":   latestXray,
		"agent_cf_auth_enabled": s.cfg.AgentCFAuthEnabled() || s.cfg.DevAuthEnabled(),
		"nodes":                 nodes,
		"users":                 users,
		"global_traffic_totals": globalTotals,
		"global_traffic_daily":  globalDaily,
		"tz_offset_minutes":     tzOffset,
		"inbound_traffic":       inboundTraffic,
		"audit_logs":            auditLogs,
	}
	writeJSON(w, http.StatusOK, payload)
}

func (s *Server) isProtectedFromCoAdmin(actor, target db.User) bool {
	if s.cfg.IsSeedAdmin(actor.Email) {
		return false
	}
	return s.cfg.IsSeedAdmin(target.Email) || (target.Role == "admin" && target.ID != actor.ID)
}

func (s *Server) coAdminProtectFn(actor db.User) func(db.User) bool {
	if s.cfg.IsSeedAdmin(actor.Email) {
		return nil
	}
	return func(target db.User) bool {
		return s.isProtectedFromCoAdmin(actor, target)
	}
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
	if target.Role == "admin" && !s.cfg.IsSeedAdmin(actor.Email) {
		writeError(w, http.StatusForbidden, "仅种子超管可启用或禁用管理员账号")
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
	if !req.Enabled {
		s.events.revokeAdmin(targetID)
		s.events.revokeUser(targetID)
		s.events.publishAdmin("user_toggle", target.Email)
	} else {
		s.events.publishAdminAndUser(targetID, "user_toggle", target.Email)
	}

	writeJSON(w, http.StatusOK, map[string]any{
		"user":         updated,
		"sync_warning": syncWarning,
	})
}

func (s *Server) handleAdminDeleteUser(w http.ResponseWriter, r *http.Request) {
	actor := userFromContext(r.Context())
	if !s.cfg.IsSeedAdmin(actor.Email) {
		writeError(w, http.StatusForbidden, "仅种子超管可删除用户账号")
		return
	}
	targetID, err := parsePathID(r)
	if err != nil {
		writeError(w, http.StatusBadRequest, "无效的用户 ID")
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

	if s.cfg.IsSeedAdmin(target.Email) {
		writeError(w, http.StatusForbidden, "配置文件 ADMIN_EMAILS 中的种子超管不可被删除")
		return
	}
	if target.ID == actor.ID {
		writeError(w, http.StatusForbidden, "不可删除当前登录管理员账号")
		return
	}

	if err := s.store.DeleteUser(r.Context(), targetID); err != nil {
		if errors.Is(err, db.ErrNotFound) {
			writeError(w, http.StatusNotFound, "用户不存在")
			return
		}
		writeError(w, http.StatusInternalServerError, "删除用户失败")
		return
	}

	var syncWarning string
	if s.xrayMgr != nil {
		removed := target
		removed.Enabled = false
		if err := s.xrayMgr.SyncUser(r.Context(), removed, false); err != nil {
			syncWarning = "用户已删除，但 Xray 移除部分失败，后台将自动对账补偿"
		}
	}

	_ = s.store.AddAuditLog(r.Context(), &actor.ID, "user_delete", target.Email, "deleted user and cascaded keys/bindings/traffic")
	s.events.revokeAdmin(targetID)
	s.events.revokeUser(targetID)
	s.events.publishAdmin("user_delete", target.Email)

	writeJSON(w, http.StatusOK, map[string]any{
		"deleted":      true,
		"sync_warning": syncWarning,
	})
}

func (s *Server) handleAdminSetUserRole(w http.ResponseWriter, r *http.Request) {
	actor := userFromContext(r.Context())
	if !s.cfg.IsSeedAdmin(actor.Email) {
		writeError(w, http.StatusForbidden, "仅种子超管可变更用户管理员角色（协管员权限不可传递）")
		return
	}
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
	if req.Role != "admin" {
		s.events.revokeAdmin(targetID)
	}
	s.events.publishAdminAndUser(targetID, "user_role", target.Email)
	writeJSON(w, http.StatusOK, map[string]any{"user": updated})
}

func (s *Server) handleAdminResetUserUUID(w http.ResponseWriter, r *http.Request) {
	actor := userFromContext(r.Context())
	targetID, err := parsePathID(r)
	if err != nil {
		writeError(w, http.StatusBadRequest, "无效的用户 ID")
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
	if s.isProtectedFromCoAdmin(actor, target) {
		writeError(w, http.StatusForbidden, "仅种子超管可重置种子超管或其他管理员的 UUID")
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
	s.events.publishAdminAndUser(targetID, "uuid_reset", updated.Email)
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
	target, err := s.store.GetUserByID(r.Context(), targetID)
	if err != nil {
		if errors.Is(err, db.ErrNotFound) {
			writeError(w, http.StatusNotFound, "用户不存在")
			return
		}
		writeError(w, http.StatusInternalServerError, "查询用户失败")
		return
	}
	if s.isProtectedFromCoAdmin(actor, target) {
		writeError(w, http.StatusForbidden, "仅种子超管可重置种子超管或其他管理员的订阅 Token")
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
	s.events.publishAdminAndUser(targetID, "sub_token_reset", updated.Email)
	writeJSON(w, http.StatusOK, map[string]bool{"reset": true})
}

func (s *Server) handleAdminSetUserNodes(w http.ResponseWriter, r *http.Request) {
	actor := userFromContext(r.Context())
	targetID, err := parsePathID(r)
	if err != nil {
		writeError(w, http.StatusBadRequest, "无效的用户 ID")
		return
	}
	var req struct {
		NodeIDs      []int64 `json:"node_ids"`
		RevokeMode   string  `json:"revoke_mode"`
		DelayMinutes *int    `json:"delay_minutes"`
	}
	if err := decodeJSON(r, &req); err != nil {
		writeError(w, http.StatusBadRequest, "请求格式错误")
		return
	}
	revokeMode, delay, err := parseRevokeOptions(req.RevokeMode, req.DelayMinutes)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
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
	if s.isProtectedFromCoAdmin(actor, target) {
		writeError(w, http.StatusForbidden, "仅种子超管可修改种子超管或其他管理员的节点绑定")
		return
	}

	res, err := s.store.SetUserNodes(r.Context(), targetID, req.NodeIDs, revokeMode, delay, time.Now(), s.coAdminProtectFn(actor))
	if err != nil {
		if errors.Is(err, db.ErrProtectedTarget) {
			writeError(w, http.StatusForbidden, "仅种子超管可修改种子超管或其他管理员的节点绑定")
			return
		}
		if errors.Is(err, db.ErrNotFound) {
			writeError(w, http.StatusBadRequest, "包含不存在的节点模板 ID")
			return
		}
		writeError(w, http.StatusInternalServerError, "更新用户节点绑定失败")
		return
	}

	var syncWarning string
	if s.xrayMgr != nil && (len(res.AddedInboundIDs) > 0 || len(res.RevokedInboundIDs) > 0) {
		if err := s.xrayMgr.SyncUser(r.Context(), target, false); err != nil {
			syncWarning = "绑定已保存，但 Xray 同步部分失败，后台将自动对账补偿"
		}
	}

	_ = s.store.AddAuditLog(
		r.Context(), &actor.ID, "user_nodes", target.Email,
		fmt.Sprintf("nodes=%d mode=%s delay=%dm added_ib=%d revoked_ib=%d delayed_ib=%d shared_kept=%d",
			len(res.NodeIDs), revokeMode, int(delay/time.Minute),
			len(res.AddedInboundIDs), len(res.RevokedInboundIDs), len(res.DelayedInboundIDs), len(res.KeptSharedInboundIDs)),
	)
	s.events.publishAdminAndUser(targetID, "user_nodes", target.Email)
	writeJSON(w, http.StatusOK, map[string]any{
		"node_ids":                res.NodeIDs,
		"accessible_node_count":   res.AccessibleNodeCount,
		"pending_grace_inbounds":  res.PendingGraceInbounds,
		"added_inbound_ids":       res.AddedInboundIDs,
		"revoked_inbound_ids":     res.RevokedInboundIDs,
		"delayed_inbound_ids":     res.DelayedInboundIDs,
		"kept_shared_inbound_ids": res.KeptSharedInboundIDs,
		"sync_warning":            syncWarning,
	})
}

func (s *Server) handleAdminClearUserGraceInbounds(w http.ResponseWriter, r *http.Request) {
	actor := userFromContext(r.Context())
	targetID, err := parsePathID(r)
	if err != nil {
		writeError(w, http.StatusBadRequest, "无效的用户 ID")
		return
	}

	var inboundID int64
	if raw := strings.TrimSpace(r.URL.Query().Get("inbound_id")); raw != "" {
		v, err := strconv.ParseInt(raw, 10, 64)
		if err != nil || v <= 0 {
			writeError(w, http.StatusBadRequest, "无效的 Inbound ID")
			return
		}
		inboundID = v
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
	if s.isProtectedFromCoAdmin(actor, target) {
		writeError(w, http.StatusForbidden, "仅种子超管可提前断开种子超管或其他管理员的宽限入站")
		return
	}

	cleared, err := s.store.ClearUserInboundGrace(r.Context(), targetID, inboundID, s.coAdminProtectFn(actor))
	if err != nil {
		if errors.Is(err, db.ErrProtectedTarget) {
			writeError(w, http.StatusForbidden, "仅种子超管可提前断开种子超管或其他管理员的宽限入站")
			return
		}
		if errors.Is(err, db.ErrNotFound) {
			writeError(w, http.StatusNotFound, "用户不存在")
			return
		}
		writeError(w, http.StatusInternalServerError, "清理延迟断开任务失败")
		return
	}

	var syncWarning string
	if cleared > 0 && s.xrayMgr != nil {
		if err := s.xrayMgr.SyncUser(r.Context(), target, false); err != nil {
			syncWarning = "已取消宽限等待，但 Xray 立即移除部分失败，后台将自动对账补偿"
		}
	}

	pending, err := s.store.ListPendingUserInboundGrace(r.Context(), targetID, time.Now())
	if err != nil {
		pending = []db.UserInboundGrace{}
	}
	detail := fmt.Sprintf("cleared=%d", cleared)
	if inboundID > 0 {
		detail = fmt.Sprintf("inbound_id=%d cleared=%d", inboundID, cleared)
	}
	_ = s.store.AddAuditLog(r.Context(), &actor.ID, "user_grace_clear", target.Email, detail)
	s.events.publishAdmin("user_grace_clear", target.Email)
	writeJSON(w, http.StatusOK, map[string]any{
		"cleared":                cleared,
		"pending_grace_inbounds": pending,
		"sync_warning":           syncWarning,
	})
}

type nodeRequest struct {
	Name               string  `json:"name"`
	MihomoYAMLTemplate string  `json:"mihomo_yaml_template"`
	SortOrder          int     `json:"sort_order"`
	Enabled            bool    `json:"enabled"`
	AutoBindNewUsers   bool    `json:"auto_bind_new_users"`
	InboundIDs         []int64 `json:"inbound_ids"`
}

func validateNodeRequest(req nodeRequest) (name, protocol string, inboundIDs []int64, err error) {
	yamlName, yamlProto, err := sub.ParseNodeTemplateMeta(req.MihomoYAMLTemplate)
	if err != nil {
		return "", "", nil, err
	}
	name = strings.TrimSpace(req.Name)
	if name == "" {
		name = yamlName
	}
	if name == "" {
		return "", "", nil, errors.New("节点名称不能为空（或在 YAML 中填写 name 字段）")
	}
	inboundIDs = db.DedupePositiveIDs(req.InboundIDs)
	if len(inboundIDs) == 0 {
		return "", "", nil, errors.New("请至少勾选 1 个依赖的 Inbound")
	}
	return name, yamlProto, inboundIDs, nil
}

func (s *Server) handleAdminCreateNode(w http.ResponseWriter, r *http.Request) {
	actor := userFromContext(r.Context())
	var req nodeRequest
	if err := decodeJSON(r, &req); err != nil {
		writeError(w, http.StatusBadRequest, "请求格式错误")
		return
	}
	name, proto, inboundIDs, err := validateNodeRequest(req)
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
		AutoBindNewUsers:   req.AutoBindNewUsers,
		InboundIDs:         inboundIDs,
	})
	if err != nil {
		if errors.Is(err, db.ErrNotFound) {
			writeError(w, http.StatusBadRequest, "包含不存在的 Inbound ID")
			return
		}
		s.logger.Error("create node failed", "name", name, "err", err)
		writeError(w, http.StatusInternalServerError, "创建节点模板失败")
		return
	}
	_ = s.store.AddAuditLog(r.Context(), &actor.ID, "node_create", node.Name, fmt.Sprintf("protocol=%s enabled=%v auto_bind=%v inbounds=%d", node.Protocol, node.Enabled, node.AutoBindNewUsers, len(node.InboundIDs)))
	s.events.publishAdmin("node_create", node.Name)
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
	name, proto, inboundIDs, err := validateNodeRequest(req)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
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

	node, err := s.store.UpdateNode(r.Context(), db.Node{
		ID:                 nodeID,
		Name:               name,
		Protocol:           proto,
		MihomoYAMLTemplate: req.MihomoYAMLTemplate,
		SortOrder:          req.SortOrder,
		Enabled:            req.Enabled,
		AutoBindNewUsers:   req.AutoBindNewUsers,
		InboundIDs:         inboundIDs,
	}, s.coAdminProtectFn(actor))
	if err != nil {
		if errors.Is(err, db.ErrProtectedTarget) {
			writeError(w, http.StatusForbidden, "仅种子超管可修改已绑定种子超管或其他管理员的节点模板")
			return
		}
		if errors.Is(err, db.ErrNotFound) {
			writeError(w, http.StatusBadRequest, "包含不存在的 Inbound ID 或节点模板")
			return
		}
		s.logger.Error("update node failed", "node_id", nodeID, "err", err)
		writeError(w, http.StatusInternalServerError, "更新节点模板失败")
		return
	}

	xrayAffected := existing.Enabled != node.Enabled || !slices.Equal(existing.InboundIDs, node.InboundIDs)
	if xrayAffected && node.BoundUserCount > 0 && s.xrayMgr != nil {
		_ = s.xrayMgr.SyncAll(r.Context())
	}

	_ = s.store.AddAuditLog(r.Context(), &actor.ID, "node_update", node.Name, fmt.Sprintf("enabled=%v auto_bind=%v inbounds=%d", node.Enabled, node.AutoBindNewUsers, len(node.InboundIDs)))
	if (existing.Enabled || node.Enabled) && node.BoundUserCount > 0 {
		if boundUsers, err := s.store.ListBoundUserIDsForNode(r.Context(), node.ID); err == nil {
			s.publishAdminAndUsers(boundUsers, "node_update", node.Name)
		} else {
			s.events.publishAdminAndAllUsers("node_update", node.Name)
		}
	} else {
		s.events.publishAdmin("node_update", node.Name)
	}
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
	boundUsers, err := s.store.DeleteNode(r.Context(), nodeID, s.coAdminProtectFn(actor))
	if err != nil {
		if errors.Is(err, db.ErrProtectedTarget) {
			writeError(w, http.StatusForbidden, "仅种子超管可删除已绑定种子超管或其他管理员的节点模板")
			return
		}
		if errors.Is(err, db.ErrNotFound) {
			writeError(w, http.StatusNotFound, "节点模板不存在")
			return
		}
		writeError(w, http.StatusInternalServerError, "删除节点模板失败")
		return
	}
	if len(boundUsers) > 0 && existing.Enabled && s.xrayMgr != nil {
		_ = s.xrayMgr.SyncAll(r.Context())
	}
	_ = s.store.AddAuditLog(r.Context(), &actor.ID, "node_delete", existing.Name, fmt.Sprintf("protocol=%s bound_users=%d", existing.Protocol, len(boundUsers)))
	if existing.Enabled && len(boundUsers) > 0 {
		s.publishAdminAndUsers(boundUsers, "node_delete", existing.Name)
	} else {
		s.events.publishAdmin("node_delete", existing.Name)
	}
	writeJSON(w, http.StatusOK, map[string]bool{"deleted": true})
}

func (s *Server) handleAdminBindAllUsersToNode(w http.ResponseWriter, r *http.Request) {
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

	added, affectedUserIDs, err := s.store.BindAllEnabledUsersToNode(r.Context(), nodeID, s.coAdminProtectFn(actor))
	if err != nil {
		if errors.Is(err, db.ErrNotFound) {
			writeError(w, http.StatusNotFound, "节点模板不存在")
			return
		}
		writeError(w, http.StatusInternalServerError, "批量绑定用户失败")
		return
	}

	updated, err := s.store.GetNode(r.Context(), nodeID)
	if err != nil {
		updated = existing
	}

	var syncReport *xray.SyncReport
	if added > 0 && updated.Enabled && s.xrayMgr != nil {
		syncReport = new(s.xrayMgr.SyncAll(r.Context()))
	}

	_ = s.store.AddAuditLog(r.Context(), &actor.ID, "node_bind_all", updated.Name, fmt.Sprintf("added=%d", added))
	if added > 0 && updated.Enabled {
		s.publishAdminAndUsers(affectedUserIDs, "node_bind_all", updated.Name)
	} else {
		s.events.publishAdmin("node_bind_all", updated.Name)
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"node":              updated,
		"added_bindings":    added,
		"affected_user_ids": affectedUserIDs,
		"sync_report":       syncReport,
	})
}

func (s *Server) handleAdminUnbindUsersFromNode(w http.ResponseWriter, r *http.Request) {
	actor := userFromContext(r.Context())
	nodeID, err := parsePathID(r)
	if err != nil {
		writeError(w, http.StatusBadRequest, "无效的节点 ID")
		return
	}
	var req struct {
		UserIDs      []int64 `json:"user_ids"`
		All          bool    `json:"all"`
		RevokeMode   string  `json:"revoke_mode"`
		DelayMinutes *int    `json:"delay_minutes"`
	}
	if err := decodeJSON(r, &req); err != nil {
		writeError(w, http.StatusBadRequest, "请求格式错误")
		return
	}
	if !req.All && len(db.DedupePositiveIDs(req.UserIDs)) == 0 {
		writeError(w, http.StatusBadRequest, "请至少选择 1 位要解绑的用户")
		return
	}
	revokeMode, delay, err := parseRevokeOptions(req.RevokeMode, req.DelayMinutes)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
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

	res, err := s.store.UnbindUsersFromNode(r.Context(), nodeID, req.UserIDs, req.All, revokeMode, delay, time.Now(), s.coAdminProtectFn(actor))
	if err != nil {
		if errors.Is(err, db.ErrProtectedTarget) {
			writeError(w, http.StatusForbidden, "仅种子超管可解绑种子超管或其他管理员的节点绑定")
			return
		}
		if errors.Is(err, db.ErrNotFound) {
			writeError(w, http.StatusNotFound, "节点模板不存在")
			return
		}
		writeError(w, http.StatusInternalServerError, "批量解绑用户失败")
		return
	}

	var syncReport *xray.SyncReport
	if res.RevokedInboundCount > 0 && s.xrayMgr != nil {
		syncReport = new(s.xrayMgr.SyncAll(r.Context()))
	}
	updated, err := s.store.GetNode(r.Context(), nodeID)
	if err != nil {
		updated = existing
	}

	_ = s.store.AddAuditLog(
		r.Context(), &actor.ID, "node_unbind_users", updated.Name,
		fmt.Sprintf("removed=%d mode=%s delay=%dm revoked_ib=%d delayed_ib=%d shared_kept=%d",
			res.RemovedBindings, revokeMode, int(delay/time.Minute),
			res.RevokedInboundCount, res.DelayedInboundCount, res.KeptSharedCount),
	)
	if res.RemovedBindings > 0 {
		s.publishAdminAndUsers(res.AffectedUserIDs, "node_unbind_users", updated.Name)
	} else {
		s.events.publishAdmin("node_unbind_users", updated.Name)
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"node":        updated,
		"result":      res,
		"sync_report": syncReport,
	})
}

func (s *Server) handleAdminUpdateInbound(w http.ResponseWriter, r *http.Request) {
	actor := userFromContext(r.Context())
	inboundID, err := parsePathID(r)
	if err != nil {
		writeError(w, http.StatusBadRequest, "无效的 Inbound ID")
		return
	}
	var req struct {
		Flow    string `json:"flow"`
		Enabled bool   `json:"enabled"`
	}
	if err := decodeJSON(r, &req); err != nil {
		writeError(w, http.StatusBadRequest, "请求格式错误")
		return
	}

	existing, err := s.store.GetServerInbound(r.Context(), inboundID)
	if err != nil {
		if errors.Is(err, db.ErrNotFound) {
			writeError(w, http.StatusNotFound, "Inbound 不存在")
			return
		}
		writeError(w, http.StatusInternalServerError, "查询 Inbound 失败")
		return
	}

	flow := ""
	if existing.Protocol == "vless" {
		flow = strings.TrimSpace(req.Flow)
	}
	updated, err := s.store.UpdateServerInbound(r.Context(), inboundID, flow, req.Enabled, s.coAdminProtectFn(actor))
	if err != nil {
		if errors.Is(err, db.ErrProtectedTarget) {
			writeError(w, http.StatusForbidden, "仅种子超管可修改已关联种子超管或其他管理员的 Inbound")
			return
		}
		if errors.Is(err, db.ErrNotFound) {
			writeError(w, http.StatusNotFound, "Inbound 不存在")
			return
		}
		writeError(w, http.StatusInternalServerError, "保存 Inbound 配置失败")
		return
	}
	_ = s.store.AddAuditLog(
		r.Context(), &actor.ID, "inbound_update",
		fmt.Sprintf("%s/%s", updated.ServerName, updated.InboundTag),
		fmt.Sprintf("enabled=%v flow=%s", updated.Enabled, updated.Flow),
	)

	var syncRes *xray.ServerSyncResult
	if s.xrayMgr != nil {
		if existing.Enabled != updated.Enabled {
			rep := s.xrayMgr.SyncAll(r.Context())
			for i := range rep.Results {
				if rep.Results[i].ServerID == updated.ServerID {
					syncRes = &rep.Results[i]
					break
				}
			}
		} else if updated.ServerEnabled {
			syncRes = new(s.xrayMgr.SyncServer(r.Context(), updated.ServerID))
		}
	}
	if existing.Enabled != updated.Enabled {
		s.events.publishAdminAndAllUsers("inbound_update", fmt.Sprintf("%s/%s", updated.ServerName, updated.InboundTag))
	} else {
		s.events.publishAdmin("inbound_update", fmt.Sprintf("%s/%s", updated.ServerName, updated.InboundTag))
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"inbound":     updated,
		"sync_result": syncRes,
	})
}

func (s *Server) handleAdminDeleteInbound(w http.ResponseWriter, r *http.Request) {
	actor := userFromContext(r.Context())
	if !s.cfg.IsSeedAdmin(actor.Email) {
		writeError(w, http.StatusForbidden, "仅种子超管可删除 Inbound 记录")
		return
	}
	inboundID, err := parsePathID(r)
	if err != nil {
		writeError(w, http.StatusBadRequest, "无效的 Inbound ID")
		return
	}
	existing, err := s.store.GetServerInbound(r.Context(), inboundID)
	if err != nil {
		if errors.Is(err, db.ErrNotFound) {
			writeError(w, http.StatusNotFound, "Inbound 不存在")
			return
		}
		writeError(w, http.StatusInternalServerError, "查询 Inbound 失败")
		return
	}
	if existing.ServerEnabled && existing.PresentInXray {
		writeError(w, http.StatusBadRequest, "该 Inbound 当前仍在 Xray 中在线，请先在 Xray 配置中移除或禁用所属服务器后再删除记录")
		return
	}
	if err := s.store.DeleteServerInbound(r.Context(), inboundID); err != nil {
		writeError(w, http.StatusInternalServerError, "删除 Inbound 记录失败")
		return
	}
	if existing.DependentNodeCount > 0 && s.xrayMgr != nil {
		_ = s.xrayMgr.SyncAll(r.Context())
	}
	_ = s.store.AddAuditLog(r.Context(), &actor.ID, "inbound_delete", fmt.Sprintf("%s/%s", existing.ServerName, existing.InboundTag), "removed stale record")
	if existing.DependentNodeCount > 0 && existing.Enabled && existing.ServerEnabled {
		s.events.publishAdminAndAllUsers("inbound_delete", fmt.Sprintf("%s/%s", existing.ServerName, existing.InboundTag))
	} else {
		s.events.publishAdmin("inbound_delete", fmt.Sprintf("%s/%s", existing.ServerName, existing.InboundTag))
	}
	writeJSON(w, http.StatusOK, map[string]bool{"deleted": true})
}

type serverRequest struct {
	Name     string `json:"name"`
	Mode     string `json:"mode"`
	GRPCAddr string `json:"grpc_addr"`
	Enabled  bool   `json:"enabled"`
}

func validateGRPCAddr(raw string) error {
	addr := strings.TrimSpace(raw)
	if addr == "" || strings.ContainsAny(addr, " \t\r\n/?#") {
		return errors.New("gRPC 地址格式必须为 host:port（如 127.0.0.1:10085）")
	}
	host, portStr, err := net.SplitHostPort(addr)
	if err != nil || strings.TrimSpace(host) == "" {
		return errors.New("gRPC 地址格式必须为 host:port（如 127.0.0.1:10085）")
	}
	port, err := strconv.Atoi(portStr)
	if err != nil || port < 1 || port > 65535 {
		return errors.New("gRPC 端口必须为 1–65535 之间的整数")
	}
	return nil
}

func (s *Server) handleAdminCreateServer(w http.ResponseWriter, r *http.Request) {
	actor := userFromContext(r.Context())
	if !s.cfg.IsSeedAdmin(actor.Email) {
		writeError(w, http.StatusForbidden, "仅种子超管可新增 Xray 服务器")
		return
	}
	var req serverRequest
	if err := decodeJSON(r, &req); err != nil {
		writeError(w, http.StatusBadRequest, "请求格式错误")
		return
	}
	mode := strings.ToLower(strings.TrimSpace(req.Mode))
	if mode == "" {
		mode = db.ServerModeDirect
	}
	if mode != db.ServerModeDirect && mode != db.ServerModeAgent {
		writeError(w, http.StatusBadRequest, "服务器接入模式仅支持 direct 或 agent")
		return
	}
	if strings.TrimSpace(req.Name) == "" {
		writeError(w, http.StatusBadRequest, "服务器名称不能为空")
		return
	}
	if mode == db.ServerModeAgent {
		if !s.cfg.DevAuthEnabled() && !s.cfg.AgentCFAuthEnabled() {
			writeError(w, http.StatusBadRequest, "请先在服务器配置中设置独立的 agent_cf_access_audience 与 agent_cf_client_id 后再新增远程 Agent")
			return
		}
		if s.agentIdentity == nil {
			writeError(w, http.StatusInternalServerError, "服务端 Agent 身份密钥未就绪")
			return
		}
		sv, rawToken, err := s.store.CreateAgentServer(r.Context(), req.Name, req.Enabled, db.DefaultAgentEnrollTTL)
		if err != nil {
			if errors.Is(err, db.ErrDuplicate) {
				writeError(w, http.StatusConflict, "服务器名称已存在")
				return
			}
			writeError(w, http.StatusInternalServerError, "创建远程 Agent 服务器失败")
			return
		}
		resp, err := s.buildAgentPairingResponse(r, sv, rawToken)
		if err != nil {
			writeError(w, http.StatusInternalServerError, "生成 Agent 配对信息失败")
			return
		}
		_ = s.store.AddAuditLog(r.Context(), &actor.ID, "server_create", sv.Name, fmt.Sprintf("mode=agent agent_id=%s enabled=%v", sv.AgentID, sv.Enabled))
		s.events.publishAdmin("server_create", sv.Name)
		writeJSON(w, http.StatusCreated, resp)
		return
	}
	if strings.TrimSpace(req.GRPCAddr) == "" {
		writeError(w, http.StatusBadRequest, "服务器名称与 gRPC 地址不能为空")
		return
	}
	if err := validateGRPCAddr(req.GRPCAddr); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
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
	if sv.Enabled && s.xrayMgr != nil {
		_ = s.xrayMgr.SyncServer(r.Context(), sv.ID)
		if refreshed, err := s.store.GetServer(r.Context(), sv.ID); err == nil {
			sv = refreshed
		}
	}
	_ = s.store.AddAuditLog(r.Context(), &actor.ID, "server_create", sv.Name, fmt.Sprintf("grpc=%s enabled=%v", sv.GRPCAddr, sv.Enabled))
	s.events.publishAdmin("server_create", sv.Name)
	svList := []db.Server{sv}
	_ = s.store.PopulateServerQuotaStatuses(r.Context(), svList, time.Now())
	writeJSON(w, http.StatusCreated, svList[0])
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
	if strings.TrimSpace(req.Name) == "" {
		writeError(w, http.StatusBadRequest, "服务器名称不能为空")
		return
	}
	existing, err := s.store.GetServer(r.Context(), svID)
	if err != nil {
		if errors.Is(err, db.ErrNotFound) {
			writeError(w, http.StatusNotFound, "服务器不存在")
			return
		}
		writeError(w, http.StatusInternalServerError, "查询服务器失败")
		return
	}
	if existing.Mode != db.ServerModeAgent {
		if strings.TrimSpace(req.GRPCAddr) == "" {
			writeError(w, http.StatusBadRequest, "服务器名称与 gRPC 地址不能为空")
			return
		}
		if err := validateGRPCAddr(req.GRPCAddr); err != nil {
			writeError(w, http.StatusBadRequest, err.Error())
			return
		}
		if !s.cfg.IsSeedAdmin(actor.Email) && strings.TrimSpace(req.GRPCAddr) != existing.GRPCAddr {
			writeError(w, http.StatusForbidden, "仅种子超管可修改服务器 gRPC 地址")
			return
		}
	}

	sv, err := s.store.UpdateServer(r.Context(), svID, req.Name, req.GRPCAddr, req.Enabled, s.coAdminProtectFn(actor))
	if err != nil {
		if errors.Is(err, db.ErrProtectedTarget) {
			writeError(w, http.StatusForbidden, "仅种子超管可修改服务器 gRPC 地址或启停已关联种子超管或其他管理员的服务器")
			return
		}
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
	if s.xrayMgr != nil {
		if (existing.Mode != db.ServerModeAgent && existing.GRPCAddr != sv.GRPCAddr) || !sv.Enabled {
			s.xrayMgr.ForgetServer(existing.ID, existing.GRPCAddr)
		}
		if existing.Enabled != sv.Enabled {
			_ = s.xrayMgr.SyncAll(r.Context())
			if refreshed, err := s.store.GetServer(r.Context(), sv.ID); err == nil {
				sv = refreshed
			}
		} else if sv.Enabled {
			_ = s.xrayMgr.SyncServer(r.Context(), sv.ID)
			if refreshed, err := s.store.GetServer(r.Context(), sv.ID); err == nil {
				sv = refreshed
			}
		}
	}
	_ = s.store.AddAuditLog(r.Context(), &actor.ID, "server_update", sv.Name, fmt.Sprintf("mode=%s grpc=%s enabled=%v", sv.Mode, sv.GRPCAddr, sv.Enabled))
	if existing.Enabled != sv.Enabled {
		s.events.publishAdminAndAllUsers("server_update", sv.Name)
	} else {
		s.events.publishAdmin("server_update", sv.Name)
	}
	svList := []db.Server{sv}
	_ = s.store.PopulateServerQuotaStatuses(r.Context(), svList, time.Now())
	if s.xrayMgr != nil {
		s.xrayMgr.PopulateAgentStatuses(svList)
	}
	writeJSON(w, http.StatusOK, svList[0])
}

func (s *Server) handleAdminUpdateServerQuota(w http.ResponseWriter, r *http.Request) {
	actor := userFromContext(r.Context())
	if !s.cfg.IsSeedAdmin(actor.Email) {
		writeError(w, http.StatusForbidden, "仅种子超管可配置服务器流量配额")
		return
	}
	svID, err := parsePathID(r)
	if err != nil {
		writeError(w, http.StatusBadRequest, "无效的服务器 ID")
		return
	}
	var req struct {
		MonthlyQuotaBytes int64  `json:"monthly_quota_bytes"`
		TrafficMultiplier int    `json:"traffic_multiplier"`
		ResetCycleType    string `json:"reset_cycle_type"`
		ResetDay          int    `json:"reset_day"`
		ResetAnchorDate   string `json:"reset_anchor_date"`
		ResetTimezone     string `json:"reset_timezone"`
	}
	if err := decodeJSON(r, &req); err != nil {
		writeError(w, http.StatusBadRequest, "请求格式错误")
		return
	}
	cfg, err := db.ValidateServerQuotaConfig(db.ServerQuotaConfig{
		MonthlyQuotaBytes: req.MonthlyQuotaBytes,
		TrafficMultiplier: req.TrafficMultiplier,
		ResetCycleType:    req.ResetCycleType,
		ResetDay:          req.ResetDay,
		ResetAnchorDate:   req.ResetAnchorDate,
		ResetTimezone:     req.ResetTimezone,
	})
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}

	sv, err := s.store.UpdateServerQuota(r.Context(), svID, cfg, time.Now())
	if err != nil {
		if errors.Is(err, db.ErrNotFound) {
			writeError(w, http.StatusNotFound, "服务器不存在")
			return
		}
		writeError(w, http.StatusInternalServerError, "更新服务器流量配额失败")
		return
	}

	_ = s.store.AddAuditLog(
		r.Context(),
		&actor.ID,
		"server_quota_update",
		sv.Name,
		fmt.Sprintf("quota=%d mult=%dx cycle=%s day=%d anchor=%s tz=%s",
			sv.MonthlyQuotaBytes, sv.TrafficMultiplier, sv.ResetCycleType, sv.ResetDay, sv.ResetAnchorDate, sv.ResetTimezone),
	)
	if sv.Enabled {
		s.events.publishAdminAndAllUsers("server_quota_update", sv.Name)
	} else {
		s.events.publishAdmin("server_quota_update", sv.Name)
	}
	svList := []db.Server{sv}
	if s.xrayMgr != nil {
		s.xrayMgr.PopulateAgentStatuses(svList)
	}
	writeJSON(w, http.StatusOK, svList[0])
}

func (s *Server) handleAdminCalibrateServerQuota(w http.ResponseWriter, r *http.Request) {
	actor := userFromContext(r.Context())
	if !s.cfg.IsSeedAdmin(actor.Email) {
		writeError(w, http.StatusForbidden, "仅种子超管可校准服务器剩余流量")
		return
	}
	svID, err := parsePathID(r)
	if err != nil {
		writeError(w, http.StatusBadRequest, "无效的服务器 ID")
		return
	}
	var req struct {
		Mode       string `json:"mode"`
		ValueBytes int64  `json:"value_bytes"`
	}
	if err := decodeJSON(r, &req); err != nil {
		writeError(w, http.StatusBadRequest, "请求格式错误")
		return
	}
	mode := strings.ToLower(strings.TrimSpace(req.Mode))
	if mode != "remaining" && mode != "used" {
		writeError(w, http.StatusBadRequest, "校准模式仅支持 remaining 或 used")
		return
	}
	if req.ValueBytes < 0 {
		writeError(w, http.StatusBadRequest, "校准流量不能为负数")
		return
	}
	if req.ValueBytes > db.MaxServerQuotaBytes {
		writeError(w, http.StatusBadRequest, "校准流量超过允许上限（最大 1000000 GB）")
		return
	}

	existing, err := s.store.GetServer(r.Context(), svID)
	if err != nil {
		if errors.Is(err, db.ErrNotFound) {
			writeError(w, http.StatusNotFound, "服务器不存在")
			return
		}
		writeError(w, http.StatusInternalServerError, "查询服务器失败")
		return
	}
	if existing.MonthlyQuotaBytes <= 0 {
		writeError(w, http.StatusBadRequest, "请先为该服务器设置月度流量配额后再校准")
		return
	}
	if mode == "remaining" && req.ValueBytes > existing.MonthlyQuotaBytes {
		writeError(w, http.StatusBadRequest, "校准剩余流量不能大于该服务器的月度总配额")
		return
	}

	sv, err := s.store.CalibrateServerQuota(r.Context(), svID, mode, req.ValueBytes, time.Now())
	if err != nil {
		if errors.Is(err, db.ErrNotFound) {
			writeError(w, http.StatusNotFound, "服务器不存在")
			return
		}
		writeError(w, http.StatusInternalServerError, "校准服务器流量失败")
		return
	}

	_ = s.store.AddAuditLog(
		r.Context(),
		&actor.ID,
		"server_quota_calibrate",
		sv.Name,
		fmt.Sprintf("mode=%s value_bytes=%d", mode, req.ValueBytes),
	)
	if sv.Enabled {
		s.events.publishAdminAndAllUsers("server_quota_calibrate", sv.Name)
	} else {
		s.events.publishAdmin("server_quota_calibrate", sv.Name)
	}
	svList := []db.Server{sv}
	if s.xrayMgr != nil {
		s.xrayMgr.PopulateAgentStatuses(svList)
	}
	writeJSON(w, http.StatusOK, svList[0])
}

func (s *Server) handleAdminDeleteServer(w http.ResponseWriter, r *http.Request) {
	actor := userFromContext(r.Context())
	if !s.cfg.IsSeedAdmin(actor.Email) {
		writeError(w, http.StatusForbidden, "仅种子超管可删除 Xray 服务器")
		return
	}
	svID, err := parsePathID(r)
	if err != nil {
		writeError(w, http.StatusBadRequest, "无效的服务器 ID")
		return
	}
	existing, err := s.store.GetServer(r.Context(), svID)
	if err != nil {
		if errors.Is(err, db.ErrNotFound) {
			writeError(w, http.StatusNotFound, "服务器不存在")
			return
		}
		writeError(w, http.StatusInternalServerError, "查询服务器失败")
		return
	}
	if err := s.store.DeleteServer(r.Context(), svID); err != nil {
		writeError(w, http.StatusInternalServerError, "删除服务器失败")
		return
	}
	if s.xrayMgr != nil {
		s.xrayMgr.ForgetServer(existing.ID, existing.GRPCAddr)
		if existing.Enabled {
			_ = s.xrayMgr.SyncAll(r.Context())
		}
	}
	_ = s.store.AddAuditLog(r.Context(), &actor.ID, "server_delete", existing.Name, "grpc="+existing.GRPCAddr)
	if existing.Enabled {
		s.events.publishAdminAndAllUsers("server_delete", existing.Name)
	} else {
		s.events.publishAdmin("server_delete", existing.Name)
	}
	writeJSON(w, http.StatusOK, map[string]bool{"deleted": true})
}

func (s *Server) handleAdminXraySync(w http.ResponseWriter, r *http.Request) {
	if s.xrayMgr == nil {
		writeError(w, http.StatusServiceUnavailable, "Xray 同步器未启用")
		return
	}
	actor := userFromContext(r.Context())
	s.xrayMgr.ResetConnections(r.Context())
	rep := s.xrayMgr.SyncAll(r.Context())
	delta, statsErr := s.xrayMgr.CollectStatsAll(r.Context())
	_ = s.store.AddAuditLog(r.Context(), &actor.ID, "xray_resync", "manual", fmt.Sprintf("servers=%d", len(rep.Results)))
	if delta.AnyDelta {
		s.publishStatsCollected(r.Context(), delta, "manual_sync")
	} else {
		s.events.publishAdmin("xray_sync", "manual")
	}

	resp := map[string]any{
		"sync_report": rep,
	}
	if statsErr != nil {
		s.logger.Warn("manual xray stats collection partial failure", "err", statsErr)
		resp["stats_error"] = "部分节点流量采集失败，后台将自动重试"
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
