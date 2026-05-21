package alert

import (
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"io"
	"net"
	"net/smtp"
	"strconv"
	"strings"
	"time"

	"sub2api-punishment/internal/state"
	"sub2api-punishment/internal/sub2api"
)

type Store interface {
	CountPenalizedByUserSince(context.Context, int64, time.Time) (int, error)
	GetAlert(context.Context, int64, int) (state.AlertRecord, bool, error)
	UpsertAlert(context.Context, state.AlertRecord) error
}

type UserClient interface {
	GetUser(context.Context, int64) (sub2api.User, error)
}

type Sender interface {
	Send(context.Context, Message) error
}

type Config struct {
	Store           Store
	UserClient      UserClient
	Sender          Sender
	Thresholds      []int
	RetentionWindow time.Duration
	SubjectTemplate string
	BodyTemplate    string
	Log             io.Writer
	Now             func() time.Time
}

type Event struct {
	UserID        int64
	PenaltyAmount float64
	Currency      string
}

type Message struct {
	To      string
	Subject string
	Body    string
}

type Notifier struct {
	store           Store
	userClient      UserClient
	sender          Sender
	thresholds      []int
	retentionWindow time.Duration
	subjectTemplate string
	bodyTemplate    string
	log             io.Writer
	now             func() time.Time
}

func NewNotifier(cfg Config) *Notifier {
	now := cfg.Now
	if now == nil {
		now = time.Now
	}
	return &Notifier{
		store:           cfg.Store,
		userClient:      cfg.UserClient,
		sender:          cfg.Sender,
		thresholds:      append([]int(nil), cfg.Thresholds...),
		retentionWindow: cfg.RetentionWindow,
		subjectTemplate: strings.TrimSpace(cfg.SubjectTemplate),
		bodyTemplate:    strings.TrimSpace(cfg.BodyTemplate),
		log:             cfg.Log,
		now:             now,
	}
}

func (n *Notifier) AfterPenalized(ctx context.Context, event Event) error {
	if n == nil || n.store == nil || n.userClient == nil || n.sender == nil || len(n.thresholds) == 0 {
		return nil
	}

	count, err := n.store.CountPenalizedByUserSince(ctx, event.UserID, n.now().UTC().Add(-n.retentionWindow))
	if err != nil {
		return err
	}

	threshold, ok, err := n.highestEligibleThreshold(ctx, event.UserID, count)
	if err != nil || !ok {
		return err
	}

	user, err := n.userClient.GetUser(ctx, event.UserID)
	if err != nil {
		status := classifyLookupFailure(err)
		if err := n.record(ctx, event.UserID, threshold, count, "", status, err.Error()); err != nil {
			return err
		}
		n.logf("event=alert_failed user_id=%d threshold=%d status=%s error=%q\n", event.UserID, threshold, status, err.Error())
		return nil
	}

	email := strings.TrimSpace(user.Email)
	if email == "" {
		if err := n.record(ctx, event.UserID, threshold, count, "", state.AlertStatusSkippedMissingEmail, ""); err != nil {
			return err
		}
		n.logf("event=alert_skipped_missing_email user_id=%d threshold=%d\n", event.UserID, threshold)
		return nil
	}

	msg := Message{
		To:      email,
		Subject: render(subjectTemplateDefault(n.subjectTemplate), data(event.UserID, count, threshold, event.PenaltyAmount, event.Currency, n.retentionWindow)),
		Body:    render(bodyTemplateDefault(n.bodyTemplate), data(event.UserID, count, threshold, event.PenaltyAmount, event.Currency, n.retentionWindow)),
	}

	if err := n.sender.Send(ctx, msg); err != nil {
		status := classifySMTPFailure(err)
		if recordErr := n.record(ctx, event.UserID, threshold, count, email, status, err.Error()); recordErr != nil {
			return recordErr
		}
		n.logf("event=alert_failed user_id=%d threshold=%d status=%s error=%q\n", event.UserID, threshold, status, err.Error())
		return nil
	}

	if err := n.record(ctx, event.UserID, threshold, count, email, state.AlertStatusSent, ""); err != nil {
		return err
	}
	n.logf("event=alert_sent user_id=%d threshold=%d penalty_count=%d email=%s\n", event.UserID, threshold, count, email)
	return nil
}

func (n *Notifier) highestEligibleThreshold(ctx context.Context, userID int64, count int) (int, bool, error) {
	for i := len(n.thresholds) - 1; i >= 0; i-- {
		threshold := n.thresholds[i]
		if count < threshold {
			continue
		}

		record, ok, err := n.store.GetAlert(ctx, userID, threshold)
		if err != nil {
			return 0, false, err
		}
		if ok && (record.Status == state.AlertStatusSent || record.Status == state.AlertStatusFailedPermanent) {
			return 0, false, nil
		}
		return threshold, true, nil
	}
	return 0, false, nil
}

