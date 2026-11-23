package handler

import (
	"context"
	"fmt"
	"net/http"
	"strconv"
	"strings"

	"github.com/ifnodoraemon/openDataAnalysis/auth"
	"github.com/ifnodoraemon/openDataAnalysis/domain"
)

const (
	defaultListLimit = 20
	maxListLimit     = 200
)

func parsePaginationParams(r *http.Request, limitParam, offsetParam string) (int, int, error) {
	limit := defaultListLimit
	if raw := strings.TrimSpace(r.URL.Query().Get(limitParam)); raw != "" {
		parsed, err := strconv.Atoi(raw)
		if err != nil || parsed <= 0 {
			return 0, 0, fmt.Errorf("%s 必须是正整数", limitParam)
		}
		if parsed > maxListLimit {
			parsed = maxListLimit
		}
		limit = parsed
	}
	offset := 0
	if raw := strings.TrimSpace(r.URL.Query().Get(offsetParam)); raw != "" {
		parsed, err := strconv.Atoi(raw)
		if err != nil || parsed < 0 {
			return 0, 0, fmt.Errorf("%s 必须是非负整数", offsetParam)
		}
		offset = parsed
	}
	return limit, offset, nil
}

func ensureSession(ctx context.Context, identity auth.Identity) (*domain.Session, error) {
	sess, _, err := sessionManager.GetOrCreate(ctx, "", identity.WorkspaceID, identity.UserID)
	if err != nil {
		return nil, err
	}
	record, err := sessionRepo.GetByID(ctx, sess.ID)
	if err != nil {
		return nil, err
	}
	return record, nil
}

func serializeSession(session domain.Session) map[string]interface{} {
	item := map[string]interface{}{
		"id":         session.ID,
		"title":      session.Title,
		"lastSeenAt": session.LastSeenAt,
		"createdAt":  session.CreatedAt,
	}
	if session.LastRunID != nil {
		item["lastRunId"] = *session.LastRunID
	}
	return item
}
