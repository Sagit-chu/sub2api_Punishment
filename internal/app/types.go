package app

import (
	"context"
	"time"

	"sub2api-punishment/internal/state"
	"sub2api-punishment/internal/sub2api"
)

type Config struct {
	PollInterval    time.Duration
	LookbackWindow  time.Duration
	RetentionWindow time.Duration
	PageSize        int
	PenaltyEnabled  bool
	PenaltyAmount   float64
	MatchCodes      []string
	DryRun          bool
}

type Client interface {
	ListUpstreamErrors(context.Context, sub2api.Query) ([]sub2api.UpstreamError, error)
	GetUpstreamError(context.Context, int64) (sub2api.UpstreamErrorDetail, error)
	ListSystemLogs(context.Context, sub2api.Query) ([]sub2api.SystemLog, error)
	SubtractBalance(context.Context, int64, float64, string, string) error
}

type Store interface {
	UpsertDetected(context.Context, state.Record) error
	GetByPenaltyKey(context.Context, string) (state.Record, bool, error)
	MarkPenalized(context.Context, string) error
	MarkFailed(context.Context, string, string, string) error
	ListFailed(context.Context) ([]state.Record, error)
	PruneOlderThan(context.Context, time.Time) error
}

type Summary struct {
	Scanned          int
	Penalized        int
	SkippedDuplicate int
	Ignored          int
	Retryable        int
}
