package xray

import (
	"google.golang.org/protobuf/encoding/protowire"

	"subman/internal/xrayapi"
)

// Type and function aliases re-exported from internal/xrayapi so existing callers
// in internal/api, cmd/subman, and tests keep working unchanged while cmd/subman-agent
// can import internal/xrayapi directly with zero DB/SQLite dependencies.
type (
	Client            = xrayapi.Client
	GRPCClient        = xrayapi.GRPCClient
	InboundUser       = xrayapi.InboundUser
	InboundInfo       = xrayapi.InboundInfo
	StatEntry         = xrayapi.StatEntry
	SysStats          = xrayapi.SysStats
	UserOnlineIPEntry = xrayapi.UserOnlineIPEntry
	UserOnlineStat    = xrayapi.UserOnlineStat
	LatestReleaseInfo = xrayapi.LatestReleaseInfo
	ServerRuntimeInfo = xrayapi.ServerRuntimeInfo
	VersionTracker    = xrayapi.VersionTracker
	rawMessage        = xrayapi.RawMessage
	rawProtoCodec     = xrayapi.RawProtoCodec
)

const (
	MethodAlterInbound         = xrayapi.MethodAlterInbound
	MethodGetInboundUsers      = xrayapi.MethodGetInboundUsers
	MethodListInbounds         = xrayapi.MethodListInbounds
	MethodQueryStats           = xrayapi.MethodQueryStats
	MethodGetSysStats          = xrayapi.MethodGetSysStats
	MethodGetStatsOnline       = xrayapi.MethodGetStatsOnline
	MethodGetStatsOnlineIPList = xrayapi.MethodGetStatsOnlineIPList
	MethodGetAllOnlineUsers    = xrayapi.MethodGetAllOnlineUsers
	MethodGetUsersStats        = xrayapi.MethodGetUsersStats
	TypeAddUserOperation       = xrayapi.TypeAddUserOperation
	TypeRemoveUserOperation    = xrayapi.TypeRemoveUserOperation
	TypeVLESSInboundConfig     = xrayapi.TypeVLESSInboundConfig
)

var (
	DialGRPC               = xrayapi.DialGRPC
	NewVersionTracker      = xrayapi.NewVersionTracker
	IsLoopbackAddr         = xrayapi.IsLoopbackAddr
	ParseXrayVersionOutput = xrayapi.ParseXrayVersionOutput
	isUnimplementedErr     = xrayapi.IsUnimplementedErr
)

func appendStringField(b []byte, num protowire.Number, s string) []byte {
	return xrayapi.AppendStringField(b, num, s)
}

func appendBytesField(b []byte, num protowire.Number, v []byte) []byte {
	return xrayapi.AppendBytesField(b, num, v)
}

func appendVarintField(b []byte, num protowire.Number, v uint64) []byte {
	return xrayapi.AppendVarintField(b, num, v)
}

func encodeTypedMessage(typeName string, value []byte) []byte {
	return xrayapi.EncodeTypedMessage(typeName, value)
}

func decodeTypedMessage(b []byte) (string, []byte, error) {
	return xrayapi.DecodeTypedMessage(b)
}

func encodeUser(level uint32, email, protocol, uuid, flow string) ([]byte, error) {
	return xrayapi.EncodeUser(level, email, protocol, uuid, flow)
}

func decodeUser(b []byte) (InboundUser, error) {
	return xrayapi.DecodeUser(b)
}
