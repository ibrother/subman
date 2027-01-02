package db

import (
	"context"
	"database/sql"
	"encoding/hex"
	"errors"
	"fmt"
	"strings"
	"time"

	"subman/internal/pqws"
)

const (
	secretKeyAgentServerIdentity = "agent_server_identity"
	secretKeyAgentPSKMasterKey   = "agent_psk_master_key"
)

// GetOrCreateAgentServerIdentity loads or atomically generates the server's long-term
// hybrid post-quantum identity (X25519 + ML-KEM-1024) stored in app_secrets.
func (s *Store) GetOrCreateAgentServerIdentity(ctx context.Context) (*pqws.ServerIdentity, error) {
	var rawHex string
	err := s.readDB.QueryRowContext(ctx, `SELECT value FROM app_secrets WHERE key = ?`, secretKeyAgentServerIdentity).Scan(&rawHex)
	if err == nil {
		if raw, decErr := hex.DecodeString(strings.TrimSpace(rawHex)); decErr == nil {
			defer pqws.ZeroBytes(raw)
			if id, parseErr := pqws.ParseServerIdentity(raw); parseErr == nil {
				return id, nil
			}
		}
	} else if !errors.Is(err, sql.ErrNoRows) {
		return nil, fmt.Errorf("read agent server identity: %w", err)
	}

	gen, err := pqws.GenerateServerIdentity()
	if err != nil {
		return nil, err
	}
	raw := gen.Serialize()
	defer pqws.ZeroBytes(raw)
	now := nowRFC3339()
	if _, err := s.db.ExecContext(ctx,
		`INSERT OR IGNORE INTO app_secrets (key, value, created_at) VALUES (?, ?, ?)`,
		secretKeyAgentServerIdentity, hex.EncodeToString(raw), now,
	); err != nil {
		return nil, fmt.Errorf("persist agent server identity: %w", err)
	}

	if err := s.db.QueryRowContext(ctx, `SELECT value FROM app_secrets WHERE key = ?`, secretKeyAgentServerIdentity).Scan(&rawHex); err != nil {
		return nil, fmt.Errorf("reload agent server identity: %w", err)
	}
	persisted, err := hex.DecodeString(strings.TrimSpace(rawHex))
	if err != nil {
		return nil, fmt.Errorf("decode agent server identity: %w", err)
	}
	defer pqws.ZeroBytes(persisted)
	return pqws.ParseServerIdentity(persisted)
}

func (s *Store) agentMasterKey(ctx context.Context) ([]byte, error) {
	return s.GetOrCreateSecret(ctx, secretKeyAgentPSKMasterKey, 32)
}

func generateAgentID() (string, error) {
	b, err := pqws.RandomBytes(12)
	if err != nil {
		return "", err
	}
	return "ag_" + hex.EncodeToString(b), nil
}

// CreateAgentServer creates a new remote agent server in pending enrollment state and returns
// the created server alongside the one-time 32-byte raw enroll token (never stored in plaintext).
func (s *Store) CreateAgentServer(ctx context.Context, name string, enabled bool, enrollTTL time.Duration) (Server, []byte, error) {
	if enrollTTL <= 0 {
		enrollTTL = DefaultAgentEnrollTTL
	}
	agentID, err := generateAgentID()
	if err != nil {
		return Server{}, nil, err
	}
	enrollToken, err := pqws.RandomBytes(32)
	if err != nil {
		return Server{}, nil, err
	}
	keepToken := false
	defer func() {
		if !keepToken {
			pqws.ZeroBytes(enrollToken)
		}
	}()
	tokenHash := pqws.HashEnrollToken(enrollToken)
	now := time.Now().UTC()
	nowStr := now.Format(time.RFC3339)
	expStr := now.Add(enrollTTL).Format(time.RFC3339)

	res, err := s.db.ExecContext(ctx, `
		INSERT INTO servers (
			name, mode, grpc_addr, enabled,
			agent_id, agent_state, enroll_token_hash, enroll_expires_at,
			created_at, updated_at
		) VALUES (?, ?, '', ?, ?, ?, ?, ?, ?, ?)
	`, strings.TrimSpace(name), ServerModeAgent, boolToInt(enabled),
		agentID, AgentStatePending, tokenHash, expStr, nowStr, nowStr)
	if err != nil {
		if isConstraintErr(err) {
			return Server{}, nil, ErrDuplicate
		}
		return Server{}, nil, err
	}
	id, err := res.LastInsertId()
	if err != nil {
		return Server{}, nil, err
	}
	sv, err := s.GetServer(ctx, id)
	if err != nil {
		return Server{}, nil, err
	}
	keepToken = true
	return sv, enrollToken, nil
}

