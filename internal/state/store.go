package state

import (
	"context"
	"database/sql"
	"os"
	"path/filepath"
	"strings"
	"time"

	_ "modernc.org/sqlite"
)

const (
	StatusDetected          = "detected"
	StatusPenalizing        = "penalizing"
	StatusPenalized         = "penalized"
	StatusFailedRetryable   = "failed_retryable"
	StatusFailedPermanent   = "failed_permanent"
	StatusSkippedMissingID  = "skipped_missing_identity"
	StatusIgnoredNoExactHit = "ignored_unmatched_policy_text"

	AlertStatusPending             = "pending"
	AlertStatusSent                = "sent"
	AlertStatusSkippedMissingEmail = "skipped_missing_email"
	AlertStatusFailedRetryable     = "failed_retryable"
	AlertStatusFailedPermanent     = "failed_permanent"
)

type Record struct {
	PenaltyKey      string
	UserID          int64
	OpsErrorID      int64
	ClientRequestID string
	RequestID       string
	ViolationCode   string
	PenaltyAmount   float64
	Status          string
	IdempotencyKey  string
	Notes           string
	LastError       string
	CreatedAt       time.Time
	UpdatedAt       time.Time
}

type AlertRecord struct {
	UserID       int64
	Threshold    int
	PenaltyCount int
	Email        string
	Status       string
	LastError    string
	CreatedAt    time.Time
	UpdatedAt    time.Time
}

type Store struct {
	db *sql.DB
}

func Open(dsn string) (*Store, error) {
	if dsn != ":memory:" && !strings.Contains(dsn, "mode=memory") && !strings.HasPrefix(dsn, "file:") {
		if err := os.MkdirAll(filepath.Dir(dsn), 0o755); err != nil {
			return nil, err
		}
	}

	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		return nil, err
	}

	store := &Store{db: db}
	if err := store.init(); err != nil {
		_ = db.Close()
		return nil, err
	}
	return store, nil
}

func (s *Store) init() error {
	_, err := s.db.Exec(`
		CREATE TABLE IF NOT EXISTS audit_records (
			penalty_key TEXT PRIMARY KEY,
			user_id INTEGER NOT NULL DEFAULT 0,
			ops_error_id INTEGER NOT NULL DEFAULT 0,
			client_request_id TEXT NOT NULL DEFAULT '',
			request_id TEXT NOT NULL DEFAULT '',
			violation_code TEXT NOT NULL DEFAULT '',
			penalty_amount REAL NOT NULL DEFAULT 0,
			status TEXT NOT NULL,
			idempotency_key TEXT NOT NULL DEFAULT '',
			notes TEXT NOT NULL DEFAULT '',
			last_error TEXT NOT NULL DEFAULT '',
			created_at TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP,
			updated_at TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP
		);

		CREATE TABLE IF NOT EXISTS alert_records (
			user_id INTEGER NOT NULL,
			threshold INTEGER NOT NULL,
			penalty_count INTEGER NOT NULL DEFAULT 0,
			email TEXT NOT NULL DEFAULT '',
			status TEXT NOT NULL,
			last_error TEXT NOT NULL DEFAULT '',
			created_at TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP,
			updated_at TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP,
			PRIMARY KEY (user_id, threshold)
		)
	`)
	return err
}

func (s *Store) UpsertDetected(ctx context.Context, record Record) error {
	_, err := s.db.ExecContext(ctx, `
		INSERT INTO audit_records (
			penalty_key, user_id, ops_error_id, client_request_id, request_id,
			violation_code, penalty_amount, status, idempotency_key, notes, last_error
		) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT(penalty_key) DO UPDATE SET
			user_id = excluded.user_id,
			ops_error_id = excluded.ops_error_id,
			client_request_id = excluded.client_request_id,
			request_id = excluded.request_id,
			violation_code = excluded.violation_code,
			penalty_amount = excluded.penalty_amount,
			idempotency_key = excluded.idempotency_key,
			notes = excluded.notes,
			updated_at = CURRENT_TIMESTAMP
	`, record.PenaltyKey, record.UserID, record.OpsErrorID, record.ClientRequestID, record.RequestID,
		record.ViolationCode, record.PenaltyAmount, record.Status, record.IdempotencyKey, record.Notes, record.LastError)
	return err
}

func (s *Store) GetByPenaltyKey(ctx context.Context, penaltyKey string) (Record, bool, error) {
	row := s.db.QueryRowContext(ctx, `
		SELECT penalty_key, user_id, ops_error_id, client_request_id, request_id,
		       violation_code, penalty_amount, status, idempotency_key, notes, last_error,
		       created_at, updated_at
		  FROM audit_records
		 WHERE penalty_key = ?
	`, penaltyKey)

	var record Record
	err := row.Scan(
		&record.PenaltyKey, &record.UserID, &record.OpsErrorID, &record.ClientRequestID, &record.RequestID,
		&record.ViolationCode, &record.PenaltyAmount, &record.Status, &record.IdempotencyKey, &record.Notes, &record.LastError,
		&record.CreatedAt, &record.UpdatedAt,
	)
	if err == sql.ErrNoRows {
		return Record{}, false, nil
	}
	return record, err == nil, err
}

