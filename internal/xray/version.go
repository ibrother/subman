package xray

import (
	"context"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"os/exec"
	"regexp"
	"strings"
	"sync"
	"time"
)

const xrayLatestReleaseAPI = "https://api.github.com/repos/XTLS/Xray-core/releases/latest"

type LatestReleaseInfo struct {
	Version     string     `json:"version"`
	URL         string     `json:"url"`
	PublishedAt string     `json:"published_at,omitempty"`
	CheckedAt   *time.Time `json:"checked_at,omitempty"`
	Error       string     `json:"error,omitempty"`
}

type ServerRuntimeInfo struct {
	ServerID     int64  `json:"server_id"`
	XrayVersion  string `json:"xray_version"`
	VersionNote  string `json:"version_note,omitempty"`
	UptimeSec    uint32 `json:"uptime_sec"`
	AllocBytes   uint64 `json:"alloc_bytes"`
	NumGoroutine uint32 `json:"num_goroutine"`
}

var xrayVersionRegex = regexp.MustCompile(`(?i)\bXray\s+v?([0-9]+(?:\.[0-9]+)+)`)

func ParseXrayVersionOutput(out string) string {
	m := xrayVersionRegex.FindStringSubmatch(out)
	if len(m) < 2 {
		return ""
	}
	return "v" + m[1]
}

func IsLoopbackAddr(addr string) bool {
	host, _, err := net.SplitHostPort(strings.TrimSpace(addr))
	if err != nil {
		host = strings.TrimSpace(addr)
	}
	host = strings.Trim(host, "[]")
	if strings.EqualFold(host, "localhost") {
		return true
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}

type VersionTracker struct {
	xrayBinPath string
	releaseURL  string
	httpClient  *http.Client

	mu             sync.Mutex
	localVer       string
	localVerAt     time.Time
	latestRel      LatestReleaseInfo
	latestRelAt    time.Time
}

func NewVersionTracker(xrayBinPath string) *VersionTracker {
	return &VersionTracker{
		xrayBinPath: strings.TrimSpace(xrayBinPath),
		releaseURL:  xrayLatestReleaseAPI,
		httpClient:  &http.Client{Timeout: 6 * time.Second},
	}
}

func (vt *VersionTracker) DetectLocalVersion(ctx context.Context) (string, string) {
	vt.mu.Lock()
	if vt.localVer != "" && time.Since(vt.localVerAt) < 5*time.Minute {
		v := vt.localVer
		vt.mu.Unlock()
		return v, ""
	}
	vt.mu.Unlock()

	candidates := []string{}
	if vt.xrayBinPath != "" {
		candidates = append(candidates, vt.xrayBinPath)
	} else {
		if p, err := exec.LookPath("xray"); err == nil {
			candidates = append(candidates, p)
		}
		candidates = append(candidates, "/usr/local/bin/xray", "/usr/bin/xray", "/usr/local/xray/xray")
	}

	seen := map[string]struct{}{}
	for _, bin := range candidates {
		if bin == "" {
			continue
		}
		if _, dup := seen[bin]; dup {
			continue
		}
		seen[bin] = struct{}{}

		cmdCtx, cancel := context.WithTimeout(ctx, 2*time.Second)
		out, err := exec.CommandContext(cmdCtx, bin, "version").CombinedOutput()
		cancel()
		if err != nil {
			continue
		}
		if parsed := ParseXrayVersionOutput(string(out)); parsed != "" {
			vt.mu.Lock()
			vt.localVer = parsed
			vt.localVerAt = time.Now()
			vt.mu.Unlock()
			return parsed, ""
		}
	}

	return "", "未在本机找到 xray 可执行文件（可通过 XRAY_BIN_PATH 指定路径）"
}

func (vt *VersionTracker) GetLatestRelease(ctx context.Context) LatestReleaseInfo {
	vt.mu.Lock()
	if vt.latestRel.Version != "" && time.Since(vt.latestRelAt) < 30*time.Minute {
		cached := vt.latestRel
		vt.mu.Unlock()
		return cached
	}
	// Avoid hammering GitHub API on repeated failures (backoff 2 minutes).
	if vt.latestRel.Error != "" && time.Since(vt.latestRelAt) < 2*time.Minute {
		cached := vt.latestRel
		vt.mu.Unlock()
		return cached
	}
	vt.mu.Unlock()

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, vt.releaseURL, nil)
	if err != nil {
		return LatestReleaseInfo{Error: err.Error()}
	}
	req.Header.Set("Accept", "application/vnd.github+json")
	req.Header.Set("User-Agent", "subman")

	resp, err := vt.httpClient.Do(req)
	now := time.Now().UTC()
	if err != nil {
		info := LatestReleaseInfo{CheckedAt: &now, Error: "无法访问 GitHub Releases API"}
		vt.mu.Lock()
		vt.latestRel = info
		vt.latestRelAt = now
		vt.mu.Unlock()
		return info
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		info := LatestReleaseInfo{CheckedAt: &now, Error: "GitHub API 返回状态 " + resp.Status}
		vt.mu.Lock()
		vt.latestRel = info
		vt.latestRelAt = now
		vt.mu.Unlock()
		return info
	}

	body, err := io.ReadAll(io.LimitReader(resp.Body, 256*1024))
	if err != nil {
		return LatestReleaseInfo{CheckedAt: &now, Error: err.Error()}
	}

	var gh struct {
		TagName     string `json:"tag_name"`
		HTMLURL     string `json:"html_url"`
		PublishedAt string `json:"published_at"`
	}
	if err := json.Unmarshal(body, &gh); err != nil {
		return LatestReleaseInfo{CheckedAt: &now, Error: err.Error()}
	}

	tag := strings.TrimSpace(gh.TagName)
	if tag != "" && !strings.HasPrefix(strings.ToLower(tag), "v") {
		tag = "v" + tag
	}
	info := LatestReleaseInfo{
		Version:     tag,
		URL:         gh.HTMLURL,
		PublishedAt: gh.PublishedAt,
		CheckedAt:   &now,
	}
	vt.mu.Lock()
	vt.latestRel = info
	vt.latestRelAt = now
	vt.mu.Unlock()
	return info
}