// ResetAgentEnrollment revokes any existing PSK on an agent server and issues a fresh
// short-lived one-time enrollment token while preserving quotas, inbounds, and node bindings.
func (s *Store) ResetAgentEnrollment(ctx context.Context, serverID int64, enrollTTL time.Duration) (Server, []byte, error) {
	if enrollTTL <= 0 {
		enrollTTL = DefaultAgentEnrollTTL
	}
	enrollToken, err := pqws.RandomBytes(32)
	if err != nil {
		return Server{}, nil, err
	}
	keepToken := false
	defer func() {
		if !keepToken {
			pqws.ZeroBytes(enrollToken)
		}
	}()
	tokenHash := pqws.HashEnrollToken(enrollToken)
	now := time.Now().UTC()
	nowStr := now.Format(time.RFC3339)
	expStr := now.Add(enrollTTL).Format(time.RFC3339)

	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return Server{}, nil, err
	}
	defer func() { _ = tx.Rollback() }()

	var mode, agentID string
	if err := tx.QueryRowContext(ctx, `SELECT mode, agent_id FROM servers WHERE id = ?`, serverID).Scan(&mode, &agentID); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return Server{}, nil, ErrNotFound
		}
		return Server{}, nil, err
	}
	if mode != ServerModeAgent {
		return Server{}, nil, errors.New("server is not in agent mode")
	}
	if strings.TrimSpace(agentID) == "" {
		agentID, err = generateAgentID()
		if err != nil {
			return Server{}, nil, err
		}
	}

	if _, err := tx.ExecContext(ctx, `
		UPDATE servers
		SET agent_id = ?,
		    agent_state = ?,
		    agent_psk_enc = NULL,
		    enroll_token_hash = ?,
		    enroll_expires_at = ?,
		    agent_connected_at = NULL,
		    updated_at = ?
		WHERE id = ?
	`, agentID, AgentStatePending, tokenHash, expStr, nowStr, serverID); err != nil {
		return Server{}, nil, err
	}
	if err := tx.Commit(); err != nil {
		return Server{}, nil, err
	}
	sv, err := s.GetServer(ctx, serverID)
	if err != nil {
		return Server{}, nil, err
	}
	keepToken = true
	return sv, enrollToken, nil
}

// RevokeAgent permanently revokes an agent server's active PSK and pending enrollment token.
func (s *Store) RevokeAgent(ctx context.Context, serverID int64) (Server, error) {
	nowStr := nowRFC3339()
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return Server{}, err
	}
	defer func() { _ = tx.Rollback() }()

	var mode string
	if err := tx.QueryRowContext(ctx, `SELECT mode FROM servers WHERE id = ?`, serverID).Scan(&mode); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return Server{}, ErrNotFound
		}
		return Server{}, err
	}
	if mode != ServerModeAgent {
		return Server{}, errors.New("server is not in agent mode")
	}
	if _, err := tx.ExecContext(ctx, `
		UPDATE servers
		SET agent_state = ?,
		    agent_psk_enc = NULL,
		    enroll_token_hash = '',
		    enroll_expires_at = NULL,
		    agent_connected_at = NULL,
		    updated_at = ?
		WHERE id = ?
	`, AgentStateRevoked, nowStr, serverID); err != nil {
		return Server{}, err
	}
	if err := tx.Commit(); err != nil {
		return Server{}, err
	}
	return s.GetServer(ctx, serverID)
}

// LookupPendingAgent retrieves pending enrollment verification metadata for agentID.
func (s *Store) LookupPendingAgent(ctx context.Context, agentID string) (pqws.PendingEnrollment, error) {
	var (
		svID      int64
		tokenHash string
		expStr    sql.NullString
	)
	err := s.readDB.QueryRowContext(ctx, `
		SELECT id, enroll_token_hash, enroll_expires_at
		FROM servers
		WHERE mode = ? AND agent_id = ? AND agent_state = ?
	`, ServerModeAgent, strings.TrimSpace(agentID), AgentStatePending).Scan(&svID, &tokenHash, &expStr)
	if errors.Is(err, sql.ErrNoRows) {
		return pqws.PendingEnrollment{}, ErrNotFound
	}
	if err != nil {
		return pqws.PendingEnrollment{}, err
	}
	exp := parseTimePtr(expStr)
	if exp == nil || tokenHash == "" {
		return pqws.PendingEnrollment{}, ErrNotFound
	}
	return pqws.PendingEnrollment{
		ServerID:        svID,
		EnrollTokenHash: tokenHash,
		ExpiresAt:       *exp,
	}, nil
}

