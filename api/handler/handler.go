package handler

import (
	"context"
	"regexp"

	"github.com/kjwardy/go-url/api/handler/auth"
	"github.com/kjwardy/go-url/api/logging"
	"github.com/kjwardy/go-url/api/model"
)

// Handler ...
type Handler struct {
	Auth                 *auth.Manager
	Logger               *logging.Logger
	FrontendEventLimiter *FrontendEventLimiter
}

var (
	urlModel              = &model.URL{}
	urlQueryModel         = &model.URLQuery{}
	invalidQueryModel     = &model.InvalidQuery{}
	validateKeyRegexp     = regexp.MustCompile("^[\\w-]+( +[\\w-]+)*$")
	validateKeyPathRegexp = regexp.MustCompile("^[\\w-]+( +[\\w-]+)*(\\/[\\w-]+( +[\\w-]+)*)*$")
)

func (h *Handler) logBackgroundResult(ctx context.Context, task string, err error) {
	if err == nil || h.Logger == nil {
		return
	}
	h.Logger.EventWithContext(ctx, "ERROR", "Background task failed", "background.task", "failure", map[string]interface{}{
		"background.task": task,
		"error.type":      "database_error",
	})
}

// ValidateKey validates a key against the required format
func ValidateKey(key string) bool {
	return validateKeyRegexp.MatchString(key)
}

// ValidateKeyPath validates a key with optional parameters
func ValidateKeyPath(key string) bool {
	return validateKeyPathRegexp.MatchString(key)
}
