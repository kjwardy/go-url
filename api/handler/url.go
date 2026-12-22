package handler

import (
	"context"
	"net/http"

	"fmt"
	"strings"

	"github.com/kjwardy/go-url/api/config"
	"github.com/kjwardy/go-url/api/logging"
	"github.com/kjwardy/go-url/api/model"
	"github.com/kjwardy/go-url/api/utils"
	"github.com/labstack/echo"
)

func remove(s []string, r string) []string {
	for i, v := range s {
		if v == r {
			return append(s[:i], s[i+1:]...)
		}
	}
	return s
}

func (h *Handler) getSetDifference(keys []string, found []*model.URL) []string {
	var newKeys []string
	for _, key := range keys {
		newKeys = append(newKeys, strings.ToLower(strings.Split(key, "/")[0]))
	}
	for _, item := range found {
		newKeys = remove(newKeys, item.Key)
	}
	return newKeys
}

func (h *Handler) logQueryOutcomes(c echo.Context, keys []string, found []*model.URL) {
	if h.Logger == nil {
		return
	}
	authConfig := config.GetConfig().Auth
	clientIP := utils.ClientIP(
		c.Request().RemoteAddr,
		c.Request().Header.Get("X-Forwarded-For"),
		authConfig.AllowForwardedFor,
		authConfig.ForwardedForTrustLevel,
	)
	username := ""
	if h.Auth != nil {
		if identity, err := h.Auth.Identity(c); err == nil {
			username = identity.Username
		}
	}
	// Build a set of resolved keys for fast lookup
	resolved := make(map[string]bool, len(found))
	for _, item := range found {
		resolved[item.Key] = true
	}
	// Emit one event per distinct normalized requested key
	logged := make(map[string]bool, len(keys))
	for _, key := range keys {
		normalized := strings.ToLower(strings.Split(key, "/")[0])
		if normalized == "" || logged[normalized] {
			continue
		}
		logged[normalized] = true
		h.Logger.QueueQuery(c, normalized, resolved[normalized], clientIP, username)
	}
}

func (h *Handler) auditURLChange(c echo.Context, action logging.AuditAction, outcome logging.AuditOutcome, key string) {
	if h.Logger == nil {
		return
	}
	authConfig := config.GetConfig().Auth
	traceID, spanID := logging.TraceIDs(c.Request().Context())
	event := logging.AuditEvent{
		Action:    action,
		Outcome:   outcome,
		RequestID: logging.RequestID(c),
		TraceID:   traceID,
		SpanID:    spanID,
		SourceIP: utils.ClientIP(
			c.Request().RemoteAddr,
			c.Request().Header.Get("X-Forwarded-For"),
			authConfig.AllowForwardedFor,
			authConfig.ForwardedForTrustLevel,
		),
		URLKey: key,
	}
	if h.Auth != nil {
		if identity, err := h.Auth.Identity(c); err == nil {
			event.Provider = identity.Provider
			event.Subject = identity.Subject
			event.Username = identity.Username
		}
	}
	h.Logger.Audit(event)
}

func auditURLKey(key string) string {
	key = strings.ToLower(key)
	if !ValidateKey(key) {
		return ""
	}
	return key
}

// Url is the handler function for finding a url
// It will redirect the user to the desired url if one exists
func (h *Handler) Url(c echo.Context) (err error) {
	key := c.Request().URL.Path[1:]
	keys := strings.Split(key, ",")

	u, err := urlModel.GetUrlsFromKeys(c.Request().Context(), keys)

	if err != nil {
		return err
	}

	h.logQueryOutcomes(c, keys, u)

	if len(keys) != len(u) {
		missing := h.getSetDifference(keys, u)
		backgroundContext := context.WithoutCancel(c.Request().Context())
		go func() {
			h.logBackgroundResult(backgroundContext, "record_unresolved_queries", urlQueryModel.IncrementInvalidViewCount(backgroundContext, missing))
		}()
		if c.Request().Header.Get("Content-Type") != "application/json" {
			message := fmt.Sprintf("/go/%s?message=%s was not found in the database", missing[0], strings.Join(missing, ", "))
			return c.Redirect(http.StatusTemporaryRedirect, message)
		}
		return c.JSON(http.StatusNotFound, map[string]interface{}{
			"message":  "One or more of the links provided are invalid",
			"provided": keys,
			"valid":    u,
		})
	}

	// If any of the returned keys are aliases then resolve the aliases
	var resolvedUrls []string
	var aliases []string
	for _, u2 := range u {
		if len(u2.Alias) > 0 {
			aliases = append(aliases, u2.Alias...)
			keys = append(keys, u2.Alias...)
		} else {
			resolvedUrls = append(resolvedUrls, u2.URL)
		}
	}
	if len(aliases) > 0 {
		aliasUrls, err := urlModel.GetUrlsFromKeys(c.Request().Context(), aliases)
		if err != nil {
			return err
		}
		for _, u3 := range aliasUrls {
			resolvedUrls = append(resolvedUrls, u3.URL)
		}
	}

	// Increment the view count in the background as we don't want to delay the user
	// and even if it fails, it shouldn't stop the redirect
	backgroundKeys := append([]string(nil), keys...)
	backgroundContext := context.WithoutCancel(c.Request().Context())
	go func() {
		h.logBackgroundResult(backgroundContext, "record_successful_queries", urlModel.IncrementViewCount(backgroundContext, backgroundKeys))
	}()

	if len(resolvedUrls) > 1 {
		firstURL := resolvedUrls[0]
		remaining := make([]string, len(resolvedUrls)-1)
		for i := 0; i < len(resolvedUrls)-1; i++ {
			remaining[i] = resolvedUrls[i+1]
		}

		data := map[string]interface{}{
			"first_url": firstURL,
			"urls":      remaining,
		}

		return c.Render(http.StatusOK, "multiple.html", data)
	}

	return c.Redirect(http.StatusTemporaryRedirect, resolvedUrls[0])
}

