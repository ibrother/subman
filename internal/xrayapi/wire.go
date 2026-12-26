package xrayapi

import (
	"fmt"

	"google.golang.org/protobuf/encoding/protowire"
)

const (
	TypeAddUserOperation    = "xray.app.proxyman.command.AddUserOperation"
	TypeRemoveUserOperation = "xray.app.proxyman.command.RemoveUserOperation"
	TypeVLESSAccount        = "xray.proxy.vless.Account"
	TypeVMessAccount        = "xray.proxy.vmess.Account"
	TypeVLESSInboundConfig  = "xray.proxy.vless.inbound.Config"
	TypeVMessInboundConfig  = "xray.proxy.vmess.inbound.Config"

	MethodAlterInbound         = "/xray.app.proxyman.command.HandlerService/AlterInbound"
	MethodGetInboundUsers      = "/xray.app.proxyman.command.HandlerService/GetInboundUsers"
	MethodListInbounds         = "/xray.app.proxyman.command.HandlerService/ListInbounds"
	MethodQueryStats           = "/xray.app.stats.command.StatsService/QueryStats"
	MethodGetSysStats          = "/xray.app.stats.command.StatsService/GetSysStats"
	MethodGetStatsOnline       = "/xray.app.stats.command.StatsService/GetStatsOnline"
	MethodGetStatsOnlineIPList = "/xray.app.stats.command.StatsService/GetStatsOnlineIpList"
	MethodGetAllOnlineUsers    = "/xray.app.stats.command.StatsService/GetAllOnlineUsers"
	MethodGetUsersStats        = "/xray.app.stats.command.StatsService/GetUsersStats"
)

// RawMessage carries pre-encoded protobuf wire bytes for the standard "proto" gRPC content subtype.
type RawMessage struct {
	Data []byte
}

// RawProtoCodec is a gRPC codec for RawMessage.
type RawProtoCodec struct{}

func (RawProtoCodec) Name() string { return "proto" }

func (RawProtoCodec) Marshal(v any) ([]byte, error) {
	m, ok := v.(*RawMessage)
	if !ok {
		return nil, fmt.Errorf("xray rawProtoCodec: unexpected type %T", v)
	}
	return m.Data, nil
}

func (RawProtoCodec) Unmarshal(data []byte, v any) error {
	m, ok := v.(*RawMessage)
	if !ok {
		return fmt.Errorf("xray rawProtoCodec: unexpected type %T", v)
	}
	m.Data = append(m.Data[:0], data...)
	return nil
}

type InboundUser struct {
	Level uint32
	Email string
	UUID  string
	Flow  string
}

type InboundInfo struct {
	Tag      string
	Protocol string // "vless" or "vmess" for supported proxy inbounds; "" otherwise
}

type StatEntry struct {
	Name  string
	Value int64
}

type SysStats struct {
	NumGoroutine uint32 `json:"num_goroutine"`
	AllocBytes   uint64 `json:"alloc_bytes"`
	UptimeSec    uint32 `json:"uptime_sec"`
}

type UserOnlineIPEntry struct {
	IP       string
	LastSeen int64
}

type UserOnlineStat struct {
	Email string
	IPs   []UserOnlineIPEntry
}

// AppendStringField encodes a protobuf string field.
func AppendStringField(b []byte, num protowire.Number, s string) []byte {
	return appendStringField(b, num, s)
}

// AppendBytesField encodes a protobuf bytes field.
func AppendBytesField(b []byte, num protowire.Number, v []byte) []byte {
	return appendBytesField(b, num, v)
}

// AppendVarintField encodes a protobuf varint field.
func AppendVarintField(b []byte, num protowire.Number, v uint64) []byte {
	return appendVarintField(b, num, v)
}

// EncodeTypedMessage encodes an Xray TypedMessage.
func EncodeTypedMessage(typeName string, value []byte) []byte {
	return encodeTypedMessage(typeName, value)
}

