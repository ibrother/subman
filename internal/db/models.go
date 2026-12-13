package db

import (
	"fmt"
	"time"
)

type Server struct {
	ID         int64      `json:"id"`
	Name       string     `json:"name"`
	GRPCAddr   string     `json:"grpc_addr"`
	Enabled    bool       `json:"enabled"`
	LastSeenAt *time.Time `json:"last_seen_at"`
	LastError  string     `json:"last_error"`
	CreatedAt  time.Time  `json:"created_at"`
	UpdatedAt  time.Time  `json:"updated_at"`
}

type Node struct {
	ID                 int64     `json:"id"`
	Name               string    `json:"name"`
	Protocol           string    `json:"protocol"`
	MihomoYAMLTemplate string    `json:"mihomo_yaml_template"`
	SortOrder          int       `json:"sort_order"`
	Enabled            bool      `json:"enabled"`
	CreatedAt          time.Time `json:"created_at"`
	UpdatedAt          time.Time `json:"updated_at"`
}

type InboundSetting struct {
	ServerID   int64     `json:"server_id"`
	InboundTag string    `json:"inbound_tag"`
	Flow       string    `json:"flow"`
	UpdatedAt  time.Time `json:"updated_at"`
}

type User struct {
	ID          int64      `json:"id"`
	Email       string     `json:"email"`
	Role        string     `json:"role"`
	Enabled     bool       `json:"enabled"`
	XrayUUID    string     `json:"xray_uuid"`
	UUIDResetAt *time.Time `json:"uuid_reset_at"`
	SubToken    string     `json:"sub_token,omitempty"`
	CreatedAt   time.Time  `json:"created_at"`
	UpdatedAt   time.Time  `json:"updated_at"`
	LastLoginAt *time.Time `json:"last_login_at"`
}

func (u User) XrayEmail() string {
	return fmt.Sprintf("u_%d", u.ID)
}

type UserPublicKey struct {
	ID               int64      `json:"id"`
	UserID           int64      `json:"user_id"`
	Label            string     `json:"label"`
	PublicKey        string     `json:"public_key"`
	FetchTokenHash   string     `json:"-"`
	FetchTokenPrefix string     `json:"fetch_token_prefix"`
	HasFetchToken    bool       `json:"has_fetch_token"`
	LastFetchAt      *time.Time `json:"last_fetch_at"`
	CreatedAt        time.Time  `json:"created_at"`
}

type UserAdminView struct {
	User
	PublicKeyCount int   `json:"public_key_count"`
	TotalUplink    int64 `json:"total_uplink_bytes"`
	TotalDownlink  int64 `json:"total_downlink_bytes"`
	MonthUplink    int64 `json:"month_uplink_bytes"`
	MonthDownlink  int64 `json:"month_downlink_bytes"`
	IsSeedAdmin    bool  `json:"is_seed_admin"`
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

type TrafficDelta struct {
	Key           string
	UplinkBytes   int64
	DownlinkBytes int64
}