// isAlias checks if the keys passed in are aliases
// returns error if an alias of an alias is used
func (h *Handler) isAlias(ctx context.Context, alias string) (bool, error) {
	keys := strings.Split(alias, ",")
	u, err := urlModel.GetUrlsFromKeys(ctx, keys)
	if err != nil {
		return false, err
	}
	if len(keys) != len(u) {
		message := "One or more of the urls or aliases provided are invalid"
		return false, echo.NewHTTPError(http.StatusBadRequest, message)
	}

	for _, key := range u {
		if key.URL == "" {
			message := fmt.Sprintf("You cannot alias an alias. '%s' is already an alias", key.Key)
			return false, echo.NewHTTPError(http.StatusBadRequest, message)
		}
	}
	return true, nil
}

func (h *Handler) validateUrl(c echo.Context) (*model.URL, error) {
	key := strings.ToLower(c.Param("key"))
	if valid := ValidateKey(key); !valid {
		message := "The key provided is not valid. It can only contain letters, numbers, spaces, _ and -"
		return nil, echo.NewHTTPError(http.StatusBadRequest, message)
	}
	u := &model.URL{
		Key: key,
	}

	if err := c.Bind(u); err != nil {
		return nil, err
	}

	// Validation
	if u.URL == "" {
		message := "url or alias is required"
		return nil, echo.NewHTTPError(http.StatusBadRequest, message)
	}
	_, err := utils.ValidateURL(u.URL)
	if err != nil {
		// Not a URL, let's check if it's an alias
		alias, err := h.isAlias(c.Request().Context(), u.URL)
		if err != nil {
			return nil, err
		}
		// Swap alias and url fields if we have an alias
		if alias {
			u.Alias = strings.Split(u.URL, ",")
			u.URL = ""
			return u, nil
		}

		return nil, echo.NewHTTPError(http.StatusBadRequest, "Invalid url or alias provided")
	}
	for _, host := range config.GetConfig().BlockedHosts {
		same, err := utils.SameHost(host, u.URL)
		if err != nil {
			return nil, echo.NewHTTPError(http.StatusInternalServerError, "Error parsing URL")
		}
		if same {
			return nil, echo.NewHTTPError(http.StatusBadRequest, "You cannot add a URL with this hostname")
		}
	}

	return u, nil
}

func (h *Handler) UpdateUrl(c echo.Context) error {
	u, err := h.validateUrl(c)
	if err != nil {
		h.auditURLChange(c, logging.AuditURLUpdate, logging.AuditFailure, auditURLKey(c.Param("key")))
		return err
	}
	if err := u.Update(c.Request().Context()); err != nil {
		h.auditURLChange(c, logging.AuditURLUpdate, logging.AuditFailure, u.Key)
		return err
	}
	h.auditURLChange(c, logging.AuditURLUpdate, logging.AuditSuccess, u.Key)
	return c.JSON(http.StatusOK, u)
}

func (h *Handler) CreateUrl(c echo.Context) error {
	u, err := h.validateUrl(c)
	if err != nil {
		h.auditURLChange(c, logging.AuditURLCreate, logging.AuditFailure, auditURLKey(c.Param("key")))
		return err
	}
	// Save post in database
	if err := u.Save(c.Request().Context()); err != nil {
		h.auditURLChange(c, logging.AuditURLCreate, logging.AuditFailure, u.Key)
		message := fmt.Sprintf("%s already exists. To update the url please search for it and use the edit button.", u.Key)
		return echo.NewHTTPError(http.StatusBadRequest, message)
	}
	h.auditURLChange(c, logging.AuditURLCreate, logging.AuditSuccess, u.Key)
	return c.JSON(http.StatusOK, u)
}

// DeleteUrl removes the URL matching the provided key
func (h *Handler) DeleteUrl(c echo.Context) error {
	key := strings.ToLower(c.Param("key"))
	if !ValidateKey(key) {
		h.auditURLChange(c, logging.AuditURLDelete, logging.AuditFailure, "")
		return echo.NewHTTPError(http.StatusBadRequest, "The key provided is not valid. It can only contain letters, numbers, spaces, _ and -")
	}
	u, err := urlModel.Find(c.Request().Context(), key)
	if err != nil {
		h.auditURLChange(c, logging.AuditURLDelete, logging.AuditFailure, key)
		return err
	}
	if u == nil {
		h.auditURLChange(c, logging.AuditURLDelete, logging.AuditFailure, key)
		return echo.NewHTTPError(http.StatusNotFound, fmt.Sprintf("%s was not found in the database", key))
	}
	if err := u.Delete(c.Request().Context()); err != nil {
		h.auditURLChange(c, logging.AuditURLDelete, logging.AuditFailure, key)
		return err
	}
	h.auditURLChange(c, logging.AuditURLDelete, logging.AuditSuccess, key)
	return c.NoContent(http.StatusNoContent)
}
