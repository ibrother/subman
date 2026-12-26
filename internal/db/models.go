package db

import (
	"fmt"
	"time"
)

const (
	ServerModeDirect = "direct"
	ServerModeAgent  = "agent"

	AgentStatePending = "pending"
	AgentStateActive  = "active"
	AgentStateRevoked = "revoked"

	DefaultAgentEnrollTTL = 10 * time.Minute
)

type Server struct {
	ID                     int64              `json:"id"`
	Name                   string             `json:"name"`
	Mode                   string             `json:"mode"`
	GRPCAddr               string             `json:"grpc_addr"`
	Enabled                bool               `json:"enabled"`
	AgentID                string             `json:"agent_id,omitempty"`
	AgentState             string             `json:"agent_state,omitempty"`
	EnrollExpiresAt        *time.Time         `json:"enroll_expires_at,omitempty"`
	AgentVersion           string             `json:"agent_version,omitempty"`
	AgentConnectedAt       *time.Time         `json:"agent_connected_at,omitempty"`
	AgentOnline            bool               `json:"agent_online,omitempty"`
	AgentRTTMs             int64              `json:"agent_rtt_ms,omitempty"`
	LastSeenAt             *time.Time         `json:"last_seen_at"`
	LastError              string             `json:"last_error"`
	MonthlyQuotaBytes      int64              `json:"monthly_quota_bytes"`
	TrafficMultiplier      int                `json:"traffic_multiplier"`
	ResetCycleType         string             `json:"reset_cycle_type"`
	ResetDay               int                `json:"reset_day"`
	ResetAnchorDate        string             `json:"reset_anchor_date"`
	ResetTimezone          string             `json:"reset_timezone"`
	CalibrationCycleStart  string             `json:"-"`
	CalibrationOffsetBytes int64              `json:"-"`
	CalibratedAt           *time.Time         `json:"calibrated_at"`
	QuotaStatus            *ServerQuotaStatus `json:"quota_status,omitempty"`
	CreatedAt              time.Time          `json:"created_at"`
	UpdatedAt              time.Time          `json:"updated_at"`
}

type Node struct {
	ID                 int64     `json:"id"`
	Name               string    `json:"name"`
	Protocol           string    `json:"protocol"`
	MihomoYAMLTemplate string    `json:"mihomo_yaml_template"`
	SortOrder          int       `json:"sort_order"`
	Enabled            bool      `json:"enabled"`
	AutoBindNewUsers   bool      `json:"auto_bind_new_users"`
	BoundUserCount     int       `json:"bound_user_count"`
	InboundIDs         []int64   `json:"inbound_ids"`
	CreatedAt          time.Time `json:"created_at"`
	UpdatedAt          time.Time `json:"updated_at"`
}

type ServerInbound struct {
	ID                 int64      `json:"id"`
	ServerID           int64      `json:"server_id"`
	ServerName         string     `json:"server_name"`
	ServerEnabled      bool       `json:"server_enabled"`
	InboundTag         string     `json:"inbound_tag"`
	Protocol           string     `json:"protocol"`
	Flow               string     `json:"flow"`
	Enabled            bool       `json:"enabled"`
	PresentInXray      bool       `json:"present_in_xray"`
	DependentNodeCount int        `json:"dependent_node_count"`
	LastSeenAt         *time.Time `json:"last_seen_at"`
	CreatedAt          time.Time  `json:"created_at"`
	UpdatedAt          time.Time  `json:"updated_at"`
}

const (
	RevokeModeImmediate = "immediate"
	RevokeModeDelayed   = "delayed"
	DefaultRevokeDelay  = time.Hour
	MinRevokeDelay      = time.Minute
	MaxRevokeDelay      = 7 * 24 * time.Hour
)

type UserInboundGrace struct {
	UserID     int64     `json:"user_id"`
	InboundID  int64     `json:"inbound_id"`
	ServerID   int64     `json:"server_id"`
	ServerName string    `json:"server_name"`
	InboundTag string    `json:"inbound_tag"`
	Protocol   string    `json:"protocol"`
	ExpiresAt  time.Time `json:"expires_at"`
	CreatedAt  time.Time `json:"created_at"`
}