// DecodeTypedMessage decodes an Xray TypedMessage.
func DecodeTypedMessage(b []byte) (typeName string, value []byte, err error) {
	return decodeTypedMessage(b)
}

// EncodeUser encodes an Xray protocol.User protobuf message.
func EncodeUser(level uint32, email, protocol, uuid, flow string) ([]byte, error) {
	return encodeUser(level, email, protocol, uuid, flow)
}

// DecodeUser decodes an Xray protocol.User protobuf message.
func DecodeUser(b []byte) (InboundUser, error) {
	return decodeUser(b)
}

func appendStringField(b []byte, num protowire.Number, s string) []byte {
	if s == "" {
		return b
	}
	b = protowire.AppendTag(b, num, protowire.BytesType)
	return protowire.AppendString(b, s)
}

func appendBytesField(b []byte, num protowire.Number, v []byte) []byte {
	if len(v) == 0 {
		return b
	}
	b = protowire.AppendTag(b, num, protowire.BytesType)
	return protowire.AppendBytes(b, v)
}

func appendVarintField(b []byte, num protowire.Number, v uint64) []byte {
	if v == 0 {
		return b
	}
	b = protowire.AppendTag(b, num, protowire.VarintType)
	return protowire.AppendVarint(b, v)
}

func encodeTypedMessage(typeName string, value []byte) []byte {
	var b []byte
	b = appendStringField(b, 1, typeName)
	b = appendBytesField(b, 2, value)
	return b
}

func decodeTypedMessage(b []byte) (typeName string, value []byte, err error) {
	for len(b) > 0 {
		num, typ, n := protowire.ConsumeTag(b)
		if n < 0 {
			return "", nil, protowire.ParseError(n)
		}
		b = b[n:]
		switch {
		case num == 1 && typ == protowire.BytesType:
			s, m := protowire.ConsumeString(b)
			if m < 0 {
				return "", nil, protowire.ParseError(m)
			}
			typeName = s
			b = b[m:]
		case num == 2 && typ == protowire.BytesType:
			v, m := protowire.ConsumeBytes(b)
			if m < 0 {
				return "", nil, protowire.ParseError(m)
			}
			value = v
			b = b[m:]
		default:
			m := protowire.ConsumeFieldValue(num, typ, b)
			if m < 0 {
				return "", nil, protowire.ParseError(m)
			}
			b = b[m:]
		}
	}
	return typeName, value, nil
}

func encodeAccount(protocol, uuid, flow string) (string, []byte, error) {
	var b []byte
	switch protocol {
	case "vless":
		b = appendStringField(b, 1, uuid)
		b = appendStringField(b, 2, flow)
		b = appendStringField(b, 3, "none")
		return TypeVLESSAccount, b, nil
	case "vmess":
		b = appendStringField(b, 1, uuid)
		return TypeVMessAccount, b, nil
	default:
		return "", nil, fmt.Errorf("unsupported xray protocol %q", protocol)
	}
}

func decodeAccount(typeName string, b []byte) (uuid, flow string, err error) {
	for len(b) > 0 {
		num, typ, n := protowire.ConsumeTag(b)
		if n < 0 {
			return "", "", protowire.ParseError(n)
		}
		b = b[n:]
		switch {
		case num == 1 && typ == protowire.BytesType:
			s, m := protowire.ConsumeString(b)
			if m < 0 {
				return "", "", protowire.ParseError(m)
			}
			uuid = s
			b = b[m:]
		case num == 2 && typ == protowire.BytesType && typeName == TypeVLESSAccount:
			s, m := protowire.ConsumeString(b)
			if m < 0 {
				return "", "", protowire.ParseError(m)
			}
			flow = s
			b = b[m:]
		default:
			m := protowire.ConsumeFieldValue(num, typ, b)
			if m < 0 {
				return "", "", protowire.ParseError(m)
			}
			b = b[m:]
		}
	}
	return uuid, flow, nil
}

