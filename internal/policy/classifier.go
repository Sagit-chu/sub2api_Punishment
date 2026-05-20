package policy

import (
	"fmt"
	"strings"
)

type Detail struct {
	UpstreamErrorMessage string
	UpstreamErrorDetail  string
	UpstreamErrors       string
	Message              string
}

func Classify(detail Detail, matchCodes []string) (string, bool) {
	haystacks := []string{
		strings.TrimSpace(detail.UpstreamErrorMessage),
		strings.TrimSpace(detail.UpstreamErrorDetail),
		strings.TrimSpace(detail.UpstreamErrors),
		strings.TrimSpace(detail.Message),
	}
	for _, haystack := range haystacks {
		for _, code := range matchCodes {
			trimmed := strings.TrimSpace(code)
			if haystack != "" && trimmed != "" && strings.Contains(haystack, trimmed) {
				return trimmed, true
			}
		}
	}
	return "", false
}

func BuildPenaltyKey(clientRequestID string, userID int64, requestID string) (string, bool) {
	clientRequestID = strings.TrimSpace(clientRequestID)
	if clientRequestID != "" {
		return clientRequestID, true
	}
	requestID = strings.TrimSpace(requestID)
	if userID > 0 && requestID != "" {
		return fmt.Sprintf("%d:%s", userID, requestID), true
	}
	return "", false
}

func BuildPenaltyNote(code, clientRequestID, requestID string, opsErrorID int64) string {
	return fmt.Sprintf(
		"image policy violation; code=%s; client_request_id=%s; request_id=%s; ops_error_id=%d",
		strings.TrimSpace(code),
		strings.TrimSpace(clientRequestID),
		strings.TrimSpace(requestID),
		opsErrorID,
	)
}

func BuildIdempotencyKey(penaltyKey string) string {
	return "punishment:" + strings.TrimSpace(penaltyKey)
}