func (s *Store) UpsertAlert(ctx context.Context, record AlertRecord) error {
	_, err := s.db.ExecContext(ctx, `
		INSERT INTO alert_records (
			user_id, threshold, penalty_count, email, status, last_error
		) VALUES (?, ?, ?, ?, ?, ?)
		ON CONFLICT(user_id, threshold) DO UPDATE SET
			penalty_count = excluded.penalty_count,
			email = excluded.email,
			status = excluded.status,
			last_error = excluded.last_error,
			updated_at = CURRENT_TIMESTAMP
	`, record.UserID, record.Threshold, record.PenaltyCount, record.Email, record.Status, record.LastError)
	return err
}

func (s *Store) GetAlert(ctx context.Context, userID int64, threshold int) (AlertRecord, bool, error) {
	row := s.db.QueryRowContext(ctx, `
		SELECT user_id, threshold, penalty_count, email, status, last_error,
		       created_at, updated_at
		  FROM alert_records
		 WHERE user_id = ? AND threshold = ?
	`, userID, threshold)

	var record AlertRecord
	err := row.Scan(
		&record.UserID, &record.Threshold, &record.PenaltyCount, &record.Email, &record.Status, &record.LastError,
		&record.CreatedAt, &record.UpdatedAt,
	)
	if err == sql.ErrNoRows {
		return AlertRecord{}, false, nil
	}
	return record, err == nil, err
}

func (s *Store) MarkPenalized(ctx context.Context, penaltyKey string) error {
	_, err := s.db.ExecContext(ctx, `
		UPDATE audit_records
		   SET status = ?, last_error = '', updated_at = CURRENT_TIMESTAMP
		 WHERE penalty_key = ?
	`, StatusPenalized, penaltyKey)
	return err
}

func (s *Store) MarkFailed(ctx context.Context, penaltyKey, status, lastError string) error {
	_, err := s.db.ExecContext(ctx, `
		UPDATE audit_records
		   SET status = ?, last_error = ?, updated_at = CURRENT_TIMESTAMP
		 WHERE penalty_key = ?
	`, status, lastError, penaltyKey)
	return err
}

func (s *Store) ListFailed(ctx context.Context) ([]Record, error) {
	rows, err := s.db.QueryContext(ctx, `
		SELECT penalty_key, user_id, ops_error_id, client_request_id, request_id,
		       violation_code, penalty_amount, status, idempotency_key, notes, last_error,
		       created_at, updated_at
		  FROM audit_records
		 WHERE status IN (?, ?)
		 ORDER BY updated_at ASC
	`, StatusFailedRetryable, StatusFailedPermanent)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var out []Record
	for rows.Next() {
		var record Record
		if err := rows.Scan(
			&record.PenaltyKey, &record.UserID, &record.OpsErrorID, &record.ClientRequestID, &record.RequestID,
			&record.ViolationCode, &record.PenaltyAmount, &record.Status, &record.IdempotencyKey, &record.Notes, &record.LastError,
			&record.CreatedAt, &record.UpdatedAt,
		); err != nil {
			return nil, err
		}
		out = append(out, record)
	}
	return out, rows.Err()
}

func (s *Store) CountPenalizedByUserSince(ctx context.Context, userID int64, since time.Time) (int, error) {
	row := s.db.QueryRowContext(ctx, `
		SELECT COUNT(*)
		  FROM audit_records
		 WHERE user_id = ?
		   AND status = ?
		   AND updated_at >= ?
	`, userID, StatusPenalized, since.UTC().Format(time.RFC3339Nano))

	var count int
	if err := row.Scan(&count); err != nil {
		return 0, err
	}
	return count, nil
}

func (s *Store) PruneOlderThan(ctx context.Context, cutoff time.Time) error {
	cutoffValue := cutoff.UTC().Format(time.RFC3339Nano)
	if _, err := s.db.ExecContext(ctx, `
		DELETE FROM audit_records
		 WHERE updated_at < ?
	`, cutoffValue); err != nil {
		return err
	}
	_, err := s.db.ExecContext(ctx, `
		DELETE FROM alert_records
		 WHERE updated_at < ?
	`, cutoffValue)
	return err
}

func (s *Store) Close() error {
	if s == nil || s.db == nil {
		return nil
	}
	return s.db.Close()
}
