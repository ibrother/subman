package api

import (
	"errors"
	"fmt"
	"math"
	"net/http"
	"strings"
	"sync"
	"time"

	"subman/internal/crypto"
	"subman/internal/db"
	"subman/internal/sub"
)

type publicNodeInfo struct {
	ID       int64  `json:"id"`
	Name     string `json:"name"`
	Protocol string `json:"protocol"`
}

func (s *Server) handleGetMe(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	user := userFromContext(ctx)
	tzOffset := parseTZOffsetMinutes(r)
	today, month, since30d := db.DatesForTZOffset(tzOffset, 29)

	var (
		keys         []db.UserPublicKey
		keysErr      error
		totals       db.TrafficTotals
		totalsErr    error
		daily        []db.DailyTrafficPoint
		dailyErr     error
		nodes        []db.Node
		nodesErr     error
		availTraffic *db.UserAvailableTraffic
		availErr     error
	)

	var wg sync.WaitGroup
	wg.Go(func() {
		keys, keysErr = s.store.ListUserPublicKeys(ctx, user.ID)
	})
	wg.Go(func() {
		totals, totalsErr = s.store.GetUserTrafficTotals(ctx, user.ID, today, month, tzOffset)
	})
	wg.Go(func() {
		daily, dailyErr = s.store.GetUserDailyTraffic(ctx, user.ID, since30d, tzOffset)
	})
	wg.Go(func() {
		nodes, nodesErr = s.store.ListAccessibleNodesForUser(ctx, user.ID)
	})
	wg.Go(func() {
		availTraffic, availErr = s.store.GetUserAvailableTraffic(ctx, user.ID, time.Now())
	})
	wg.Wait()

	if keysErr != nil {
		writeError(w, http.StatusInternalServerError, "读取公钥列表失败")
		return
	}
	if totalsErr != nil {
		writeError(w, http.StatusInternalServerError, "读取流量汇总失败")
		return
	}
	if dailyErr != nil {
		writeError(w, http.StatusInternalServerError, "读取每日流量失败")
		return
	}
	if nodesErr != nil {
		writeError(w, http.StatusInternalServerError, "读取可用节点失败")
		return
	}
	if availErr != nil {
		writeError(w, http.StatusInternalServerError, "读取可用流量失败")
		return
	}
	pubNodes := make([]publicNodeInfo, 0, len(nodes))
	for _, n := range nodes {
		pubNodes = append(pubNodes, publicNodeInfo{
			ID:       n.ID,
			Name:     n.Name,
			Protocol: n.Protocol,
		})
	}

	subURL := s.publicBaseURL(r) + "/sub/" + user.SubToken
	cooldownRem := 0
	if user.UUIDResetAt != nil && s.cfg.UUIDResetCooldown > 0 {
		rem := s.cfg.UUIDResetCooldown - time.Since(*user.UUIDResetAt)
		if rem > 0 {
			cooldownRem = int(math.Ceil(rem.Seconds()))
		}
	}

	writeJSON(w, http.StatusOK, map[string]any{
		"user": map[string]any{
			"id":            user.ID,
			"email":         user.Email,
			"role":          user.Role,
			"enabled":       user.Enabled,
			"xray_uuid":     user.XrayUUID,
			"uuid_reset_at": user.UUIDResetAt,
			"created_at":    user.CreatedAt,
			"last_login_at": user.LastLoginAt,
			"is_seed_admin": s.cfg.IsSeedAdmin(user.Email),
		},
		"sub_url":                           subURL,
		"sub_cf_service_token_enabled":      s.cfg.SubCFServiceTokenEnabled(),
		"sub_cf_client_id":                  s.cfg.SubCFClientID,
		"sub_cf_client_secret":              s.cfg.SubCFClientSecret,
		"provider_snippet":                  sub.ProxyProviderSnippet(subURL, s.cfg.SubCFClientID, s.cfg.SubCFClientSecret),
		"public_keys":                       keys,
		"max_public_keys":                   s.cfg.MaxPublicKeysPerUser,
		"uuid_reset_cooldown_remaining_sec": cooldownRem,
		"traffic_totals":                    totals,
		"traffic_daily":                     daily,
		"available_traffic":                 availTraffic,
		"tz_offset_minutes":                 tzOffset,
		"enabled_nodes":                     pubNodes,
		"dev_auth_enabled":                  s.cfg.DevAuthEnabled(),
		"app_version":                       s.build.Version,
		"app_commit":                        s.build.Commit,
		"app_go_version":                    s.build.GoVersion,
		"github_url":                        s.build.GitHubURL,
	})
}

