package db

import (
	"fmt"
	"time"
)

type Server struct {
	ID                     int64              `json:"id"`
	Name                   string             `json:"name"`
	GRPCAddr               string             `json:"grpc_addr"`
	Enabled                bool               `json:"enabled"`
	AutoBindNewUsers       bool               `json:"auto_bind_new_users"`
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
	AutoBindNewUsers   bool       `json:"auto_bind_new_users"`
	PresentInXray      bool       `json:"present_in_xray"`
	BoundUserCount     int        `json:"bound_user_count"`
	DependentNodeCount int        `json:"dependent_node_count"`
	LastSeenAt         *time.Time `json:"last_seen_at"`
	CreatedAt          time.Time  `json:"created_at"`
	UpdatedAt          time.Time  `json:"updated_at"`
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
	PublicKeyCount      int     `json:"public_key_count"`
	InboundIDs          []int64 `json:"inbound_ids"`
	AccessibleNodeCount int     `json:"accessible_node_count"`
	TotalUplink         int64   `json:"total_uplink_bytes"`
	TotalDownlink       int64   `json:"total_downlink_bytes"`
	MonthUplink         int64   `json:"month_uplink_bytes"`
	MonthDownlink       int64   `json:"month_downlink_bytes"`
	IsSeedAdmin         bool    `json:"is_seed_admin"`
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
