package alert

import (
	"context"
	"errors"
	"strconv"
	"testing"
	"time"

	"sub2api-punishment/internal/state"
	"sub2api-punishment/internal/sub2api"
)

type fakeStore struct {
	counts   map[int64]int
	alerts   map[string]state.AlertRecord
	upserts  []state.AlertRecord
	countErr error
	getErr   error
}

func newFakeStore() *fakeStore {
	return &fakeStore{
		counts: make(map[int64]int),
		alerts: make(map[string]state.AlertRecord),
	}
}

func (s *fakeStore) CountPenalizedByUserSince(_ context.Context, userID int64, _ time.Time) (int, error) {
	if s.countErr != nil {
		return 0, s.countErr
	}
	return s.counts[userID], nil
}

func (s *fakeStore) GetAlert(_ context.Context, userID int64, threshold int) (state.AlertRecord, bool, error) {
	if s.getErr != nil {
		return state.AlertRecord{}, false, s.getErr
	}
	record, ok := s.alerts[fmtKey(userID, threshold)]
	return record, ok, nil
}

func (s *fakeStore) UpsertAlert(_ context.Context, record state.AlertRecord) error {
	s.alerts[fmtKey(record.UserID, record.Threshold)] = record
	s.upserts = append(s.upserts, record)
	return nil
}

type fakeUserClient struct {
	user sub2api.User
	err  error
}

func (c fakeUserClient) GetUser(context.Context, int64) (sub2api.User, error) {
	return c.user, c.err
}

type captureSender struct {
	message Message
	err     error
	calls   int
}

func (s *captureSender) Send(_ context.Context, message Message) error {
	s.calls++
	s.message = message
	return s.err
}

func TestNotifierSendsHighestEligibleThresholdOnce(t *testing.T) {
	store := newFakeStore()
	store.counts[42] = 6
	sender := &captureSender{}
	notifier := NewNotifier(Config{
		Store:           store,
		UserClient:      fakeUserClient{user: sub2api.User{ID: 42, Email: "user@example.com"}},
		Sender:          sender,
		Thresholds:      []int{3, 5, 10},
		RetentionWindow: 24 * time.Hour,
		FromName:        "hostcentral",
	})

	if err := notifier.AfterPenalized(context.Background(), Event{UserID: 42, PenaltyAmount: 1.5, Currency: "USD"}); err != nil {
		t.Fatalf("AfterPenalized returned error: %v", err)
	}
	if sender.calls != 1 {
		t.Fatalf("sender.calls = %d, want 1", sender.calls)
	}
	if sender.message.To != "user@example.com" {
		t.Fatalf("To = %q, want user@example.com", sender.message.To)
	}
	if sender.message.Subject != "[hostcentral] 账户处罚提醒" {
		t.Fatalf("Subject = %q", sender.message.Subject)
	}
	wantBody := "您好，\n\n这是 hostcentral 的自动提醒。\n\n处罚原因：生成图片违规\n您的账户在最近 24h0m0s 内已累计成功处罚 6 次，达到提醒阈值 5 次。\n\n用户ID：42\n\n如后续继续触发处罚，系统可能发送进一步提醒。\n此邮件由系统自动发送，请勿直接回复。"
	if sender.message.Body != wantBody {
		t.Fatalf("Body = %q", sender.message.Body)
	}
	if got := store.upserts[len(store.upserts)-1]; got.Status != state.AlertStatusSent || got.Threshold != 5 || got.PenaltyCount != 6 {
		t.Fatalf("alert record = %+v, want sent threshold 5", got)
	}
}

func TestNotifierSkipsMissingEmailWithoutFailing(t *testing.T) {
	store := newFakeStore()
	store.counts[42] = 3
	sender := &captureSender{}
	notifier := NewNotifier(Config{
		Store:           store,
		UserClient:      fakeUserClient{user: sub2api.User{ID: 42}},
		Sender:          sender,
		Thresholds:      []int{3},
		RetentionWindow: 24 * time.Hour,
	})

	if err := notifier.AfterPenalized(context.Background(), Event{UserID: 42, PenaltyAmount: 1, Currency: "USD"}); err != nil {
		t.Fatalf("AfterPenalized returned error: %v", err)
	}
	if sender.calls != 0 {
		t.Fatalf("sender.calls = %d, want 0", sender.calls)
	}
	if got := store.upserts[len(store.upserts)-1]; got.Status != state.AlertStatusSkippedMissingEmail {
		t.Fatalf("alert record = %+v, want skipped_missing_email", got)
	}
}

