package xrayapi

import (
	"context"
	"fmt"
	"strings"
	"time"

	"google.golang.org/grpc"
	"google.golang.org/grpc/backoff"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/connectivity"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/grpc/status"
)

type Client interface {
	AddUser(ctx context.Context, inboundTag, email, protocol, uuid, flow string) error
	RemoveUser(ctx context.Context, inboundTag, email string) error
	GetInboundUsers(ctx context.Context, inboundTag string) ([]InboundUser, error)
	ListInbounds(ctx context.Context) ([]InboundInfo, error)
	QueryStats(ctx context.Context, pattern string, reset bool) ([]StatEntry, error)
	GetSysStats(ctx context.Context) (SysStats, error)
	GetStatsOnline(ctx context.Context, name string) (int64, error)
	GetStatsOnlineIPList(ctx context.Context, name string) (map[string]int64, error)
	GetAllOnlineUsers(ctx context.Context) ([]string, error)
	GetUsersStats(ctx context.Context, includeTraffic, reset bool) ([]UserOnlineStat, error)
	ResetConnectBackoff(ctx context.Context)
	Close() error
}

type GRPCClient struct {
	conn *grpc.ClientConn
}

func DialGRPC(addr string) (Client, error) {
	target := strings.TrimSpace(addr)
	if target != "" && !strings.Contains(target, "://") {
		target = "dns:///" + target
	}
	conn, err := grpc.NewClient(
		target,
		grpc.WithTransportCredentials(insecure.NewCredentials()),
		grpc.WithDefaultCallOptions(grpc.ForceCodec(RawProtoCodec{})),
		grpc.WithConnectParams(grpc.ConnectParams{
			Backoff: backoff.Config{
				BaseDelay:  500 * time.Millisecond,
				Multiplier: 1.6,
				Jitter:     0.2,
				MaxDelay:   5 * time.Second,
			},
			MinConnectTimeout: 3 * time.Second,
		}),
	)
	if err != nil {
		return nil, fmt.Errorf("dial xray grpc %s: %w", addr, err)
	}
	return &GRPCClient{conn: conn}, nil
}

func (c *GRPCClient) Close() error {
	return c.conn.Close()
}

// ConnectivityState returns the underlying gRPC connection state (used by diagnostics/tests).
func (c *GRPCClient) ConnectivityState() connectivity.State {
	if c.conn == nil {
		return connectivity.Shutdown
	}
	return c.conn.GetState()
}

// ResetConnectBackoff wakes up subchannels sleeping in TRANSIENT_FAILURE backoff
// and waits briefly if the channel is still in TRANSIENT_FAILURE so an immediately
// following fail-fast RPC does not hit the stale error picker.
func (c *GRPCClient) ResetConnectBackoff(ctx context.Context) {
	if c.conn == nil {
		return
	}
	c.conn.ResetConnectBackoff()
	c.conn.Connect()
	if c.conn.GetState() == connectivity.TransientFailure {
		waitCtx, cancel := context.WithTimeout(ctx, 200*time.Millisecond)
		defer cancel()
		_ = c.conn.WaitForStateChange(waitCtx, connectivity.TransientFailure)
	}
}

func (c *GRPCClient) AddUser(ctx context.Context, inboundTag, email, protocol, uuid, flow string) error {
	payload, err := encodeAlterInboundAddUser(inboundTag, email, protocol, uuid, flow)
	if err != nil {
		return err
	}
	ctx, cancel := withDefaultTimeout(ctx, 5*time.Second)
	defer cancel()

	var resp RawMessage
	err = c.conn.Invoke(ctx, MethodAlterInbound, &RawMessage{Data: payload}, &resp)
	if err != nil && isAlreadyExistsErr(err) {
		return nil
	}
	return err
}

func (c *GRPCClient) RemoveUser(ctx context.Context, inboundTag, email string) error {
	payload := encodeAlterInboundRemoveUser(inboundTag, email)
	ctx, cancel := withDefaultTimeout(ctx, 5*time.Second)
	defer cancel()

	var resp RawMessage
	err := c.conn.Invoke(ctx, MethodAlterInbound, &RawMessage{Data: payload}, &resp)
	if err != nil && isNotFoundErr(err) {
		return nil
	}
	return err
}

func (c *GRPCClient) GetInboundUsers(ctx context.Context, inboundTag string) ([]InboundUser, error) {
	payload := encodeGetInboundUserRequest(inboundTag, "")
	ctx, cancel := withDefaultTimeout(ctx, 5*time.Second)
	defer cancel()

	var resp RawMessage
	if err := c.conn.Invoke(ctx, MethodGetInboundUsers, &RawMessage{Data: payload}, &resp); err != nil {
		return nil, err
	}
	return decodeGetInboundUserResponse(resp.Data)
}

