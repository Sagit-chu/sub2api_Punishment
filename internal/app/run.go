package app

import (
	"context"
	"fmt"
	"io"
	"strings"
	"time"

	"sub2api-punishment/internal/alert"
	"sub2api-punishment/internal/policy"
	"sub2api-punishment/internal/state"
	"sub2api-punishment/internal/sub2api"
)

type Runner struct {
	Config   Config
	Client   Client
	Store    Store
	Notifier Notifier
	Now      func() time.Time
	Log      io.Writer
}

func (r Runner) RunOnce(ctx context.Context) (Summary, error) {
	now := time.Now().UTC()
	if r.Now != nil {
		now = r.Now().UTC()
	}
	start := now.Add(-r.Config.LookbackWindow)
	if r.Config.RetentionWindow > 0 {
		_ = r.Store.PruneOlderThan(ctx, now.Add(-r.Config.RetentionWindow))
	}

	var summary Summary
	for page := 1; ; page++ {
		items, err := r.Client.ListUpstreamErrors(ctx, sub2api.Query{
			StartTime: start,
			EndTime:   now,
			Page:      page,
			PageSize:  r.Config.PageSize,
			View:      "all",
		})
		if err != nil {
			return Summary{}, err
		}
		if len(items) == 0 {
			break
		}
		summary.Scanned += len(items)

		for _, item := range items {
			detail, err := r.Client.GetUpstreamError(ctx, item.ID)
			if err != nil {
				return summary, err
			}

			code, ok := policy.Classify(policy.Detail{
				UpstreamErrorMessage: detail.UpstreamErrorMessage,
				UpstreamErrorDetail:  detail.UpstreamErrorDetail,
				UpstreamErrors:       detail.UpstreamErrors,
				Message:              detail.Message,
			}, r.Config.MatchCodes)

			userID := userIDValue(detail.UserID)
			if userID <= 0 {
				_ = r.Store.UpsertDetected(ctx, state.Record{
					PenaltyKey:    fmt.Sprintf("skip:%d", item.ID),
					OpsErrorID:    detail.ID,
					RequestID:     detail.RequestID,
					Status:        state.StatusSkippedMissingID,
					PenaltyAmount: r.Config.PenaltyAmount,
				})
				summary.Ignored++
				continue
			}

			penaltyKey, keyOK := policy.BuildPenaltyKey(detail.ClientRequestID, userID, detail.RequestID)
			if !keyOK {
				_ = r.Store.UpsertDetected(ctx, state.Record{
					PenaltyKey:    fmt.Sprintf("skip:%d", item.ID),
					UserID:        userID,
					OpsErrorID:    detail.ID,
					RequestID:     detail.RequestID,
					Status:        state.StatusSkippedMissingID,
					PenaltyAmount: r.Config.PenaltyAmount,
				})
				summary.Ignored++
				continue
			}

			existing, exists, err := r.Store.GetByPenaltyKey(ctx, penaltyKey)
			if err != nil {
				return summary, err
			}
			if exists && existing.Status == state.StatusPenalized {
				summary.SkippedDuplicate++
				continue
			}

			notes := ""
			if ok {
				notes = policy.BuildPenaltyNote(code, detail.ClientRequestID, detail.RequestID, detail.ID)
			} else {
				logs, logErr := r.Client.ListSystemLogs(ctx, sub2api.Query{
					StartTime:       start,
					EndTime:         now,
					Page:            1,
					PageSize:        20,
					Q:               "policy_violation",
					RequestID:       detail.RequestID,
					ClientRequestID: detail.ClientRequestID,
				})
				if logErr == nil && len(logs) > 0 {
					notes = logs[0].Message
				}
				_ = r.Store.UpsertDetected(ctx, state.Record{
					PenaltyKey:      penaltyKey,
					UserID:          userID,
					OpsErrorID:      detail.ID,
					ClientRequestID: detail.ClientRequestID,
					RequestID:       detail.RequestID,
					PenaltyAmount:   r.Config.PenaltyAmount,
					Status:          state.StatusIgnoredNoExactHit,
					IdempotencyKey:  policy.BuildIdempotencyKey(penaltyKey),
					Notes:           notes,
				})
				summary.Ignored++
				continue
			}

			record := state.Record{
				PenaltyKey:      penaltyKey,
				UserID:          userID,
				OpsErrorID:      detail.ID,
				ClientRequestID: detail.ClientRequestID,
				RequestID:       detail.RequestID,
				ViolationCode:   code,
				PenaltyAmount:   r.Config.PenaltyAmount,
				Status:          state.StatusDetected,
				IdempotencyKey:  policy.BuildIdempotencyKey(penaltyKey),
				Notes:           notes,
			}
			if err := r.Store.UpsertDetected(ctx, record); err != nil {
				return summary, err
			}

			if r.Config.DryRun || !r.Config.PenaltyEnabled {
				summary.Ignored++
				continue
			}

			if err := r.Client.SubtractBalance(ctx, userID, r.Config.PenaltyAmount, notes, record.IdempotencyKey); err != nil {
				status := state.StatusFailedRetryable
				if strings.Contains(strings.ToLower(err.Error()), "status 4") {
					status = state.StatusFailedPermanent
				} else {
					summary.Retryable++
				}
				_ = r.Store.MarkFailed(ctx, penaltyKey, status, err.Error())
				r.logf("event=penalty_failed user_id=%d amount=%.2f code=%s client_request_id=%s request_id=%s ops_error_id=%d status=%s error=%q\n",
					userID, r.Config.PenaltyAmount, code, detail.ClientRequestID, detail.RequestID, detail.ID, status, err.Error())
				continue
			}

			if err := r.Store.MarkPenalized(ctx, penaltyKey); err != nil {
				return summary, err
			}
			r.logf("event=penalized user_id=%d amount=%.2f code=%s client_request_id=%s request_id=%s ops_error_id=%d at=%s\n",
				userID, r.Config.PenaltyAmount, code, detail.ClientRequestID, detail.RequestID, detail.ID, now.Format(time.RFC3339))
			summary.Penalized++

			if r.Notifier != nil && r.Config.AlertEnabled && len(r.Config.AlertThresholdLevels) > 0 {
				if err := r.Notifier.AfterPenalized(ctx, alert.Event{
					UserID:        userID,
					PenaltyAmount: r.Config.PenaltyAmount,
					Currency:      r.Config.PenaltyCurrency,
				}); err != nil {
					r.logf("event=alert_failed user_id=%d status=runner_hook error=%q\n", userID, err.Error())
				}
			}
		}

		if len(items) < r.Config.PageSize {
			break
		}
	}

	return summary, nil
}

func (r Runner) Replay(ctx context.Context, window time.Duration) (Summary, error) {
	clone := r
	clone.Config.LookbackWindow = window
	return clone.RunOnce(ctx)
}

func (r Runner) ListFailed(ctx context.Context) ([]state.Record, error) {
	return r.Store.ListFailed(ctx)
}

func (r Runner) Daemon(ctx context.Context) error {
	ticker := time.NewTicker(r.Config.PollInterval)
	defer ticker.Stop()

	if _, err := r.RunOnce(ctx); err != nil {
		return err
	}

	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-ticker.C:
			if _, err := r.RunOnce(ctx); err != nil {
				return err
			}
		}
	}
}

func userIDValue(v *int64) int64 {
	if v == nil {
		return 0
	}
	return *v
}

func (r Runner) logf(format string, args ...any) {
	if r.Log == nil {
		return
	}
	_, _ = fmt.Fprintf(r.Log, format, args...)
}