func TestNotifierClassifiesLookupFailures(t *testing.T) {
	cases := []struct {
		name string
		err  error
		want string
	}{
		{name: "retryable-transport", err: errors.New("dial tcp 127.0.0.1:1: connect: connection refused"), want: state.AlertStatusFailedRetryable},
		{name: "retryable-5xx", err: errors.New("GET /api/v1/admin/users/42 returned status 500"), want: state.AlertStatusFailedRetryable},
		{name: "permanent-4xx", err: errors.New("GET /api/v1/admin/users/42 returned status 404"), want: state.AlertStatusFailedPermanent},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			store := newFakeStore()
			store.counts[42] = 3
			sender := &captureSender{}
			notifier := NewNotifier(Config{
				Store:           store,
				UserClient:      fakeUserClient{err: tc.err},
				Sender:          sender,
				Thresholds:      []int{3},
				RetentionWindow: 24 * time.Hour,
			})

			if err := notifier.AfterPenalized(context.Background(), Event{UserID: 42, PenaltyAmount: 1, Currency: "USD"}); err != nil {
				t.Fatalf("AfterPenalized returned error: %v", err)
			}
			if sender.calls != 0 {
				t.Fatalf("sender.calls = %d, want 0", sender.calls)
			}
			if got := store.upserts[len(store.upserts)-1]; got.Status != tc.want {
				t.Fatalf("alert status = %s, want %s", got.Status, tc.want)
			}
		})
	}
}

func TestNotifierMarksRetryableAndPermanentFailures(t *testing.T) {
	t.Run("retryable", func(t *testing.T) {
		store := newFakeStore()
		store.counts[42] = 3
		sender := &captureSender{err: errors.New("connection refused")}
		notifier := NewNotifier(Config{
			Store:           store,
			UserClient:      fakeUserClient{user: sub2api.User{ID: 42, Email: "user@example.com"}},
			Sender:          sender,
			Thresholds:      []int{3},
			RetentionWindow: 24 * time.Hour,
		})
		if err := notifier.AfterPenalized(context.Background(), Event{UserID: 42, PenaltyAmount: 1, Currency: "USD"}); err != nil {
			t.Fatalf("AfterPenalized returned error: %v", err)
		}
		if got := store.upserts[len(store.upserts)-1].Status; got != state.AlertStatusFailedRetryable {
			t.Fatalf("status = %s, want %s", got, state.AlertStatusFailedRetryable)
		}
	})

	t.Run("permanent", func(t *testing.T) {
		store := newFakeStore()
		store.counts[42] = 3
		sender := &captureSender{err: errors.New("535 authentication failed")}
		notifier := NewNotifier(Config{
			Store:           store,
			UserClient:      fakeUserClient{user: sub2api.User{ID: 42, Email: "user@example.com"}},
			Sender:          sender,
			Thresholds:      []int{3},
			RetentionWindow: 24 * time.Hour,
		})
		if err := notifier.AfterPenalized(context.Background(), Event{UserID: 42, PenaltyAmount: 1, Currency: "USD"}); err != nil {
			t.Fatalf("AfterPenalized returned error: %v", err)
		}
		if got := store.upserts[len(store.upserts)-1].Status; got != state.AlertStatusFailedPermanent {
			t.Fatalf("status = %s, want %s", got, state.AlertStatusFailedPermanent)
		}
	})
}

func TestNotifierRendersTemplatePlaceholders(t *testing.T) {
	store := newFakeStore()
	store.counts[42] = 3
	sender := &captureSender{}
	notifier := NewNotifier(Config{
		Store:           store,
		UserClient:      fakeUserClient{user: sub2api.User{ID: 42, Email: "user@example.com"}},
		Sender:          sender,
		Thresholds:      []int{3},
		RetentionWindow: 12 * time.Hour,
		FromName:        "hostcentral",
		SubjectTemplate: "subject {{from_name}} {{user_id}} {{threshold}}",
		BodyTemplate:    "body {{from_name}} {{penalty_count}} {{penalty_amount}} {{currency}} {{window}}",
	})

	if err := notifier.AfterPenalized(context.Background(), Event{UserID: 42, PenaltyAmount: 2.5, Currency: "USD"}); err != nil {
		t.Fatalf("AfterPenalized returned error: %v", err)
	}
	if sender.message.Subject != "subject hostcentral 42 3" {
		t.Fatalf("Subject = %q", sender.message.Subject)
	}
	if sender.message.Body != "body hostcentral 3 2.50 USD 12h0m0s" {
		t.Fatalf("Body = %q", sender.message.Body)
	}
}

func fmtKey(userID int64, threshold int) string {
	return strconv.FormatInt(userID, 10) + ":" + strconv.Itoa(threshold)
}