func (c *GRPCClient) ListInbounds(ctx context.Context) ([]InboundInfo, error) {
	payload := encodeListInboundsRequest(false)
	ctx, cancel := withDefaultTimeout(ctx, 5*time.Second)
	defer cancel()

	var resp RawMessage
	if err := c.conn.Invoke(ctx, MethodListInbounds, &RawMessage{Data: payload}, &resp); err != nil {
		return nil, err
	}
	return decodeListInboundsResponse(resp.Data)
}

func (c *GRPCClient) QueryStats(ctx context.Context, pattern string, reset bool) ([]StatEntry, error) {
	payload := encodeQueryStatsRequest(pattern, reset)
	ctx, cancel := withDefaultTimeout(ctx, 5*time.Second)
	defer cancel()

	var resp RawMessage
	if err := c.conn.Invoke(ctx, MethodQueryStats, &RawMessage{Data: payload}, &resp); err != nil {
		return nil, err
	}
	return decodeQueryStatsResponse(resp.Data)
}

func (c *GRPCClient) GetSysStats(ctx context.Context) (SysStats, error) {
	ctx, cancel := withDefaultTimeout(ctx, 3*time.Second)
	defer cancel()

	var resp RawMessage
	if err := c.conn.Invoke(ctx, MethodGetSysStats, &RawMessage{}, &resp); err != nil {
		return SysStats{}, err
	}
	return decodeSysStatsResponse(resp.Data)
}

func (c *GRPCClient) GetStatsOnline(ctx context.Context, name string) (int64, error) {
	payload := encodeGetStatsRequest(name, false)
	ctx, cancel := withDefaultTimeout(ctx, 3*time.Second)
	defer cancel()

	var resp RawMessage
	err := c.conn.Invoke(ctx, MethodGetStatsOnline, &RawMessage{Data: payload}, &resp)
	if err != nil {
		if isNotFoundErr(err) {
			return 0, nil
		}
		return 0, err
	}
	st, err := decodeGetStatsResponse(resp.Data)
	if err != nil {
		return 0, err
	}
	return st.Value, nil
}

func (c *GRPCClient) GetStatsOnlineIPList(ctx context.Context, name string) (map[string]int64, error) {
	payload := encodeGetStatsRequest(name, false)
	ctx, cancel := withDefaultTimeout(ctx, 3*time.Second)
	defer cancel()

	var resp RawMessage
	err := c.conn.Invoke(ctx, MethodGetStatsOnlineIPList, &RawMessage{Data: payload}, &resp)
	if err != nil {
		if isNotFoundErr(err) {
			return map[string]int64{}, nil
		}
		return nil, err
	}
	return decodeGetStatsOnlineIPListResponse(resp.Data)
}

func (c *GRPCClient) GetAllOnlineUsers(ctx context.Context) ([]string, error) {
	ctx, cancel := withDefaultTimeout(ctx, 3*time.Second)
	defer cancel()

	var resp RawMessage
	if err := c.conn.Invoke(ctx, MethodGetAllOnlineUsers, &RawMessage{}, &resp); err != nil {
		return nil, err
	}
	return decodeGetAllOnlineUsersResponse(resp.Data)
}

func (c *GRPCClient) GetUsersStats(ctx context.Context, includeTraffic, reset bool) ([]UserOnlineStat, error) {
	payload := encodeGetUsersStatsRequest(includeTraffic, reset)
	ctx, cancel := withDefaultTimeout(ctx, 3*time.Second)
	defer cancel()

	var resp RawMessage
	if err := c.conn.Invoke(ctx, MethodGetUsersStats, &RawMessage{Data: payload}, &resp); err != nil {
		return nil, err
	}
	return decodeGetUsersStatsResponse(resp.Data)
}

func IsUnimplementedErr(err error) bool {
	if err == nil {
		return false
	}
	if st, ok := status.FromError(err); ok && st.Code() == codes.Unimplemented {
		return true
	}
	return strings.Contains(strings.ToLower(err.Error()), "unimplemented")
}

func withDefaultTimeout(ctx context.Context, d time.Duration) (context.Context, context.CancelFunc) {
	if _, ok := ctx.Deadline(); ok {
		return ctx, func() {}
	}
	return context.WithTimeout(ctx, d)
}

func isAlreadyExistsErr(err error) bool {
	if err == nil {
		return false
	}
	msg := strings.ToLower(err.Error())
	return strings.Contains(msg, "already exists")
}

func isNotFoundErr(err error) bool {
	if err == nil {
		return false
	}
	msg := strings.ToLower(err.Error())
	return strings.Contains(msg, "not found") || strings.Contains(msg, "not exist")
}