// CommitAgentEnrollment atomically verifies and burns the one-time enroll token inside a write tx,
// encrypts the newly derived 256-bit agent PSK at rest, and transitions the server to active.
func (s *Store) CommitAgentEnrollment(ctx context.Context, agentID, expectedTokenHash string, psk []byte, agentVersion string) (int64, error) {
	if len(psk) != 32 || agentID == "" || expectedTokenHash == "" {
		return 0, errors.New("invalid enrollment commit parameters")
	}
	masterKey, err := s.agentMasterKey(ctx)
	if err != nil {
		return 0, err
	}
	defer pqws.ZeroBytes(masterKey)

	encPSK, err := pqws.EncryptAtRest(masterKey, []byte("agent-psk:"+agentID), psk)
	if err != nil {
		return 0, err
	}

	nowStr := nowRFC3339()
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return 0, err
	}
	defer func() { _ = tx.Rollback() }()

	var svID int64
	err = tx.QueryRowContext(ctx, `
		SELECT id FROM servers
		WHERE mode = ? AND agent_id = ? AND agent_state = ? AND enroll_token_hash = ? AND enroll_expires_at > ?
	`, ServerModeAgent, agentID, AgentStatePending, expectedTokenHash, nowStr).Scan(&svID)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, ErrNotFound
	}
	if err != nil {
		return 0, err
	}

	res, err := tx.ExecContext(ctx, `
		UPDATE servers
		SET agent_state = ?,
		    agent_psk_enc = ?,
		    enroll_token_hash = '',
		    enroll_expires_at = NULL,
		    agent_version = ?,
		    updated_at = ?
		WHERE id = ? AND agent_state = ? AND enroll_token_hash = ?
	`, AgentStateActive, encPSK, strings.TrimSpace(agentVersion), nowStr, svID, AgentStatePending, expectedTokenHash)
	if err != nil {
		return 0, err
	}
	aff, _ := res.RowsAffected()
	if aff != 1 {
		return 0, ErrNotFound
	}
	if err := tx.Commit(); err != nil {
		return 0, err
	}
	return svID, nil
}

// LookupActiveAgent loads and decrypts an active agent's 256-bit PSK for PQ session authentication.
func (s *Store) LookupActiveAgent(ctx context.Context, agentID string) (pqws.ActiveAgent, error) {
	var (
		svID   int64
		encPSK []byte
	)
	err := s.readDB.QueryRowContext(ctx, `
		SELECT id, agent_psk_enc
		FROM servers
		WHERE mode = ? AND agent_id = ? AND agent_state = ?
	`, ServerModeAgent, strings.TrimSpace(agentID), AgentStateActive).Scan(&svID, &encPSK)
	if errors.Is(err, sql.ErrNoRows) {
		return pqws.ActiveAgent{}, ErrNotFound
	}
	if err != nil {
		return pqws.ActiveAgent{}, err
	}
	if len(encPSK) == 0 {
		return pqws.ActiveAgent{}, ErrNotFound
	}
	masterKey, err := s.agentMasterKey(ctx)
	if err != nil {
		return pqws.ActiveAgent{}, err
	}
	defer pqws.ZeroBytes(masterKey)

	psk, err := pqws.DecryptAtRest(masterKey, []byte("agent-psk:"+agentID), encPSK)
	if err != nil {
		return pqws.ActiveAgent{}, err
	}
	return pqws.ActiveAgent{ServerID: svID, AgentID: agentID, PSK: psk}, nil
}

// TouchAgentConnected records the agent's connection timestamp and version only if active and enabled.
func (s *Store) TouchAgentConnected(ctx context.Context, serverID int64, agentVersion string) error {
	nowStr := nowRFC3339()
	_, err := s.db.ExecContext(ctx, `
		UPDATE servers
		SET agent_connected_at = ?,
		    agent_version = CASE WHEN ? <> '' THEN ? ELSE agent_version END,
		    last_seen_at = ?,
		    last_error = '',
		    updated_at = ?
		WHERE id = ? AND mode = ? AND agent_state = ? AND enabled = 1
	`, nowStr, strings.TrimSpace(agentVersion), strings.TrimSpace(agentVersion), nowStr, nowStr, serverID, ServerModeAgent, AgentStateActive)
	return err
}
