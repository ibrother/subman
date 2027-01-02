package agent

import (
	"encoding/base64"
	json "encoding/json/v2"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"

	"subman/internal/pqws"
)

const (
	DefaultIdentityPath = "/var/lib/subman-agent/identity.json"
	DefaultXrayGRPCAddr = "127.0.0.1:10085"
)

// IdentityFile stores the enrolled agent's credentials on disk (mode 0600).
// Remote agents never persist any user lists or UUID tables to disk.
type IdentityFile struct {
	URL            string `json:"url"`
	AgentID        string `json:"agent_id"`
	ServerPubPin   string `json:"server_pub_pin"`
	AgentPSK       string `json:"agent_psk"` // base64url-encoded 32-byte PQ-safe symmetric auth key
	CFClientID     string `json:"cf_client_id,omitempty"`
	CFClientSecret string `json:"cf_client_secret,omitempty"`
	XrayGRPCAddr   string `json:"xray_grpc_addr"`
	XrayBinPath    string `json:"xray_bin_path,omitempty"`
}

func (id IdentityFile) Validate() error {
	u, err := url.Parse(strings.TrimSpace(id.URL))
	if err != nil || (u.Scheme != "wss" && u.Scheme != "ws") || u.Host == "" {
		return errors.New("invalid server ws url in identity file")
	}
	if strings.TrimSpace(id.AgentID) == "" {
		return errors.New("missing agent_id in identity file")
	}
	psk, err := id.RawPSK()
	if err != nil {
		return err
	}
	pqws.ZeroBytes(psk)
	if (id.CFClientID != "") != (id.CFClientSecret != "") {
		return errors.New("cf_client_id and cf_client_secret must both be set or both empty")
	}
	if strings.TrimSpace(id.XrayGRPCAddr) == "" {
		return errors.New("missing xray_grpc_addr in identity file")
	}
	return nil
}

// RawPSK decodes the 32-byte agent PSK. Caller should zero the slice after use.
func (id IdentityFile) RawPSK() ([]byte, error) {
	psk, err := base64.RawURLEncoding.DecodeString(strings.TrimSpace(id.AgentPSK))
	if err != nil || len(psk) != 32 {
		return nil, errors.New("invalid 32-byte agent_psk in identity file")
	}
	return psk, nil
}

// DialHeaders builds HTTP headers for the WebSocket upgrade request (including CF Service Token if set).
func (id IdentityFile) DialHeaders() http.Header {
	h := make(http.Header)
	if id.CFClientID != "" && id.CFClientSecret != "" {
		h.Set("CF-Access-Client-Id", id.CFClientID)
		h.Set("CF-Access-Client-Secret", id.CFClientSecret)
	}
	return h
}

// LoadIdentity reads and validates an agent identity file from disk, rejecting symlinks
// and overly permissive (group/world-readable) permissions.
func LoadIdentity(path string) (IdentityFile, error) {
	clean := filepath.Clean(path)
	info, err := os.Lstat(clean)
	if err != nil {
		return IdentityFile{}, fmt.Errorf("stat identity file %q: %w", clean, err)
	}
	if info.Mode()&os.ModeSymlink != 0 || !info.Mode().IsRegular() {
		return IdentityFile{}, fmt.Errorf("identity file %q must be a regular file (not a symlink)", clean)
	}
	if info.Mode().Perm()&0o077 != 0 {
		return IdentityFile{}, fmt.Errorf("identity file %q has insecure permissions %04o (must be 0600)", clean, info.Mode().Perm())
	}
	raw, err := os.ReadFile(clean)
	if err != nil {
		return IdentityFile{}, fmt.Errorf("read identity file %q: %w", clean, err)
	}
	defer pqws.ZeroBytes(raw)
	var id IdentityFile
	if err := json.Unmarshal(raw, &id, json.RejectUnknownMembers(true)); err != nil {
		return IdentityFile{}, fmt.Errorf("parse identity file %q: %w", clean, err)
	}
	if strings.TrimSpace(id.XrayGRPCAddr) == "" {
		id.XrayGRPCAddr = DefaultXrayGRPCAddr
	}
	if err := id.Validate(); err != nil {
		return IdentityFile{}, err
	}
	return id, nil
}

