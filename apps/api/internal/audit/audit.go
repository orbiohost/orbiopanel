// Package audit writes the append-only, hash-chained audit log.
//
// Each row's hash = SHA-256(prev_hash || canonical JSON of the row). The
// database refuses UPDATE/DELETE/TRUNCATE (trigger + grants), and the chain
// lets `orbiopanel-api audit verify` detect rows altered or removed by
// someone with owner-level database access.
package audit

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/netip"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/orbiopanel/orbiopanel/apps/api/internal/db/sqlc"
	"github.com/orbiopanel/orbiopanel/apps/api/internal/reqctx"
)

// Results.
const (
	Success = "success"
	Denied  = "denied"
	Error   = "error"
)

// Entry describes one auditable action. Actor fields default to the request's.
type Entry struct {
	Action     string
	TargetType string
	TargetID   string
	Result     string
	Metadata   map[string]any
	// Override the actor (e.g. login, where no principal exists yet).
	ActorUserID *uuid.UUID
}

// Writer appends entries.
type Writer struct {
	pool *pgxpool.Pool
	log  *slog.Logger
}

// New returns a Writer.
func New(pool *pgxpool.Pool, log *slog.Logger) *Writer { return &Writer{pool: pool, log: log} }

var genesis = make([]byte, 32)

type canonical struct {
	At         string          `json:"at"`
	Actor      string          `json:"actor"`
	IP         string          `json:"ip"`
	RequestID  string          `json:"request_id"`
	Action     string          `json:"action"`
	TargetType string          `json:"target_type"`
	TargetID   string          `json:"target_id"`
	Result     string          `json:"result"`
	Metadata   json.RawMessage `json:"metadata"`
}

// CanonicalMetadata redacts and re-encodes metadata deterministically
// (sorted keys, compact, numbers preserved), matching what verification
// computes from the jsonb column.
func CanonicalMetadata(raw []byte) ([]byte, error) {
	if len(raw) == 0 {
		return []byte("{}"), nil
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	var v any
	if err := dec.Decode(&v); err != nil {
		return nil, err
	}
	return json.Marshal(Redact(v))
}

// RowHash computes the chain hash for one row.
func RowHash(prev []byte, at time.Time, actor *uuid.UUID, ip *netip.Addr, requestID, action, targetType, targetID, result string, metadata []byte) []byte {
	c := canonical{
		At: at.UTC().Format(time.RFC3339Nano), RequestID: requestID, Action: action,
		TargetType: targetType, TargetID: targetID, Result: result, Metadata: metadata,
	}
	if actor != nil {
		c.Actor = actor.String()
	}
	if ip != nil {
		c.IP = ip.String()
	}
	b, _ := json.Marshal(c) // cannot fail: all fields are plain strings/raw JSON
	h := sha256.New()
	h.Write(prev)
	h.Write(b)
	return h.Sum(nil)
}

// Write appends e. Failures are logged and returned; callers on security
// paths should treat an error as fatal for the operation.
func (w *Writer) Write(ctx context.Context, e Entry) error {
	info := reqctx.From(ctx)
	actor := e.ActorUserID
	if actor == nil {
		actor = info.UserIDPtr()
	}
	if e.Result == "" {
		e.Result = Success
	}
	var raw []byte
	if e.Metadata != nil {
		var err error
		if raw, err = json.Marshal(e.Metadata); err != nil {
			return err
		}
	}
	meta, err := CanonicalMetadata(raw)
	if err != nil {
		return err
	}
	at := time.Now().UTC().Truncate(time.Microsecond) // Postgres precision
	ip := info.IPPtr()

	// Audit must be written even if the client disconnects mid-request.
	bg := context.WithoutCancel(ctx)
	err = pgx.BeginFunc(bg, w.pool, func(tx pgx.Tx) error {
		q := sqlc.New(tx)
		if err := q.AuditLockChain(bg); err != nil {
			return err
		}
		prev, err := q.AuditLastHash(bg)
		if errors.Is(err, pgx.ErrNoRows) {
			prev = genesis
		} else if err != nil {
			return err
		}
		_, err = q.AuditInsert(bg, sqlc.AuditInsertParams{
			At: at, ActorUserID: actor, ActorIp: ip, RequestID: info.RequestID,
			Action: e.Action, TargetType: e.TargetType, TargetID: e.TargetID, Result: e.Result,
			Metadata: meta, PrevHash: prev,
			Hash: RowHash(prev, at, actor, ip, info.RequestID, e.Action, e.TargetType, e.TargetID, e.Result, meta),
		})
		return err
	})
	if err != nil {
		w.log.Error("audit.write.failed", "action", e.Action, "err", err)
	}
	return err
}

// Verify walks the whole chain and returns the first broken row ID, or 0.
func Verify(ctx context.Context, q *sqlc.Queries) (checked int64, brokenAt int64, err error) {
	prev := genesis
	var after int64
	for {
		rows, err := q.AuditScan(ctx, sqlc.AuditScanParams{AfterID: after, Lim: 1000})
		if err != nil {
			return checked, 0, err
		}
		if len(rows) == 0 {
			return checked, 0, nil
		}
		for _, r := range rows {
			meta, err := CanonicalMetadata(r.Metadata)
			if err != nil {
				return checked, r.ID, fmt.Errorf("row %d: metadata: %w", r.ID, err)
			}
			want := RowHash(prev, r.At, r.ActorUserID, r.ActorIp, r.RequestID, r.Action, r.TargetType, r.TargetID, r.Result, meta)
			if !bytes.Equal(r.PrevHash, prev) || !bytes.Equal(r.Hash, want) {
				return checked, r.ID, nil
			}
			prev = r.Hash
			after = r.ID
			checked++
		}
	}
}
