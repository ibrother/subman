package xrayapi

import (
	"context"
	json "encoding/json/v2"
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
	CheckedAt   *time.Time `json:"checked_at,omitzero"`
	Error       string     `json:"error,omitempty"`
}

type ServerRuntimeInfo struct {
	ServerID     int64  `json:"server_id"`
	XrayVersion  string `json:"xray_version"`
	VersionNote  string `json:"version_note,omitempty"`
	RuntimeError bool   `json:"runtime_error,omitzero"`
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

	mu               sync.Mutex
	localVer         string
	localVerNote     string
	localVerAt       time.Time
	latestRel        LatestReleaseInfo
	latestRelAt      time.Time
	latestRefreshing bool
}

func NewVersionTracker(xrayBinPath string) *VersionTracker {
	return &VersionTracker{
		xrayBinPath: strings.TrimSpace(xrayBinPath),
		releaseURL:  xrayLatestReleaseAPI,
		httpClient: &http.Client{
			Timeout: 6 * time.Second,
			CheckRedirect: func(req *http.Request, via []*http.Request) error {
				if len(via) >= 3 || req.URL.Scheme != "https" {
					return http.ErrUseLastResponse
				}
				host := strings.ToLower(req.URL.Hostname())
				if host != "api.github.com" && host != "github.com" {
					return http.ErrUseLastResponse
				}
				return nil
			},
		},
	}
}

// InvalidateLocalVersion clears the cached local xray binary version so the next
// DetectLocalVersion call re-executes `xray version` (e.g. right after an Xray upgrade).
func (vt *VersionTracker) InvalidateLocalVersion() {
	vt.mu.Lock()
	vt.localVerAt = time.Time{}
	vt.mu.Unlock()
}

// SetCachedLocalVersionForTest seeds the local version cache (for unit tests).
func (vt *VersionTracker) SetCachedLocalVersionForTest(ver string, at time.Time) {
	vt.mu.Lock()
	vt.localVer = ver
	vt.localVerAt = at
	vt.mu.Unlock()
}

// HasCachedLocalVersion reports whether a local version cache entry is currently populated.
func (vt *VersionTracker) HasCachedLocalVersion() bool {
	vt.mu.Lock()
	defer vt.mu.Unlock()
	return !vt.localVerAt.IsZero()
}

func (vt *VersionTracker) DetectLocalVersion(ctx context.Context) (string, string) {
	vt.mu.Lock()
	if !vt.localVerAt.IsZero() && time.Since(vt.localVerAt) < 5*time.Minute {
		v, note := vt.localVer, vt.localVerNote
		vt.mu.Unlock()
		return v, note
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

		cmdCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 2*time.Second)
		out, err := exec.CommandContext(cmdCtx, bin, "version").CombinedOutput()
		cancel()
		if err != nil {
			continue
		}
		if parsed := ParseXrayVersionOutput(string(out)); parsed != "" {
			vt.mu.Lock()
			vt.localVer = parsed
			vt.localVerNote = ""
			vt.localVerAt = time.Now()
			vt.mu.Unlock()
			return parsed, ""
		}
	}

	const notFoundNote = "未在本机找到 xray 可执行文件（可通过 XRAY_BIN_PATH 指定路径）"
	vt.mu.Lock()
	vt.localVer = ""
	vt.localVerNote = notFoundNote
	vt.localVerAt = time.Now()
	vt.mu.Unlock()
	return "", notFoundNote
}

func (vt *VersionTracker) isLatestCacheFreshLocked() bool {
	if vt.latestRel.Error != "" {
		return time.Since(vt.latestRelAt) < 2*time.Minute
	}
	if vt.latestRel.Version != "" && time.Since(vt.latestRelAt) < 30*time.Minute {
		return true
	}
	return false
}

// GetLatestReleaseAsync implements Stale-While-Revalidate (SWR): it returns cached release info
// immediately (0ms) without blocking HTTP handlers, and kicks off a single background refresh
// whenever the cache is empty or stale.
func (vt *VersionTracker) GetLatestReleaseAsync() LatestReleaseInfo {
	vt.mu.Lock()
	cached := vt.latestRel
	fresh := vt.isLatestCacheFreshLocked()
	if !fresh && !vt.latestRefreshing {
		vt.latestRefreshing = true
		go func() {
			defer func() {
				vt.mu.Lock()
				vt.latestRefreshing = false
				vt.mu.Unlock()
			}()
			bgCtx, cancel := context.WithTimeout(context.Background(), 6*time.Second)
			defer cancel()
			_ = vt.fetchAndCacheLatestRelease(bgCtx)
		}()
	}
	vt.mu.Unlock()
	return cached
}

func (vt *VersionTracker) getLatestRelease(ctx context.Context) LatestReleaseInfo {
	vt.mu.Lock()
	if vt.isLatestCacheFreshLocked() {
		cached := vt.latestRel
		vt.mu.Unlock()
		return cached
	}
	vt.mu.Unlock()
	return vt.fetchAndCacheLatestRelease(ctx)
}

func (vt *VersionTracker) fetchAndCacheLatestRelease(ctx context.Context) LatestReleaseInfo {

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, vt.releaseURL, nil)
	if err != nil {
		return LatestReleaseInfo{Error: err.Error()}
	}
	req.Header.Set("Accept", "application/vnd.github+json")
	req.Header.Set("User-Agent", "subman")

	resp, err := vt.httpClient.Do(req)
	now := time.Now().UTC()
	cacheErr := func(msg string) LatestReleaseInfo {
		vt.mu.Lock()
		info := vt.latestRel
		info.CheckedAt = &now
		info.Error = msg
		vt.latestRel = info
		vt.latestRelAt = now
		vt.mu.Unlock()
		return info
	}

	if err != nil {
		return cacheErr("无法访问 GitHub Releases API")
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		return cacheErr("GitHub API 返回状态 " + resp.Status)
	}

	body, err := io.ReadAll(io.LimitReader(resp.Body, 256*1024))
	if err != nil {
		return cacheErr("读取 GitHub Releases API 响应失败")
	}

	var gh struct {
		TagName     string `json:"tag_name"`
		HTMLURL     string `json:"html_url"`
		PublishedAt string `json:"published_at"`
	}
	if err := json.Unmarshal(body, &gh); err != nil {
		return cacheErr("解析 GitHub Releases API 响应失败")
	}

	tag := strings.TrimSpace(gh.TagName)
	if tag != "" && !strings.HasPrefix(strings.ToLower(tag), "v") {
		tag = "v" + tag
	}
	releaseURL := strings.TrimSpace(gh.HTMLURL)
	if !strings.HasPrefix(releaseURL, "https://github.com/") {
		releaseURL = ""
	}
	info := LatestReleaseInfo{
		Version:     tag,
		URL:         releaseURL,
		PublishedAt: gh.PublishedAt,
		CheckedAt:   &now,
	}
	vt.mu.Lock()
	vt.latestRel = info
	vt.latestRelAt = now
	vt.mu.Unlock()
	return info
}