func encodeUser(level uint32, email, protocol, uuid, flow string) ([]byte, error) {
	accType, accBytes, err := encodeAccount(protocol, uuid, flow)
	if err != nil {
		return nil, err
	}
	var b []byte
	b = appendVarintField(b, 1, uint64(level))
	b = appendStringField(b, 2, email)
	b = appendBytesField(b, 3, encodeTypedMessage(accType, accBytes))
	return b, nil
}

func decodeUser(b []byte) (InboundUser, error) {
	var u InboundUser
	for len(b) > 0 {
		num, typ, n := protowire.ConsumeTag(b)
		if n < 0 {
			return u, protowire.ParseError(n)
		}
		b = b[n:]
		switch {
		case num == 1 && typ == protowire.VarintType:
			v, m := protowire.ConsumeVarint(b)
			if m < 0 {
				return u, protowire.ParseError(m)
			}
			u.Level = uint32(v)
			b = b[m:]
		case num == 2 && typ == protowire.BytesType:
			s, m := protowire.ConsumeString(b)
			if m < 0 {
				return u, protowire.ParseError(m)
			}
			u.Email = s
			b = b[m:]
		case num == 3 && typ == protowire.BytesType:
			rawTM, m := protowire.ConsumeBytes(b)
			if m < 0 {
				return u, protowire.ParseError(m)
			}
			tName, tVal, err := decodeTypedMessage(rawTM)
			if err != nil {
				return u, err
			}
			u.UUID, u.Flow, err = decodeAccount(tName, tVal)
			if err != nil {
				return u, err
			}
			b = b[m:]
		default:
			m := protowire.ConsumeFieldValue(num, typ, b)
			if m < 0 {
				return u, protowire.ParseError(m)
			}
			b = b[m:]
		}
	}
	return u, nil
}

func encodeAlterInboundAddUser(tag, email, protocol, uuid, flow string) ([]byte, error) {
	userBytes, err := encodeUser(0, email, protocol, uuid, flow)
	if err != nil {
		return nil, err
	}
	var addOp []byte
	addOp = appendBytesField(addOp, 1, userBytes)

	var req []byte
	req = appendStringField(req, 1, tag)
	req = appendBytesField(req, 2, encodeTypedMessage(TypeAddUserOperation, addOp))
	return req, nil
}

func encodeAlterInboundRemoveUser(tag, email string) []byte {
	var remOp []byte
	remOp = appendStringField(remOp, 1, email)

	var req []byte
	req = appendStringField(req, 1, tag)
	req = appendBytesField(req, 2, encodeTypedMessage(TypeRemoveUserOperation, remOp))
	return req
}

func encodeGetInboundUserRequest(tag, email string) []byte {
	var req []byte
	req = appendStringField(req, 1, tag)
	req = appendStringField(req, 2, email)
	return req
}

func decodeGetInboundUserResponse(b []byte) ([]InboundUser, error) {
	var users []InboundUser
	for len(b) > 0 {
		num, typ, n := protowire.ConsumeTag(b)
		if n < 0 {
			return nil, protowire.ParseError(n)
		}
		b = b[n:]
		if num == 1 && typ == protowire.BytesType {
			rawU, m := protowire.ConsumeBytes(b)
			if m < 0 {
				return nil, protowire.ParseError(m)
			}
			u, err := decodeUser(rawU)
			if err != nil {
				return nil, err
			}
			users = append(users, u)
			b = b[m:]
		} else {
			m := protowire.ConsumeFieldValue(num, typ, b)
			if m < 0 {
				return nil, protowire.ParseError(m)
			}
			b = b[m:]
		}
	}
	return users, nil
}

func encodeListInboundsRequest(isOnlyTags bool) []byte {
	var req []byte
	if isOnlyTags {
		req = appendVarintField(req, 1, 1)
	}
	return req
}

