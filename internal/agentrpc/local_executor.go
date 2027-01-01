package agentrpc

import (
	"context"
	"fmt"
	"strings"

	"subman/internal/xrayapi"
)

// Executor is the unified semantic interface for managing a single Xray-core node.
// Both direct-mode Server connections (via LocalExecutor) and remote Agent tunnels
// (via AgentHub.Executor -> PQ-WS RPC -> subman-agent LocalExecutor) implement it.
type Executor interface {
	ListInbounds(ctx context.Context) ([]xrayapi.InboundInfo, error)
	SyncServer(ctx context.Context, req SyncServerReq) (SyncServerResp, error)
	SyncUser(ctx context.Context, req SyncUserReq) (SyncUserResp, error)
	CollectStats(ctx context.Context, reset bool) ([]xrayapi.StatEntry, error)
	GetOnline(ctx context.Context, userEmails []string) ([]OnlineUserEntry, error)
	GetRuntime(ctx context.Context) (GetRuntimeResp, error)
}

var _ Executor = (*LocalExecutor)(nil)

// LocalExecutor runs all semantic Xray management operations against an xrayapi.Client.
// Callers are responsible for per-node serialization of mutating operations (SyncServer/SyncUser).
type LocalExecutor struct {
	client     xrayapi.Client
	versions   *xrayapi.VersionTracker
	remoteNote string
}

// NewLocalExecutor creates a LocalExecutor backed by client.
// When versions is non-nil, GetRuntime probes the local xray binary version;
// otherwise GetRuntime sets VersionNote to remoteNote.
func NewLocalExecutor(client xrayapi.Client, versions *xrayapi.VersionTracker, remoteNote string) *LocalExecutor {
	return &LocalExecutor{
		client:     client,
		versions:   versions,
		remoteNote: remoteNote,
	}
}

func (e *LocalExecutor) ListInbounds(ctx context.Context) ([]xrayapi.InboundInfo, error) {
	return e.client.ListInbounds(ctx)
}

func (e *LocalExecutor) SyncServer(ctx context.Context, req SyncServerReq) (SyncServerResp, error) {
	var resp SyncServerResp
	for _, ib := range req.Inbounds {
		currentUsers, err := e.client.GetInboundUsers(ctx, ib.Tag)
		if err != nil {
			resp.Errors = append(resp.Errors, fmt.Sprintf("inbound %s: %v", ib.Tag, err))
			continue
		}
		present := make(map[string]xrayapi.InboundUser, len(currentUsers))
		for _, cu := range currentUsers {
			if strings.HasPrefix(cu.Email, "u_") {
				present[cu.Email] = cu
			}
		}

		desired := make(map[string]string, len(ib.Users))
		if ib.Enabled {
			for _, u := range ib.Users {
				desired[u.Email] = u.UUID
			}
		}

		// 1. Remove panel-managed users that are disabled, unbound, or on a disabled inbound.
		for email := range present {
			if _, ok := desired[email]; !ok {
				if err := e.client.RemoveUser(ctx, ib.Tag, email); err != nil {
					resp.Errors = append(resp.Errors, fmt.Sprintf("remove %s from %s: %v", email, ib.Tag, err))
				} else {
					resp.Removed++
				}
			}
		}

		// 2. Add missing bound users or replace users whose UUID/flow drifted.
		wantFlow := normalizeFlow(ib.Protocol, ib.Flow)
		for email, wantUUID := range desired {
			cur, exists := present[email]
			if !exists {
				if err := e.client.AddUser(ctx, ib.Tag, email, ib.Protocol, wantUUID, wantFlow); err != nil {
					resp.Errors = append(resp.Errors, fmt.Sprintf("add %s to %s: %v", email, ib.Tag, err))
				} else {
					resp.Added++
				}
				continue
			}
			flowMismatch := ib.Protocol == "vless" && cur.Flow != wantFlow
			if cur.UUID != wantUUID || flowMismatch {
				if err := e.client.RemoveUser(ctx, ib.Tag, email); err != nil {
					resp.Errors = append(resp.Errors, fmt.Sprintf("replace-remove %s on %s: %v", email, ib.Tag, err))
					continue
				}
				if err := e.client.AddUser(ctx, ib.Tag, email, ib.Protocol, wantUUID, wantFlow); err != nil {
					resp.Errors = append(resp.Errors, fmt.Sprintf("replace-add %s on %s: %v", email, ib.Tag, err))
					continue
				}
				resp.Updated++
			}
		}
	}
	return resp, nil
}