func (n *Notifier) record(ctx context.Context, userID int64, threshold, count int, email, status, lastError string) error {
	return n.store.UpsertAlert(ctx, state.AlertRecord{
		UserID:       userID,
		Threshold:    threshold,
		PenaltyCount: count,
		Email:        email,
		Status:       status,
		LastError:    lastError,
	})
}

func subjectTemplateDefault(template string) string {
	if strings.TrimSpace(template) != "" {
		return template
	}
	return "[Sub2API] Account policy warning"
}

func bodyTemplateDefault(template string) string {
	if strings.TrimSpace(template) != "" {
		return template
	}
	return "Your account has reached {{threshold}} successful punishments within the last {{window}}. The current total is {{penalty_count}} for user {{user_id}}. Further violations may lead to additional penalties under operator policy."
}

func data(userID int64, penaltyCount, threshold int, penaltyAmount float64, currency string, window time.Duration) map[string]string {
	return map[string]string{
		"user_id":        strconv.FormatInt(userID, 10),
		"penalty_count":  strconv.Itoa(penaltyCount),
		"threshold":      strconv.Itoa(threshold),
		"penalty_amount": fmt.Sprintf("%.2f", penaltyAmount),
		"currency":       strings.TrimSpace(currency),
		"window":         window.String(),
	}
}

func render(template string, data map[string]string) string {
	out := template
	for key, value := range data {
		out = strings.ReplaceAll(out, "{{"+key+"}}", value)
	}
	return out
}

func classifyLookupFailure(err error) string {
	if status, ok := parseHTTPStatus(err); ok {
		if status >= 500 {
			return state.AlertStatusFailedRetryable
		}
		if status >= 400 {
			return state.AlertStatusFailedPermanent
		}
	}
	return state.AlertStatusFailedRetryable
}

func classifySMTPFailure(err error) string {
	if isRetryableTransportError(err) {
		return state.AlertStatusFailedRetryable
	}
	msg := strings.ToLower(err.Error())
	if strings.Contains(msg, "connection refused") || strings.Contains(msg, "temporary") || strings.Contains(msg, "timeout") || strings.Contains(msg, "status 4") {
		return state.AlertStatusFailedRetryable
	}
	return state.AlertStatusFailedPermanent
}

func isRetryableTransportError(err error) bool {
	var netErr net.Error
	return errors.As(err, &netErr) && (netErr.Timeout() || netErr.Temporary())
}

func parseHTTPStatus(err error) (int, bool) {
	msg := strings.ToLower(err.Error())
	idx := strings.LastIndex(msg, "status ")
	if idx < 0 {
		return 0, false
	}
	code, parseErr := strconv.Atoi(strings.TrimSpace(msg[idx+len("status "):]))
	if parseErr != nil {
		return 0, false
	}
	return code, true
}

type SMTPSender struct {
	Host     string
	Port     int
	Username string
	Password string
	From     string
	FromName string
	UseTLS   bool
}

func (s SMTPSender) Send(ctx context.Context, message Message) error {
	if strings.TrimSpace(s.Host) == "" || s.Port <= 0 {
		return fmt.Errorf("invalid smtp host or port")
	}
	if strings.TrimSpace(s.From) == "" {
		return fmt.Errorf("invalid smtp from address")
	}

	addr := fmt.Sprintf("%s:%d", s.Host, s.Port)
	conn, err := (&net.Dialer{}).DialContext(ctx, "tcp", addr)
	if err != nil {
		return err
	}
	defer conn.Close()
	if deadline, ok := ctx.Deadline(); ok {
		_ = conn.SetDeadline(deadline)
	}

	client, err := smtp.NewClient(conn, s.Host)
	if err != nil {
		return err
	}
	defer client.Close()

	if s.UseTLS {
		if err := client.StartTLS(&tls.Config{ServerName: s.Host}); err != nil {
			return err
		}
	}

	if s.Username != "" || s.Password != "" {
		if err := client.Auth(smtp.PlainAuth("", s.Username, s.Password, s.Host)); err != nil {
			return err
		}
	}

	if err := client.Mail(s.From); err != nil {
		return err
	}
	if err := client.Rcpt(message.To); err != nil {
		return err
	}

	w, err := client.Data()
	if err != nil {
		return err
	}
	body := fmt.Sprintf("From: %s\r\nTo: %s\r\nSubject: %s\r\nContent-Type: text/plain; charset=UTF-8\r\n\r\n%s\r\n",
		formattedFrom(s.FromName, s.From), message.To, message.Subject, message.Body)
	if _, err := w.Write([]byte(body)); err != nil {
		_ = w.Close()
		return err
	}
	if err := w.Close(); err != nil {
		return err
	}
	return client.Quit()
}

func formattedFrom(name, email string) string {
	name = strings.TrimSpace(name)
	if name == "" {
		return email
	}
	return fmt.Sprintf("%s <%s>", name, email)
}

func (n *Notifier) logf(format string, args ...any) {
	if n == nil || n.log == nil {
		return
	}
	_, _ = fmt.Fprintf(n.log, format, args...)
}