func decodeInboundHandlerConfig(b []byte) (InboundInfo, error) {
	var info InboundInfo
	for len(b) > 0 {
		num, typ, n := protowire.ConsumeTag(b)
		if n < 0 {
			return info, protowire.ParseError(n)
		}
		b = b[n:]
		switch {
		case num == 1 && typ == protowire.BytesType:
			s, m := protowire.ConsumeString(b)
			if m < 0 {
				return info, protowire.ParseError(m)
			}
			info.Tag = s
			b = b[m:]
		case num == 3 && typ == protowire.BytesType:
			rawTM, m := protowire.ConsumeBytes(b)
			if m < 0 {
				return info, protowire.ParseError(m)
			}
			tName, _, err := decodeTypedMessage(rawTM)
			if err != nil {
				return info, err
			}
			switch tName {
			case TypeVLESSInboundConfig:
				info.Protocol = "vless"
			case TypeVMessInboundConfig:
				info.Protocol = "vmess"
			}
			b = b[m:]
		default:
			m := protowire.ConsumeFieldValue(num, typ, b)
			if m < 0 {
				return info, protowire.ParseError(m)
			}
			b = b[m:]
		}
	}
	return info, nil
}

func decodeListInboundsResponse(b []byte) ([]InboundInfo, error) {
	var out []InboundInfo
	for len(b) > 0 {
		num, typ, n := protowire.ConsumeTag(b)
		if n < 0 {
			return nil, protowire.ParseError(n)
		}
		b = b[n:]
		if num == 1 && typ == protowire.BytesType {
			rawCfg, m := protowire.ConsumeBytes(b)
			if m < 0 {
				return nil, protowire.ParseError(m)
			}
			info, err := decodeInboundHandlerConfig(rawCfg)
			if err != nil {
				return nil, err
			}
			if info.Tag != "" {
				out = append(out, info)
			}
			b = b[m:]
		} else {
			m := protowire.ConsumeFieldValue(num, typ, b)
			if m < 0 {
				return nil, protowire.ParseError(m)
			}
			b = b[m:]
		}
	}
	return out, nil
}

func encodeQueryStatsRequest(pattern string, reset bool) []byte {
	var req []byte
	req = appendStringField(req, 1, pattern)
	if reset {
		req = appendVarintField(req, 2, 1)
	}
	return req
}

func decodeStat(b []byte) (StatEntry, error) {
	var s StatEntry
	for len(b) > 0 {
		num, typ, n := protowire.ConsumeTag(b)
		if n < 0 {
			return s, protowire.ParseError(n)
		}
		b = b[n:]
		switch {
		case num == 1 && typ == protowire.BytesType:
			name, m := protowire.ConsumeString(b)
			if m < 0 {
				return s, protowire.ParseError(m)
			}
			s.Name = name
			b = b[m:]
		case num == 2 && typ == protowire.VarintType:
			v, m := protowire.ConsumeVarint(b)
			if m < 0 {
				return s, protowire.ParseError(m)
			}
			s.Value = int64(v)
			b = b[m:]
		default:
			m := protowire.ConsumeFieldValue(num, typ, b)
			if m < 0 {
				return s, protowire.ParseError(m)
			}
			b = b[m:]
		}
	}
	return s, nil
}

func decodeQueryStatsResponse(b []byte) ([]StatEntry, error) {
	var stats []StatEntry
	for len(b) > 0 {
		num, typ, n := protowire.ConsumeTag(b)
		if n < 0 {
			return nil, protowire.ParseError(n)
		}
		b = b[n:]
		if num == 1 && typ == protowire.BytesType {
			rawS, m := protowire.ConsumeBytes(b)
			if m < 0 {
				return nil, protowire.ParseError(m)
			}
			st, err := decodeStat(rawS)
			if err != nil {
				return nil, err
			}
			stats = append(stats, st)
			b = b[m:]
		} else {
			m := protowire.ConsumeFieldValue(num, typ, b)
			if m < 0 {
				return nil, protowire.ParseError(m)
			}
			b = b[m:]
		}
	}
	return stats, nil
}