// StagedIdentity represents a pre-synced 0600 temporary identity file ready for atomic Commit().
type StagedIdentity struct {
	tmpPath   string
	finalPath string
	done      bool
}

// Commit atomically renames the staged identity file into place.
func (s *StagedIdentity) Commit() error {
	if s == nil || s.done {
		return nil
	}
	s.done = true
	if err := os.Rename(s.tmpPath, s.finalPath); err != nil {
		_ = os.Remove(s.tmpPath)
		return fmt.Errorf("rename identity file: %w", err)
	}
	return nil
}

// Abort removes the uncommitted temporary identity file.
func (s *StagedIdentity) Abort() {
	if s == nil || s.done {
		return
	}
	s.done = true
	_ = os.Remove(s.tmpPath)
}

// StageIdentity validates the target directory, writes and fsyncs a 0600 temporary identity file,
// and returns a StagedIdentity handle for 2-phase commit during post-quantum enrollment.
func StageIdentity(path string, id IdentityFile) (*StagedIdentity, error) {
	if err := id.Validate(); err != nil {
		return nil, err
	}
	clean := filepath.Clean(path)
	if st, err := os.Lstat(clean); err == nil {
		if st.Mode()&os.ModeSymlink != 0 || !st.Mode().IsRegular() {
			return nil, fmt.Errorf("identity file %q must be a regular file (not a symlink)", clean)
		}
	} else if !os.IsNotExist(err) {
		return nil, fmt.Errorf("stat identity file %q: %w", clean, err)
	}
	dir := filepath.Dir(clean)
	if st, err := os.Lstat(dir); err == nil {
		if st.Mode()&os.ModeSymlink != 0 || !st.IsDir() {
			return nil, fmt.Errorf("identity dir %q must be a real directory (not a symlink)", dir)
		}
		//nolint:gosec // identity directory requires owner traverse bit (0700)
		if err := os.Chmod(dir, 0o700); err != nil {
			return nil, fmt.Errorf("chmod identity dir %q: %w", dir, err)
		}
	} else if os.IsNotExist(err) {
		if err := os.MkdirAll(dir, 0o700); err != nil {
			return nil, fmt.Errorf("create identity dir %q: %w", dir, err)
		}
	} else {
		return nil, fmt.Errorf("stat identity dir %q: %w", dir, err)
	}
	raw, err := json.Marshal(id)
	if err != nil {
		return nil, fmt.Errorf("marshal identity: %w", err)
	}
	defer pqws.ZeroBytes(raw)

	tmp, err := os.CreateTemp(dir, ".identity-*.tmp")
	if err != nil {
		return nil, fmt.Errorf("create temp identity file: %w", err)
	}
	tmpPath := tmp.Name()
	cleanup := func() {
		_ = tmp.Close()
		_ = os.Remove(tmpPath)
	}
	if err := tmp.Chmod(0o600); err != nil {
		cleanup()
		return nil, fmt.Errorf("chmod temp identity file: %w", err)
	}
	if err := matchDirOwnerIfRoot(dir, tmp); err != nil {
		cleanup()
		return nil, fmt.Errorf("chown temp identity file: %w", err)
	}
	if _, err := tmp.Write(raw); err != nil {
		cleanup()
		return nil, fmt.Errorf("write temp identity file: %w", err)
	}
	if err := tmp.Sync(); err != nil {
		cleanup()
		return nil, fmt.Errorf("sync temp identity file: %w", err)
	}
	if err := tmp.Close(); err != nil {
		_ = os.Remove(tmpPath)
		return nil, fmt.Errorf("close temp identity file: %w", err)
	}
	return &StagedIdentity{tmpPath: tmpPath, finalPath: clean}, nil
}

// SaveIdentity atomically writes the identity file with strict 0600 permissions inside a 0700 directory.
func SaveIdentity(path string, id IdentityFile) error {
	staged, err := StageIdentity(path, id)
	if err != nil {
		return err
	}
	return staged.Commit()
}