func (e *LocalExecutor) SyncUser(ctx context.Context, req SyncUserReq) (SyncUserResp, error) {
	var resp SyncUserResp
	for _, t := range req.Targets {
		if !t.ShouldHave || req.RemoveFirst {
			if err := e.client.RemoveUser(ctx, t.Tag, req.Email); err != nil {
				resp.Errors = append(resp.Errors, fmt.Sprintf("%s remove: %v", t.Tag, err))
			}
		}
		if t.ShouldHave {
			flow := normalizeFlow(t.Protocol, t.Flow)
			if err := e.client.AddUser(ctx, t.Tag, req.Email, t.Protocol, req.UUID, flow); err != nil {
				resp.Errors = append(resp.Errors, fmt.Sprintf("%s add: %v", t.Tag, err))
			}
		}
	}
	return resp, nil
}

func (e *LocalExecutor) CollectStats(ctx context.Context, reset bool) ([]xrayapi.StatEntry, error) {
	return e.client.QueryStats(ctx, "", reset)
}

func (e *LocalExecutor) GetOnline(ctx context.Context, userEmails []string) ([]OnlineUserEntry, error) {
	allowed := make(map[string]struct{}, len(userEmails))
	for _, email := range userEmails {
		allowed[email] = struct{}{}
	}
	if len(allowed) == 0 {
		return []OnlineUserEntry{}, nil
	}

	statsUsers, err := e.client.GetUsersStats(ctx, false, false)
	if err != nil {
		return nil, err
	}
	type userAgg struct {
		idx   int
		ipIdx map[string]int
	}
	out := make([]OnlineUserEntry, 0, len(statsUsers))
	byEmail := make(map[string]*userAgg, len(statsUsers))
	for _, us := range statsUsers {
		if _, ok := allowed[us.Email]; !ok || len(us.IPs) == 0 {
			continue
		}
		for _, ip := range us.IPs {
			if ip.IP == "" {
				continue
			}
			agg := byEmail[us.Email]
			if agg == nil {
				agg = &userAgg{idx: len(out), ipIdx: make(map[string]int, len(us.IPs))}
				byEmail[us.Email] = agg
				out = append(out, OnlineUserEntry{Email: us.Email})
			}
			entry := &out[agg.idx]
			if pos, dup := agg.ipIdx[ip.IP]; dup {
				if ip.LastSeen > entry.IPs[pos].LastSeen {
					entry.IPs[pos].LastSeen = ip.LastSeen
				}
				continue
			}
			agg.ipIdx[ip.IP] = len(entry.IPs)
			entry.IPs = append(entry.IPs, OnlineUserIP{IP: ip.IP, LastSeen: ip.LastSeen})
			entry.Count = len(entry.IPs)
		}
	}
	return out, nil
}

func (e *LocalExecutor) GetRuntime(ctx context.Context) (GetRuntimeResp, error) {
	var resp GetRuntimeResp
	if e.versions != nil {
		resp.XrayVersion, resp.VersionNote = e.versions.DetectLocalVersion(ctx)
	} else {
		resp.VersionNote = e.remoteNote
	}
	if sys, err := e.client.GetSysStats(ctx); err == nil {
		resp.UptimeSec = sys.UptimeSec
		resp.AllocBytes = sys.AllocBytes
		resp.NumGoroutine = sys.NumGoroutine
	}
	return resp, nil
}

func normalizeFlow(protocol, flow string) string {
	if protocol == "vless" {
		return strings.TrimSpace(flow)
	}
	return ""
}