func encodeGetStatsRequest(name string, reset bool) []byte {
	var req []byte
	req = appendStringField(req, 1, name)
	if reset {
		req = appendVarintField(req, 2, 1)
	}
	return req
}

func decodeGetStatsResponse(b []byte) (StatEntry, error) {
	var st StatEntry
	for len(b) > 0 {
		num, typ, n := protowire.ConsumeTag(b)
		if n < 0 {
			return st, protowire.ParseError(n)
		}
		b = b[n:]
		if num == 1 && typ == protowire.BytesType {
			rawS, m := protowire.ConsumeBytes(b)
			if m < 0 {
				return st, protowire.ParseError(m)
			}
			parsed, err := decodeStat(rawS)
			if err != nil {
				return st, err
			}
			st = parsed
			b = b[m:]
		} else {
			m := protowire.ConsumeFieldValue(num, typ, b)
			if m < 0 {
				return st, protowire.ParseError(m)
			}
			b = b[m:]
		}
	}
	return st, nil
}

func decodeMapStringInt64Entry(b []byte) (string, int64, error) {
	var k string
	var v int64
	for len(b) > 0 {
		num, typ, n := protowire.ConsumeTag(b)
		if n < 0 {
			return "", 0, protowire.ParseError(n)
		}
		b = b[n:]
		switch {
		case num == 1 && typ == protowire.BytesType:
			s, m := protowire.ConsumeString(b)
			if m < 0 {
				return "", 0, protowire.ParseError(m)
			}
			k = s
			b = b[m:]
		case num == 2 && typ == protowire.VarintType:
			uv, m := protowire.ConsumeVarint(b)
			if m < 0 {
				return "", 0, protowire.ParseError(m)
			}
			v = int64(uv)
			b = b[m:]
		default:
			m := protowire.ConsumeFieldValue(num, typ, b)
			if m < 0 {
				return "", 0, protowire.ParseError(m)
			}
			b = b[m:]
		}
	}
	return k, v, nil
}

func decodeGetStatsOnlineIPListResponse(b []byte) (map[string]int64, error) {
	ips := make(map[string]int64)
	for len(b) > 0 {
		num, typ, n := protowire.ConsumeTag(b)
		if n < 0 {
			return nil, protowire.ParseError(n)
		}
		b = b[n:]
		if num == 2 && typ == protowire.BytesType {
			entry, m := protowire.ConsumeBytes(b)
			if m < 0 {
				return nil, protowire.ParseError(m)
			}
			ip, ts, err := decodeMapStringInt64Entry(entry)
			if err != nil {
				return nil, err
			}
			if ip != "" {
				ips[ip] = ts
			}
			b = b[m:]
		} else {
			m := protowire.ConsumeFieldValue(num, typ, b)
			if m < 0 {
				return nil, protowire.ParseError(m)
			}
			b = b[m:]
		}
	}
	return ips, nil
}

func decodeSysStatsResponse(b []byte) (SysStats, error) {
	var s SysStats
	for len(b) > 0 {
		num, typ, n := protowire.ConsumeTag(b)
		if n < 0 {
			return s, protowire.ParseError(n)
		}
		b = b[n:]
		if typ == protowire.VarintType {
			v, m := protowire.ConsumeVarint(b)
			if m < 0 {
				return s, protowire.ParseError(m)
			}
			switch num {
			case 1:
				s.NumGoroutine = uint32(v)
			case 3:
				s.AllocBytes = v
			case 10:
				s.UptimeSec = uint32(v)
			}
			b = b[m:]
		} else {
			m := protowire.ConsumeFieldValue(num, typ, b)
			if m < 0 {
				return s, protowire.ParseError(m)
			}
			b = b[m:]
		}
	}
	return s, nil
}

