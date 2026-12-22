package store

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"time"

	"github.com/bitterbit/wa-readonly-mcp/internal/model"
)

// TokenPrefix marks tokens issued by this server, so they're easy to spot in configs and leaks.
const TokenPrefix = "wro_"

func hashToken(token string) string {
	h := sha256.Sum256([]byte(token))
	return hex.EncodeToString(h[:])
}

// CreateAgent creates an agent and returns its token. The token is shown once; only its hash is stored.
func (s *Store) CreateAgent(ctx context.Context, name string, minTier model.Tier) (model.Agent, string, error) {
	if minTier == model.TierUnset {
		return model.Agent{}, "", errors.New("min tier is required")
	}
	raw := make([]byte, 32)
	if _, err := rand.Read(raw); err != nil {
		return model.Agent{}, "", err
	}
	token := TokenPrefix + base64.RawURLEncoding.EncodeToString(raw)
	a := model.Agent{Name: name, MinTier: minTier, CreatedAt: time.Now().UTC().Truncate(time.Second)}
	res, err := s.db.ExecContext(ctx, `INSERT INTO agents(name, token_hash, min_tier, created_at) VALUES(?, ?, ?, ?)`,
		name, hashToken(token), minTier.String(), a.CreatedAt.Unix())
	if err != nil {
		return a, "", err
	}
	a.ID, _ = res.LastInsertId()
	return a, token, s.Audit(ctx, model.AuditEntry{Actor: model.ActorAdmin, Action: model.ActionAgentCreate, Target: name, Detail: mustJSON(a)})
}

const agentCols = `id, name, min_tier, excluded_chats, webhook_url, webhook_secret, created_at, revoked_at, can_promote, can_promote_temp`

func scanAgent(sc interface{ Scan(...any) error }) (model.Agent, error) {
	var a model.Agent
	var tier, excluded string
	var created, revoked int64
	if err := sc.Scan(&a.ID, &a.Name, &tier, &excluded, &a.WebhookURL, &a.WebhookSecret, &created, &revoked, &a.CanPromote, &a.CanPromoteTemp); err != nil {
		return a, err
	}
	var err error
	if a.MinTier, err = model.ParseTier(tier); err != nil {
		return a, err
	}
	if err := json.Unmarshal([]byte(excluded), &a.ExcludedChats); err != nil {
		return a, err
	}
	a.CreatedAt, a.RevokedAt = fromUnix(created), fromUnix(revoked)
	return a, nil
}

// AgentByToken authenticates a bearer token. ok is false for unknown or revoked tokens.
func (s *Store) AgentByToken(ctx context.Context, token string) (a model.Agent, ok bool, err error) {
	a, err = scanAgent(s.db.QueryRowContext(ctx, `SELECT `+agentCols+` FROM agents WHERE token_hash = ? AND revoked_at = 0`, hashToken(token)))
	if errors.Is(err, sql.ErrNoRows) {
		return a, false, nil
	}
	return a, err == nil, err
}

func (s *Store) Agent(ctx context.Context, id int64) (a model.Agent, ok bool, err error) {
	a, err = scanAgent(s.db.QueryRowContext(ctx, `SELECT `+agentCols+` FROM agents WHERE id = ?`, id))
	if errors.Is(err, sql.ErrNoRows) {
		return a, false, nil
	}
	return a, err == nil, err
}

// Agents lists all agents, including revoked ones.
func (s *Store) Agents(ctx context.Context) ([]model.Agent, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT `+agentCols+` FROM agents ORDER BY id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []model.Agent
	for rows.Next() {
		a, err := scanAgent(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, a)
	}
	return out, rows.Err()
}

// UpdateAgent saves MinTier, ExcludedChats, WebhookURL, WebhookSecret, CanPromote and CanPromoteTemp (admin only).
func (s *Store) UpdateAgent(ctx context.Context, a model.Agent) error {
	if a.ExcludedChats == nil {
		a.ExcludedChats = []string{}
	}
	ex, _ := json.Marshal(a.ExcludedChats)
	_, err := s.db.ExecContext(ctx, `UPDATE agents SET min_tier = ?, excluded_chats = ?, webhook_url = ?, webhook_secret = ?, can_promote = ?, can_promote_temp = ? WHERE id = ?`,
		a.MinTier.String(), string(ex), a.WebhookURL, a.WebhookSecret, a.CanPromote, a.CanPromoteTemp, a.ID)
	if err != nil {
		return err
	}
	return s.Audit(ctx, model.AuditEntry{Actor: model.ActorAdmin, Action: model.ActionAgentUpdate, Target: a.Name, Detail: mustJSON(a)})
}

func (s *Store) RevokeAgent(ctx context.Context, id int64) error {
	if _, err := s.db.ExecContext(ctx, `UPDATE agents SET revoked_at = ? WHERE id = ? AND revoked_at = 0`, time.Now().Unix(), id); err != nil {
		return err
	}
	return s.Audit(ctx, model.AuditEntry{Actor: model.ActorAdmin, Action: model.ActionAgentRevoke, Target: "", Detail: mustJSON(map[string]int64{"id": id})})
}