type UserNodesUpdateResult struct {
	NodeIDs              []int64            `json:"node_ids"`
	AccessibleNodeCount  int                `json:"accessible_node_count"`
	PendingGraceInbounds []UserInboundGrace `json:"pending_grace_inbounds"`
	AddedInboundIDs      []int64            `json:"added_inbound_ids"`
	RevokedInboundIDs    []int64            `json:"revoked_inbound_ids"`
	DelayedInboundIDs    []int64            `json:"delayed_inbound_ids"`
	KeptSharedInboundIDs []int64            `json:"kept_shared_inbound_ids"`
}

type BatchNodeUnbindResult struct {
	RemovedBindings     int     `json:"removed_bindings"`
	AffectedUserIDs     []int64 `json:"affected_user_ids"`
	RevokedInboundCount int     `json:"revoked_inbound_count"`
	DelayedInboundCount int     `json:"delayed_inbound_count"`
	KeptSharedCount     int     `json:"kept_shared_count"`
}

type DiscoveredInboundInput struct {
	Tag      string
	Protocol string
}

type User struct {
	ID          int64      `json:"id"`
	Email       string     `json:"email"`
	Role        string     `json:"role"`
	Enabled     bool       `json:"enabled"`
	XrayUUID    string     `json:"xray_uuid"`
	UUIDResetAt *time.Time `json:"uuid_reset_at"`
	SubToken    string     `json:"-"`
	CreatedAt   time.Time  `json:"created_at"`
	UpdatedAt   time.Time  `json:"updated_at"`
	LastLoginAt *time.Time `json:"last_login_at"`
}

func (u User) XrayEmail() string {
	return fmt.Sprintf("u_%d", u.ID)
}

type UserPublicKey struct {
	ID        int64     `json:"id"`
	UserID    int64     `json:"user_id"`
	Label     string    `json:"label"`
	PublicKey string    `json:"public_key"`
	CreatedAt time.Time `json:"created_at"`
}

type UserAdminView struct {
	User
	PublicKeyCount       int                `json:"public_key_count"`
	NodeIDs              []int64            `json:"node_ids"`
	AccessibleNodeCount  int                `json:"accessible_node_count"`
	PendingGraceInbounds []UserInboundGrace `json:"pending_grace_inbounds"`
	TotalUplink          int64              `json:"total_uplink_bytes"`
	TotalDownlink        int64              `json:"total_downlink_bytes"`
	MonthUplink          int64              `json:"month_uplink_bytes"`
	MonthDownlink        int64              `json:"month_downlink_bytes"`
	IsSeedAdmin          bool               `json:"is_seed_admin"`
}

type TrafficTotals struct {
	TodayUplink   int64 `json:"today_uplink_bytes"`
	TodayDownlink int64 `json:"today_downlink_bytes"`
	MonthUplink   int64 `json:"month_uplink_bytes"`
	MonthDownlink int64 `json:"month_downlink_bytes"`
	TotalUplink   int64 `json:"total_uplink_bytes"`
	TotalDownlink int64 `json:"total_downlink_bytes"`
}

type DailyTrafficPoint struct {
	Date          string `json:"date"`
	UplinkBytes   int64  `json:"uplink_bytes"`
	DownlinkBytes int64  `json:"downlink_bytes"`
}

type InboundTrafficSummary struct {
	ServerID      int64  `json:"server_id"`
	ServerName    string `json:"server_name"`
	InboundTag    string `json:"inbound_tag"`
	TodayUplink   int64  `json:"today_uplink_bytes"`
	TodayDownlink int64  `json:"today_downlink_bytes"`
	MonthUplink   int64  `json:"month_uplink_bytes"`
	MonthDownlink int64  `json:"month_downlink_bytes"`
	TotalUplink   int64  `json:"total_uplink_bytes"`
	TotalDownlink int64  `json:"total_downlink_bytes"`
}

type AuditLog struct {
	ID          int64     `json:"id"`
	ActorUserID *int64    `json:"actor_user_id"`
	ActorEmail  string    `json:"actor_email,omitempty"`
	Action      string    `json:"action"`
	Target      string    `json:"target"`
	Detail      string    `json:"detail"`
	CreatedAt   time.Time `json:"created_at"`
}
