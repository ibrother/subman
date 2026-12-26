package agentrpc

import "subman/internal/xrayapi"

// Semantic RPC methods invoked by subman Server -> subman-agent over the PQ-encrypted WS channel.
// Each method collapses dozens of local loopback Xray gRPC calls into 1 cross-border RTT and
// decouples the tunnel protocol from Xray-core's future gRPC -> HTTP/JSON migration.
const (
	MethodListInbounds = "list_inbounds"
	MethodSyncServer   = "sync_server"
	MethodSyncUser     = "sync_user"
	MethodCollectStats = "collect_stats"
	MethodGetOnline    = "get_online"
	MethodGetRuntime   = "get_runtime"

	// Event pushed asynchronously by Agent -> Server when local Xray restarts (SIGUSR1 or uptime drop).
	EventXrayRestarted = "event_xray_restarted"
)

type ListInboundsResp struct {
	Inbounds []xrayapi.InboundInfo `json:"inbounds"`
}

type DesiredUser struct {
	Email string `json:"email"`
	UUID  string `json:"uuid"`
}

type InboundSyncSpec struct {
	Tag      string        `json:"tag"`
	Protocol string        `json:"protocol"`
	Flow     string        `json:"flow,omitempty"`
	Enabled  bool          `json:"enabled"`
	Users    []DesiredUser `json:"users"`
}

type SyncServerReq struct {
	Inbounds []InboundSyncSpec `json:"inbounds"`
}

type SyncServerResp struct {
	Added   int      `json:"added"`
	Removed int      `json:"removed"`
	Updated int      `json:"updated"`
	Errors  []string `json:"errors,omitempty"`
}

type UserInboundTarget struct {
	Tag        string `json:"tag"`
	Protocol   string `json:"protocol"`
	Flow       string `json:"flow,omitempty"`
	ShouldHave bool   `json:"should_have"`
}

type SyncUserReq struct {
	Email       string              `json:"email"`
	UUID        string              `json:"uuid"`
	RemoveFirst bool                `json:"remove_first,omitempty"`
	Targets     []UserInboundTarget `json:"targets"`
}

type SyncUserResp struct {
	Errors []string `json:"errors,omitempty"`
}

type CollectStatsReq struct {
	Reset bool `json:"reset"`
}

type CollectStatsResp struct {
	Entries []xrayapi.StatEntry `json:"entries"`
}

type GetOnlineReq struct {
	UserEmails []string `json:"user_emails"`
}

type OnlineUserIP struct {
	IP       string `json:"ip"`
	LastSeen int64  `json:"last_seen"`
}

type OnlineUserEntry struct {
	Email string         `json:"email"`
	Count int            `json:"count"`
	IPs   []OnlineUserIP `json:"ips,omitempty"`
}

type GetOnlineResp struct {
	Users []OnlineUserEntry `json:"users"`
}

type GetRuntimeResp struct {
	XrayVersion  string `json:"xray_version,omitempty"`
	VersionNote  string `json:"version_note,omitempty"`
	UptimeSec    uint32 `json:"uptime_sec"`
	AllocBytes   uint64 `json:"alloc_bytes"`
	NumGoroutine uint32 `json:"num_goroutine"`
}

type XrayRestartedEvent struct {
	Reason    string `json:"reason,omitempty"`
	UptimeSec uint32 `json:"uptime_sec,omitempty"`
}