func (s *Server) handleResetMyUUID(w http.ResponseWriter, r *http.Request) {
	user := userFromContext(r.Context())
	newUUID := crypto.GenerateUUID()
	updated, err := s.store.UpdateUserUUIDWithCooldown(r.Context(), user.ID, newUUID, s.cfg.UUIDResetCooldown)
	if err != nil {
		if cooldownErr, ok := errors.AsType[*db.CooldownError](err); ok {
			writeError(w, http.StatusTooManyRequests, fmt.Sprintf("操作过于频繁，请在 %d 秒后再重置 UUID", int(math.Ceil(cooldownErr.Remaining.Seconds()))))
			return
		}
		if errors.Is(err, db.ErrNotFound) {
			writeError(w, http.StatusNotFound, "用户不存在")
			return
		}
		s.logger.Error("update user uuid failed", "user_id", user.ID, "err", err)
		writeError(w, http.StatusInternalServerError, "更新 UUID 失败")
		return
	}

	var syncWarning string
	if s.xrayMgr != nil {
		if err := s.xrayMgr.SyncUser(r.Context(), updated, true); err != nil {
			s.logger.Warn("xray sync after user uuid reset failed", "user_id", user.ID, "err", err)
			syncWarning = "新 UUID 已保存，但部分 Xray 节点暂不可达，后台将在恢复后自动回放生效"
		}
	}
	_ = s.store.AddAuditLog(r.Context(), &user.ID, "uuid_reset", user.Email, "self-service")
	s.events.publishAdminAndUser(user.ID, "uuid_reset", user.Email)

	cooldownRem := 0
	if s.cfg.UUIDResetCooldown > 0 {
		cooldownRem = int(math.Ceil(s.cfg.UUIDResetCooldown.Seconds()))
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"xray_uuid":                         updated.XrayUUID,
		"uuid_reset_at":                     updated.UUIDResetAt,
		"uuid_reset_cooldown_remaining_sec": cooldownRem,
		"sync_warning":                      syncWarning,
	})
}

func (s *Server) handleResetMySubToken(w http.ResponseWriter, r *http.Request) {
	user := userFromContext(r.Context())
	newTok, err := crypto.GenerateSubToken()
	if err != nil {
		writeError(w, http.StatusInternalServerError, "生成新订阅 Token 失败")
		return
	}
	updated, err := s.store.UpdateUserSubToken(r.Context(), user.ID, newTok)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "更新订阅 Token 失败")
		return
	}
	_ = s.store.AddAuditLog(r.Context(), &user.ID, "sub_token_reset", user.Email, "self-service")
	s.events.publishAdminAndUser(user.ID, "sub_token_reset", user.Email)

	subURL := s.publicBaseURL(r) + "/sub/" + updated.SubToken
	writeJSON(w, http.StatusOK, map[string]any{
		"sub_url":          subURL,
		"provider_snippet": sub.ProxyProviderSnippet(subURL, s.cfg.SubCFClientID, s.cfg.SubCFClientSecret),
	})
}

type addKeyRequest struct {
	Label     string `json:"label"`
	PublicKey string `json:"public_key"`
}

func (s *Server) handleAddMyKey(w http.ResponseWriter, r *http.Request) {
	user := userFromContext(r.Context())
	var req addKeyRequest
	if err := decodeJSON(r, &req); err != nil {
		writeError(w, http.StatusBadRequest, "请求格式错误")
		return
	}

	label := strings.TrimSpace(req.Label)
	if label == "" {
		label = "默认设备"
	}
	if len([]rune(label)) > 48 {
		writeError(w, http.StatusBadRequest, "设备备注不能超过 48 个字符")
		return
	}

	_, canonical, err := crypto.ValidatePQPublicKey(req.PublicKey)
	if err != nil {
		// Never log req.PublicKey so accidentally pasted private keys never touch logs.
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}

	key, err := s.store.AddUserPublicKey(r.Context(), user.ID, label, canonical, s.cfg.MaxPublicKeysPerUser)
	if err != nil {
		if errors.Is(err, db.ErrDuplicate) {
			writeError(w, http.StatusConflict, "该公钥已绑定，无需重复添加")
			return
		}
		if errors.Is(err, db.ErrKeyLimitReached) {
			writeError(w, http.StatusBadRequest, fmt.Sprintf("最多可绑定 %d 把设备公钥，请先删除不再使用的旧密钥", s.cfg.MaxPublicKeysPerUser))
			return
		}
		s.logger.Error("add user public key failed", "user_id", user.ID, "err", err)
		writeError(w, http.StatusInternalServerError, "绑定公钥失败")
		return
	}
	_ = s.store.AddAuditLog(r.Context(), &user.ID, "pubkey_add", user.Email, "label="+label)
	s.events.publishAdminAndUser(user.ID, "pubkey_add", user.Email)
	writeJSON(w, http.StatusCreated, key)
}

func (s *Server) handleDeleteMyKey(w http.ResponseWriter, r *http.Request) {
	user := userFromContext(r.Context())
	keyID, err := parsePathID(r)
	if err != nil {
		writeError(w, http.StatusBadRequest, "无效的公钥 ID")
		return
	}
	if err := s.store.DeleteUserPublicKey(r.Context(), user.ID, keyID); err != nil {
		if errors.Is(err, db.ErrNotFound) {
			writeError(w, http.StatusNotFound, "公钥不存在")
			return
		}
		writeError(w, http.StatusInternalServerError, "删除公钥失败")
		return
	}
	_ = s.store.AddAuditLog(r.Context(), &user.ID, "pubkey_delete", user.Email, fmt.Sprintf("key_id=%d", keyID))
	s.events.publishAdminAndUser(user.ID, "pubkey_delete", user.Email)
	writeJSON(w, http.StatusOK, map[string]bool{"deleted": true})
}
