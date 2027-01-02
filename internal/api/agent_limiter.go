package api

import (
	"net"
	"net/http"
	"strings"
	"sync"
	"time"
)

const (
	agentLimiterWindow          = time.Minute
	agentLimiterMaxPerIP        = 10
	agentLimiterMaxTrackedIPs   = 4096
	agentLimiterEvictBatchLimit = 64
	agentMaxPerIPHandshake      = 4
	agentMaxConcurrentHandshake = 32
)

// agentHandshakeLimiter tracks failed PQ WebSocket handshakes strictly per source IP
// within a sliding 1-minute window and enforces both per-IP and global in-flight handshake
// concurrency caps (anti-slowloris). Failed handshakes from one IP never lock out healthy
// agents connecting from other IPs, and memory is strictly bounded against OOM.
type agentHandshakeLimiter struct {
	mu                sync.Mutex
	window            time.Duration
	maxPerIP          int
	maxTrackedIP      int
	maxPerIPInflight  int
	maxGlobalInflight int

	inflightGlobal int
	inflightPerIP  map[string]int
	perIP          map[string][]time.Time
}

func newAgentHandshakeLimiter(window time.Duration, maxPerIP, maxPerIPInflight, maxGlobalInflight int) *agentHandshakeLimiter {
	if window <= 0 {
		window = agentLimiterWindow
	}
	if maxPerIP <= 0 {
		maxPerIP = agentLimiterMaxPerIP
	}
	if maxPerIPInflight <= 0 {
		maxPerIPInflight = agentMaxPerIPHandshake
	}
	if maxGlobalInflight <= 0 {
		maxGlobalInflight = agentMaxConcurrentHandshake
	}
	return &agentHandshakeLimiter{
		window:            window,
		maxPerIP:          maxPerIP,
		maxTrackedIP:      agentLimiterMaxTrackedIPs,
		maxPerIPInflight:  maxPerIPInflight,
		maxGlobalInflight: maxGlobalInflight,
		inflightPerIP:     make(map[string]int),
		perIP:             make(map[string][]time.Time),
	}
}

// AcquireHandshake reserves both a per-IP and global in-flight handshake slot atomically.
// It prevents any single IP from monopolizing all global handshake slots via slow-loris floods.
func (l *agentHandshakeLimiter) AcquireHandshake(clientIP string) bool {
	if l == nil {
		return true
	}
	if clientIP == "" {
		clientIP = "unknown"
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.inflightGlobal >= l.maxGlobalInflight {
		return false
	}
	if l.inflightPerIP[clientIP] >= l.maxPerIPInflight {
		return false
	}
	l.inflightGlobal++
	l.inflightPerIP[clientIP]++
	return true
}

// ReleaseHandshake releases a previously acquired in-flight handshake slot for clientIP.
func (l *agentHandshakeLimiter) ReleaseHandshake(clientIP string) {
	if l == nil {
		return
	}
	if clientIP == "" {
		clientIP = "unknown"
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.inflightGlobal > 0 {
		l.inflightGlobal--
	}
	if cur := l.inflightPerIP[clientIP]; cur <= 1 {
		delete(l.inflightPerIP, clientIP)
	} else {
		l.inflightPerIP[clientIP] = cur - 1
	}
}

func pruneWindow(ts []time.Time, cutoff time.Time) []time.Time {
	idx := 0
	for idx < len(ts) && !ts[idx].After(cutoff) {
		idx++
	}
	if idx == 0 {
		return ts
	}
	if idx >= len(ts) {
		return ts[:0]
	}
	n := copy(ts, ts[idx:])
	return ts[:n]
}

// Allow reports whether a new /agent/ws handshake attempt from clientIP is permitted.
// Enforcement is strictly per-IP so failures from a compromised or revoked peer never
// lock out healthy authenticated agents on other IPs.
func (l *agentHandshakeLimiter) Allow(clientIP string, now time.Time) bool {
	if l == nil {
		return true
	}
	if clientIP == "" {
		clientIP = "unknown"
	}
	cutoff := now.Add(-l.window)

	l.mu.Lock()
	defer l.mu.Unlock()

	if list, ok := l.perIP[clientIP]; ok {
		list = pruneWindow(list, cutoff)
		if len(list) == 0 {
			delete(l.perIP, clientIP)
			return true
		}
		l.perIP[clientIP] = list
		return len(list) < l.maxPerIP
	}
	return true
}

// RecordFailure records a failed /agent/ws handshake attempt for clientIP.
func (l *agentHandshakeLimiter) RecordFailure(clientIP string, now time.Time) {
	if l == nil {
		return
	}
	if clientIP == "" {
		clientIP = "unknown"
	}
	cutoff := now.Add(-l.window)

	l.mu.Lock()
	defer l.mu.Unlock()

	if _, exists := l.perIP[clientIP]; !exists && len(l.perIP) >= l.maxTrackedIP {
		// Evict expired entries first; if still full, drop a bounded batch to keep O(1) memory.
		evicted := 0
		for ip, list := range l.perIP {
			pruned := pruneWindow(list, cutoff)
			if len(pruned) == 0 {
				delete(l.perIP, ip)
				evicted++
				if evicted >= agentLimiterEvictBatchLimit {
					break
				}
			} else {
				l.perIP[ip] = pruned
			}
		}
		if len(l.perIP) >= l.maxTrackedIP {
			for ip := range l.perIP {
				delete(l.perIP, ip)
				evicted++
				if evicted >= agentLimiterEvictBatchLimit {
					break
				}
			}
		}
	}
	list := pruneWindow(l.perIP[clientIP], cutoff)
	if len(list) < l.maxPerIP*2 {
		list = append(list, now)
	}
	l.perIP[clientIP] = list
}

// agentClientIP returns the peer IP for /agent/ws failure rate limiting.
// Proxy headers (CF-Connecting-IP) are trusted ONLY when the TCP peer is loopback (e.g. cloudflared).
func agentClientIP(r *http.Request) string {
	if isLoopbackRemote(r.RemoteAddr) {
		if cfIP := strings.TrimSpace(r.Header.Get("CF-Connecting-IP")); cfIP != "" {
			if ip := net.ParseIP(cfIP); ip != nil {
				return ip.String()
			}
		}
	}
	host, _, err := net.SplitHostPort(strings.TrimSpace(r.RemoteAddr))
	if err != nil {
		host = strings.TrimSpace(r.RemoteAddr)
	}
	if ip := net.ParseIP(host); ip != nil {
		return ip.String()
	}
	return host
}