func decodeGetAllOnlineUsersResponse(b []byte) ([]string, error) {
	var users []string
	for len(b) > 0 {
		num, typ, n := protowire.ConsumeTag(b)
		if n < 0 {
			return nil, protowire.ParseError(n)
		}
		b = b[n:]
		if num == 1 && typ == protowire.BytesType {
			s, m := protowire.ConsumeString(b)
			if m < 0 {
				return nil, protowire.ParseError(m)
			}
			if s != "" {
				users = append(users, s)
			}
			b = b[m:]
		} else {
			m := protowire.ConsumeFieldValue(num, typ, b)
			if m < 0 {
				return nil, protowire.ParseError(m)
			}
			b = b[m:]
		}
	}
	return users, nil
}

func encodeGetUsersStatsRequest(includeTraffic, reset bool) []byte {
	var req []byte
	if includeTraffic {
		req = appendVarintField(req, 1, 1)
	}
	if reset {
		req = appendVarintField(req, 2, 1)
	}
	return req
}

func decodeOnlineIPEntry(b []byte) (UserOnlineIPEntry, error) {
	var entry UserOnlineIPEntry
	for len(b) > 0 {
		num, typ, n := protowire.ConsumeTag(b)
		if n < 0 {
			return entry, protowire.ParseError(n)
		}
		b = b[n:]
		switch {
		case num == 1 && typ == protowire.BytesType:
			s, m := protowire.ConsumeString(b)
			if m < 0 {
				return entry, protowire.ParseError(m)
			}
			entry.IP = s
			b = b[m:]
		case num == 2 && typ == protowire.VarintType:
			v, m := protowire.ConsumeVarint(b)
			if m < 0 {
				return entry, protowire.ParseError(m)
			}
			entry.LastSeen = int64(v)
			b = b[m:]
		default:
			m := protowire.ConsumeFieldValue(num, typ, b)
			if m < 0 {
				return entry, protowire.ParseError(m)
			}
			b = b[m:]
		}
	}
	return entry, nil
}

func decodeUserStat(b []byte) (UserOnlineStat, error) {
	var u UserOnlineStat
	for len(b) > 0 {
		num, typ, n := protowire.ConsumeTag(b)
		if n < 0 {
			return u, protowire.ParseError(n)
		}
		b = b[n:]
		switch {
		case num == 1 && typ == protowire.BytesType:
			s, m := protowire.ConsumeString(b)
			if m < 0 {
				return u, protowire.ParseError(m)
			}
			u.Email = s
			b = b[m:]
		case num == 2 && typ == protowire.BytesType:
			rawIP, m := protowire.ConsumeBytes(b)
			if m < 0 {
				return u, protowire.ParseError(m)
			}
			entry, err := decodeOnlineIPEntry(rawIP)
			if err != nil {
				return u, err
			}
			if entry.IP != "" {
				u.IPs = append(u.IPs, entry)
			}
			b = b[m:]
		default:
			m := protowire.ConsumeFieldValue(num, typ, b)
			if m < 0 {
				return u, protowire.ParseError(m)
			}
			b = b[m:]
		}
	}
	return u, nil
}

func decodeGetUsersStatsResponse(b []byte) ([]UserOnlineStat, error) {
	var users []UserOnlineStat
	for len(b) > 0 {
		num, typ, n := protowire.ConsumeTag(b)
		if n < 0 {
			return nil, protowire.ParseError(n)
		}
		b = b[n:]
		if num == 1 && typ == protowire.BytesType {
			rawU, m := protowire.ConsumeBytes(b)
			if m < 0 {
				return nil, protowire.ParseError(m)
			}
			u, err := decodeUserStat(rawU)
			if err != nil {
				return nil, err
			}
			users = append(users, u)
			b = b[m:]
		} else {
			m := protowire.ConsumeFieldValue(num, typ, b)
			if m < 0 {
				return nil, protowire.ParseError(m)
			}
			b = b[m:]
		}
	}
	return users, nil
}
