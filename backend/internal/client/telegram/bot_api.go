package telegram

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"html"
	"io"
	"log/slog"
	"math"
	"mime/multipart"
	"net/http"
	"net/url"
	"os"
	"reflect"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/sony/gobreaker"
)

var (
	ErrUnauthorized    = errors.New("telegram api: unauthorized (invalid token)")
	ErrNotFound        = errors.New("telegram api: not found (invalid token format or endpoint)")
	ErrForbidden       = errors.New("telegram api: forbidden (bot was blocked or removed)")
	ErrMessageNotFound = errors.New("telegram api: message to delete not found")
)

type APIError struct {
	Code    int
	Message string
}

func (e *APIError) Error() string {
	return fmt.Sprintf("telegram api error [%d]: %s", e.Code, e.Message)
}

type BotAPIClient struct {
	token   string
	client  *http.Client
	baseURL string
	cb      *gobreaker.CircuitBreaker
}

func NewBotAPIClient(token string) *BotAPIClient {
	baseURL := os.Getenv("TELEGRAM_API_URL")
	if baseURL == "" {
		baseURL = "https://api.telegram.org"
	}

	cbSettings := gobreaker.Settings{
		Name:        "telegram-bot-api",
		MaxRequests: 5,
		Interval:    60 * time.Second,
		Timeout:     30 * time.Second,
		ReadyToTrip: func(counts gobreaker.Counts) bool {
			return counts.ConsecutiveFailures >= 5
		},
		OnStateChange: func(name string, from gobreaker.State, to gobreaker.State) {
			slog.Warn("Circuit breaker state change",
				"name", name,
				"from", from.String(),
				"to", to.String(),
			)
		},
		IsSuccessful: func(err error) bool {
			if err == nil {
				return true
			}
			if errors.Is(err, ErrUnauthorized) || errors.Is(err, ErrNotFound) || errors.Is(err, ErrForbidden) || errors.Is(err, ErrMessageNotFound) {
				return true
			}
			var apiErr *APIError
			if errors.As(err, &apiErr) {
				if apiErr.Code >= 400 && apiErr.Code < 500 {
					return true
				}
			}
			return false
		},
	}

	return &BotAPIClient{
		token:   token,
		baseURL: baseURL,
		client: &http.Client{
			Timeout: 10 * time.Second,
			Transport: &http.Transport{
				MaxIdleConns:        100,
				MaxIdleConnsPerHost: 20,
				IdleConnTimeout:     90 * time.Second,
			},
		},
		cb: gobreaker.NewCircuitBreaker(cbSettings),
	}
}

// EscapeHTML escapes special HTML characters in text for Telegram HTML parse_mode.
func EscapeHTML(text string) string {
	r := strings.NewReplacer(
		"&", "&amp;",
		"<", "&lt;",
		">", "&gt;",
	)
	return r.Replace(text)
}

// IsNil checks if an interface is nil, including typed nil pointers, maps, slices, or channels.
func IsNil(i interface{}) bool {
	if i == nil {
		return true
	}
	v := reflect.ValueOf(i)
	switch v.Kind() {
	case reflect.Chan, reflect.Func, reflect.Map, reflect.Pointer, reflect.UnsafePointer, reflect.Interface, reflect.Slice:
		return v.IsNil()
	}
	return false
}

// apiResponse represents the standard Telegram Bot API response.
type apiResponse struct {
	OK          bool            `json:"ok"`
	Result      json.RawMessage `json:"result"`
	Description string          `json:"description"`
	ErrorCode   int             `json:"error_code"`
	Parameters  *struct {
		RetryAfter int `json:"retry_after"`
	} `json:"parameters,omitempty"`
}

type maskedError struct {
	err   error
	token string
}

func (m *maskedError) Error() string {
	return strings.ReplaceAll(m.err.Error(), m.token, "xxxx_masked_token")
}

func (m *maskedError) Unwrap() error {
	return m.err
}

func (c *BotAPIClient) sanitizeError(err error) error {
	if err == nil {
		return nil
	}
	var urlErr *url.Error
	if errors.As(err, &urlErr) {
		redactedURL := urlErr.URL
		if c.token != "" {
			redactedURL = strings.ReplaceAll(urlErr.URL, c.token, "xxxx_masked_token")
		}
		return &url.Error{
			Op:  urlErr.Op,
			URL: redactedURL,
			Err: c.sanitizeError(urlErr.Err),
		}
	}
	errMsg := err.Error()
	if c.token != "" && strings.Contains(errMsg, c.token) {
		return errors.New(strings.ReplaceAll(errMsg, c.token, "xxxx_masked_token"))
	}
	return err
}

func (c *BotAPIClient) maskTokenInError(err error) error {
	if err == nil {
		return nil
	}
	sanitized := c.sanitizeError(err)
	if c.token != "" && (strings.Contains(err.Error(), c.token) || strings.Contains(sanitized.Error(), "xxxx_masked_token")) {
		return &maskedError{err: sanitized, token: c.token}
	}
	return sanitized
}

func (c *BotAPIClient) Request(ctx context.Context, method string, payload interface{}) (json.RawMessage, error) {
	result, err := c.cb.Execute(func() (interface{}, error) {
		return c.doRequestWithRetry(ctx, method, payload, 3)
	})
	if err != nil {
		return nil, c.maskTokenInError(err)
	}
	return result.(json.RawMessage), nil
}

// RequestNoRetry executes a single Telegram Bot API call without automatic retries.
// Use for non-idempotent channel broadcasts (e.g. sendMessage) where retrying after a
// read timeout or dropped response would post duplicate messages.
func (c *BotAPIClient) RequestNoRetry(ctx context.Context, method string, payload interface{}) (json.RawMessage, error) {
	result, err := c.cb.Execute(func() (interface{}, error) {
		return c.doRequestWithRetry(ctx, method, payload, 1)
	})
	if err != nil {
		return nil, c.maskTokenInError(err)
	}
	return result.(json.RawMessage), nil
}

func (c *BotAPIClient) RequestMultipart(ctx context.Context, method string, fields map[string]string, files map[string][]byte) (json.RawMessage, error) {
	result, err := c.cb.Execute(func() (interface{}, error) {
		return c.doMultipartRequestWithRetry(ctx, method, fields, files, 3)
	})
	if err != nil {
		return nil, c.maskTokenInError(err)
	}
	return result.(json.RawMessage), nil
}

// RequestMultipartNoRetry executes a single multipart Telegram Bot API call without automatic retries.
func (c *BotAPIClient) RequestMultipartNoRetry(ctx context.Context, method string, fields map[string]string, files map[string][]byte) (json.RawMessage, error) {
	result, err := c.cb.Execute(func() (interface{}, error) {
		return c.doMultipartRequestWithRetry(ctx, method, fields, files, 1)
	})
	if err != nil {
		return nil, c.maskTokenInError(err)
	}
	return result.(json.RawMessage), nil
}

func (c *BotAPIClient) doMultipartRequestWithRetry(ctx context.Context, method string, fields map[string]string, files map[string][]byte, maxRetries int) (json.RawMessage, error) {
	if maxRetries < 1 {
		maxRetries = 1
	}
	apiURL := fmt.Sprintf("%s/bot%s/%s", c.baseURL, c.token, method)

	skipNextBackoff := false

	for attempt := 0; attempt < maxRetries; attempt++ {
		if attempt > 0 && !skipNextBackoff {
			backoff := time.Duration(500*math.Pow(2, float64(attempt-1))) * time.Millisecond
			slog.Info("Retrying Telegram API multipart request",
				"method", method,
				"attempt", attempt+1,
				"backoff", backoff,
			)
			select {
			case <-ctx.Done():
				return nil, ctx.Err()
			case <-time.After(backoff):
			}
		}
		skipNextBackoff = false

		var body bytes.Buffer
		writer := multipart.NewWriter(&body)

		for k, v := range fields {
			if err := writer.WriteField(k, v); err != nil {
				return nil, fmt.Errorf("failed to write multipart field %s: %w", k, err)
			}
		}

		for fieldName, data := range files {
			fileName := "card.png"
			if fieldName != "photo" {
				fileName = fieldName + ".png"
			}
			part, err := writer.CreateFormFile(fieldName, fileName)
			if err != nil {
				return nil, fmt.Errorf("failed to create multipart form file %s: %w", fieldName, err)
			}
			if _, err := part.Write(data); err != nil {
				return nil, fmt.Errorf("failed to write multipart file data %s: %w", fieldName, err)
			}
		}

		if err := writer.Close(); err != nil {
			return nil, fmt.Errorf("failed to close multipart writer: %w", err)
		}

		req, err := http.NewRequestWithContext(ctx, http.MethodPost, apiURL, &body)
		if err != nil {
			return nil, fmt.Errorf("failed to create multipart request: %w", err)
		}
		req.Header.Set("Content-Type", writer.FormDataContentType())

		resp, err := c.client.Do(req)
		if err != nil {
			if attempt < maxRetries-1 {
				continue
			}
			return nil, fmt.Errorf("telegram api network error after %d attempts: %w", maxRetries, err)
		}

		var result apiResponse
		decodeErr := json.NewDecoder(resp.Body).Decode(&result)
		resp.Body.Close()

		if decodeErr != nil {
			if attempt < maxRetries-1 {
				continue
			}
			return nil, fmt.Errorf("failed to decode telegram response: %w", decodeErr)
		}

		if result.OK {
			return result.Result, nil
		}

		if result.ErrorCode == 429 {
			if result.Parameters != nil && result.Parameters.RetryAfter > 0 {
				retryAfter := time.Duration(result.Parameters.RetryAfter) * time.Second
				slog.Warn("Telegram rate limit hit, waiting retry_after",
					"method", method,
					"retry_after_seconds", result.Parameters.RetryAfter,
				)
				if attempt < maxRetries-1 {
					select {
					case <-ctx.Done():
						return nil, &APIError{Code: 429, Message: fmt.Sprintf("rate limit hit, context cancelled while waiting: %v", ctx.Err())}
					case <-time.After(retryAfter):
					}
					skipNextBackoff = true
					continue
				}
			} else {
				slog.Warn("Telegram rate limit hit (no retry_after), will use exponential backoff", "method", method)
				if attempt < maxRetries-1 {
					continue
				}
			}
		}

		if result.ErrorCode >= 500 && attempt < maxRetries-1 {
			continue
		}

		if result.ErrorCode == 401 {
			return nil, fmt.Errorf("%w: %s", ErrUnauthorized, result.Description)
		}
		if result.ErrorCode == 403 {
			return nil, fmt.Errorf("%w: %s", ErrForbidden, result.Description)
		}
		if result.ErrorCode == 404 {
			return nil, fmt.Errorf("%w: %s", ErrNotFound, result.Description)
		}
		return nil, &APIError{Code: result.ErrorCode, Message: result.Description}
	}

	return nil, fmt.Errorf("telegram api: max retries exceeded for method %s", method)
}


func (c *BotAPIClient) doRequestWithRetry(ctx context.Context, method string, payload interface{}, maxRetries int) (json.RawMessage, error) {
	if maxRetries < 1 {
		maxRetries = 1
	}
	url := fmt.Sprintf("%s/bot%s/%s", c.baseURL, c.token, method)

	var body []byte
	if !IsNil(payload) {
		var err error
		body, err = json.Marshal(payload)
		if err != nil {
			return nil, fmt.Errorf("failed to marshal payload: %w", err)
		}
	}

	skipNextBackoff := false

	for attempt := 0; attempt < maxRetries; attempt++ {
		var bodyReader io.Reader
		if body != nil {
			bodyReader = bytes.NewBuffer(body)
		}

		if attempt > 0 && !skipNextBackoff {
			// Exponential backoff: 500ms, 1s, 2s
			backoff := time.Duration(500*math.Pow(2, float64(attempt-1))) * time.Millisecond
			slog.Info("Retrying Telegram API request",
				"method", method,
				"attempt", attempt+1,
				"backoff", backoff,
			)
			select {
			case <-ctx.Done():
				return nil, ctx.Err()
			case <-time.After(backoff):
			}
		}
		skipNextBackoff = false

		req, err := http.NewRequestWithContext(ctx, http.MethodPost, url, bodyReader)
		if err != nil {
			return nil, fmt.Errorf("failed to create request: %w", err)
		}
		req.Header.Set("Content-Type", "application/json")

		resp, err := c.client.Do(req)
		if err != nil {
			// Network error — retryable
			if attempt < maxRetries-1 {
				continue
			}
			return nil, fmt.Errorf("telegram api network error after %d attempts: %w", maxRetries, err)
		}

		var result apiResponse
		decodeErr := json.NewDecoder(resp.Body).Decode(&result)
		resp.Body.Close()

		if decodeErr != nil {
			if attempt < maxRetries-1 {
				continue
			}
			return nil, fmt.Errorf("failed to decode telegram response: %w", decodeErr)
		}

		// Success
		if result.OK {
			return result.Result, nil
		}

		// Handle 429 Too Many Requests
		if result.ErrorCode == 429 {
			if result.Parameters != nil && result.Parameters.RetryAfter > 0 {
				retryAfter := time.Duration(result.Parameters.RetryAfter) * time.Second
				slog.Warn("Telegram rate limit hit, waiting retry_after",
					"method", method,
					"retry_after_seconds", result.Parameters.RetryAfter,
				)
				if attempt < maxRetries-1 {
					select {
					case <-ctx.Done():
						// Return 429 error instead of ctx.Err() so circuit breaker doesn't trip on context timeouts during rate limits
						return nil, &APIError{Code: 429, Message: fmt.Sprintf("rate limit hit, context cancelled while waiting: %v", ctx.Err())}
					case <-time.After(retryAfter):
					}
					skipNextBackoff = true
					continue
				}
			} else {
				slog.Warn("Telegram rate limit hit (no retry_after), will use exponential backoff", "method", method)
				if attempt < maxRetries-1 {
					continue
				}
			}
		}

		// Handle 5xx server errors — retryable
		if result.ErrorCode >= 500 && attempt < maxRetries-1 {
			continue
		}

		// Non-retryable error (4xx except 429)
		if result.ErrorCode == 401 {
			return nil, fmt.Errorf("%w: %s", ErrUnauthorized, result.Description)
		}
		if result.ErrorCode == 403 {
			return nil, fmt.Errorf("%w: %s", ErrForbidden, result.Description)
		}
		if result.ErrorCode == 404 {
			return nil, fmt.Errorf("%w: %s", ErrNotFound, result.Description)
		}
		if result.ErrorCode == 400 && strings.Contains(strings.ToLower(result.Description), "message to delete not found") {
			return nil, fmt.Errorf("%w: %s", ErrMessageNotFound, result.Description)
		}
		return nil, &APIError{Code: result.ErrorCode, Message: result.Description}
	}

	return nil, fmt.Errorf("telegram api: max retries exceeded for method %s", method)
}

func (c *BotAPIClient) DeleteMessage(ctx context.Context, chatID int64, messageID int) error {
	_, err := c.Request(ctx, "deleteMessage", map[string]interface{}{
		"chat_id":    chatID,
		"message_id": messageID,
	})
	return err
}

func (c *BotAPIClient) SendMessage(ctx context.Context, chatID int64, text string, replyToID *int, threadID *int) error {
	_, err := c.SendMessageWithResult(ctx, chatID, text, replyToID, threadID)
	return err
}

type PhotoSize struct {
	FileID string `json:"file_id"`
	Width  int    `json:"width"`
	Height int    `json:"height"`
}

type MessageResult struct {
	MessageID int         `json:"message_id"`
	Photo     []PhotoSize `json:"photo,omitempty"`
}

// BestPhotoFileID returns the highest-resolution Telegram file_id attached to this message, if any.
func (m MessageResult) BestPhotoFileID() string {
	if len(m.Photo) == 0 {
		return ""
	}
	return m.Photo[len(m.Photo)-1].FileID
}

func (c *BotAPIClient) SendMessageWithResult(ctx context.Context, chatID int64, text string, replyToID *int, threadID *int, parseMode ...string) (*MessageResult, error) {
	mode := "HTML"
	if len(parseMode) > 0 {
		mode = parseMode[0]
	}
	payload := map[string]interface{}{
		"chat_id": chatID,
		"text":    text,
	}
	if mode != "" {
		payload["parse_mode"] = mode
	}
	if replyToID != nil {
		payload["reply_to_message_id"] = *replyToID
	}
	if threadID != nil {
		payload["message_thread_id"] = *threadID
	}
	resp, err := c.Request(ctx, "sendMessage", payload)
	if err != nil {
		return nil, err
	}
	var res MessageResult
	if err := json.Unmarshal(resp, &res); err != nil {
		return nil, fmt.Errorf("failed to parse message result: %w", err)
	}
	return &res, nil
}

func (c *BotAPIClient) GetChatMember(ctx context.Context, chatID interface{}, userID int64) (string, error) {
	resp, err := c.Request(ctx, "getChatMember", map[string]interface{}{
		"chat_id": chatID,
		"user_id": userID,
	})
	if err != nil {
		return "", err
	}
	var member struct {
		Status string `json:"status"`
	}
	if err := json.Unmarshal(resp, &member); err != nil {
		return "", fmt.Errorf("failed to parse member status: %w", err)
	}
	return member.Status, nil
}

func (c *BotAPIClient) ApproveChatJoinRequest(ctx context.Context, chatID interface{}, userID int64) error {
	_, err := c.Request(ctx, "approveChatJoinRequest", map[string]interface{}{
		"chat_id": chatID,
		"user_id": userID,
	})
	return err
}

func (c *BotAPIClient) DeclineChatJoinRequest(ctx context.Context, chatID interface{}, userID int64) error {
	_, err := c.Request(ctx, "declineChatJoinRequest", map[string]interface{}{
		"chat_id": chatID,
		"user_id": userID,
	})
	return err
}

func (c *BotAPIClient) RestrictChatMember(ctx context.Context, chatID int64, userID int64, untilDate int64) error {
	_, err := c.Request(ctx, "restrictChatMember", map[string]interface{}{
		"chat_id": chatID,
		"user_id": userID,
		"permissions": map[string]bool{
			"can_send_messages":         false,
			"can_send_audios":           false,
			"can_send_documents":        false,
			"can_send_photos":           false,
			"can_send_videos":           false,
			"can_send_video_notes":      false,
			"can_send_voice_notes":      false,
			"can_send_polls":            false,
			"can_send_other_messages":   false,
			"can_add_web_page_previews": false,
		},
		"use_independent_chat_permissions": true,
		"until_date":                       untilDate,
	})
	return err
}

func (c *BotAPIClient) BanChatMember(ctx context.Context, chatID int64, userID int64, untilDate int64, revokeMessages bool) error {
	_, err := c.Request(ctx, "banChatMember", map[string]interface{}{
		"chat_id":         chatID,
		"user_id":         userID,
		"until_date":      untilDate,
		"revoke_messages": revokeMessages,
	})
	return err
}

func (c *BotAPIClient) UnbanChatMember(ctx context.Context, chatID int64, userID int64, onlyIfBanned bool) error {
	_, err := c.Request(ctx, "unbanChatMember", map[string]interface{}{
		"chat_id":        chatID,
		"user_id":        userID,
		"only_if_banned": onlyIfBanned,
	})
	return err
}

type TelegramChatMemberUser struct {
	ID        int64  `json:"id"`
	IsBot     bool   `json:"is_bot"`
	FirstName string `json:"first_name"`
	Username  string `json:"username,omitempty"`
	IsPremium bool   `json:"is_premium,omitempty"`
}

type TelegramChatMemberResponse struct {
	User   TelegramChatMemberUser `json:"user"`
	Status string                 `json:"status"`
}

func (c *BotAPIClient) GetChatMemberFull(ctx context.Context, chatID int64, userID int64) (*TelegramChatMemberResponse, error) {
	respBytes, err := c.Request(ctx, "getChatMember", map[string]interface{}{
		"chat_id": chatID,
		"user_id": userID,
	})
	if err != nil {
		return nil, err
	}
	var res TelegramChatMemberResponse
	if err := json.Unmarshal(respBytes, &res); err != nil {
		return nil, fmt.Errorf("failed to parse getChatMember result: %w", err)
	}
	return &res, nil
}


func (c *BotAPIClient) UnrestrictChatMember(ctx context.Context, chatID int64, userID int64) error {
	_, err := c.Request(ctx, "restrictChatMember", map[string]interface{}{
		"chat_id": chatID,
		"user_id": userID,
		"permissions": map[string]bool{
			"can_send_messages":         true,
			"can_send_audios":           true,
			"can_send_documents":        true,
			"can_send_photos":           true,
			"can_send_videos":           true,
			"can_send_video_notes":      true,
			"can_send_voice_notes":      true,
			"can_send_polls":            true,
			"can_send_other_messages":   true,
			"can_add_web_page_previews": true,
			"can_invite_users":          true,
			"can_pin_messages":          true,
		},
		"use_independent_chat_permissions": true,
	})
	return err
}

func (c *BotAPIClient) RestrictChatMemberWithPermissions(ctx context.Context, chatID int64, userID int64, permissions ChatPermissions, untilDate int64) error {
	payload := map[string]interface{}{
		"chat_id":                          chatID,
		"user_id":                          userID,
		"permissions":                      permissions,
		"use_independent_chat_permissions": true,
	}
	if untilDate > 0 {
		payload["until_date"] = untilDate
	}
	_, err := c.Request(ctx, "restrictChatMember", payload)
	return err
}

func (c *BotAPIClient) PromoteChatMember(ctx context.Context, chatID int64, userID int64, perms map[string]bool) error {
	payload := map[string]interface{}{
		"chat_id": chatID,
		"user_id": userID,
	}
	for k, v := range perms {
		payload[k] = v
	}
	_, err := c.Request(ctx, "promoteChatMember", payload)
	return err
}

func (c *BotAPIClient) SetChatAdministratorCustomTitle(ctx context.Context, chatID int64, userID int64, title string) error {
	_, err := c.Request(ctx, "setChatAdministratorCustomTitle", map[string]interface{}{
		"chat_id":      chatID,
		"user_id":      userID,
		"custom_title": title,
	})
	return err
}

func (c *BotAPIClient) SendMessageWithMarkup(ctx context.Context, chatID int64, text string, markup interface{}, threadID *int, parseMode ...string) (*MessageResult, error) {
	mode := "HTML"
	if len(parseMode) > 0 {
		mode = parseMode[0]
	}
	payload := map[string]interface{}{
		"chat_id": chatID,
		"text":    text,
	}
	if !IsNil(markup) {
		payload["reply_markup"] = markup
	}
	if mode != "" {
		payload["parse_mode"] = mode
	}
	if threadID != nil {
		payload["message_thread_id"] = *threadID
	}
	resp, err := c.Request(ctx, "sendMessage", payload)
	if err != nil && mode != "" && strings.Contains(strings.ToLower(err.Error()), "can't parse entities") {
		// Fallback without parse_mode: strip HTML tags so raw markup never leaks to users
		delete(payload, "parse_mode")
		payload["text"] = StripHTMLTags(text)
		resp, err = c.Request(ctx, "sendMessage", payload)
	}
	if err != nil {
		return nil, err
	}
	var res MessageResult
	if err := json.Unmarshal(resp, &res); err != nil {
		return nil, fmt.Errorf("failed to parse message result: %w", err)
	}
	return &res, nil
}

func (c *BotAPIClient) SendMessageWithReplyAndMarkup(ctx context.Context, chatID int64, text string, replyToID *int, markup interface{}, threadID *int, parseMode ...string) (*MessageResult, error) {
	mode := "HTML"
	if len(parseMode) > 0 {
		mode = parseMode[0]
	}
	payload := map[string]interface{}{
		"chat_id": chatID,
		"text":    text,
	}
	if !IsNil(markup) {
		payload["reply_markup"] = markup
	}
	if mode != "" {
		payload["parse_mode"] = mode
	}
	if replyToID != nil {
		payload["reply_to_message_id"] = *replyToID
	}
	if threadID != nil {
		payload["message_thread_id"] = *threadID
	}
	resp, err := c.Request(ctx, "sendMessage", payload)
	if err != nil {
		return nil, err
	}
	var res MessageResult
	if err := json.Unmarshal(resp, &res); err != nil {
		return nil, fmt.Errorf("failed to parse message result: %w", err)
	}
	return &res, nil
}



func (c *BotAPIClient) AnswerCallbackQuery(ctx context.Context, queryID string, text string, showAlert bool) error {
	_, err := c.Request(ctx, "answerCallbackQuery", map[string]interface{}{
		"callback_query_id": queryID,
		"text":              text,
		"show_alert":        showAlert,
	})
	return err
}

func (c *BotAPIClient) PinChatMessage(ctx context.Context, chatID int64, messageID int) error {
	_, err := c.Request(ctx, "pinChatMessage", map[string]interface{}{
		"chat_id":    chatID,
		"message_id": messageID,
	})
	return err
}

type User struct {
	ID        int64  `json:"id"`
	IsBot     bool   `json:"is_bot"`
	FirstName string `json:"first_name"`
	Username  string `json:"username,omitempty"`
}

func (c *BotAPIClient) BaseURL() string {
	return c.baseURL
}

func (c *BotAPIClient) Token() string {
	return c.token
}

func (c *BotAPIClient) GetUserProfilePhotoURL(ctx context.Context, userID int64) (string, error) {
	resp, err := c.Request(ctx, "getUserProfilePhotos", map[string]interface{}{
		"user_id": userID,
		"limit":   1,
	})
	if err != nil {
		return "", err
	}

	var photosResult struct {
		TotalCount int `json:"total_count"`
		Photos     [][]struct {
			FileID string `json:"file_id"`
		} `json:"photos"`
	}
	if err := json.Unmarshal(resp, &photosResult); err != nil {
		return "", err
	}

	if photosResult.TotalCount == 0 || len(photosResult.Photos) == 0 || len(photosResult.Photos[0]) == 0 {
		return "", nil
	}

	sizes := photosResult.Photos[0]
	fileID := sizes[len(sizes)-1].FileID

	fileResp, err := c.Request(ctx, "getFile", map[string]interface{}{
		"file_id": fileID,
	})
	if err != nil {
		return "", err
	}

	var fileResult struct {
		FilePath string `json:"file_path"`
	}
	if err := json.Unmarshal(fileResp, &fileResult); err != nil {
		return "", err
	}

	return fileResult.FilePath, nil
}

func (c *BotAPIClient) GetMe(ctx context.Context) (*User, error) {
	resp, err := c.Request(ctx, "getMe", nil)
	if err != nil {
		return nil, err
	}
	var me User
	if err := json.Unmarshal(resp, &me); err != nil {
		return nil, err
	}
	return &me, nil
}

func (c *BotAPIClient) GetChatMemberCount(ctx context.Context, chatID interface{}) (int, error) {
	resp, err := c.Request(ctx, "getChatMemberCount", map[string]interface{}{
		"chat_id": chatID,
	})
	if err != nil {
		return 0, err
	}
	var count int
	err = json.Unmarshal(resp, &count)
	return count, err
}

type ChatPhoto struct {
	SmallFileID       string `json:"small_file_id"`
	SmallFileUniqueID string `json:"small_file_unique_id"`
	BigFileID         string `json:"big_file_id"`
	BigFileUniqueID   string `json:"big_file_unique_id"`
}

type ChatPermissions struct {
	CanSendMessages       *bool `json:"can_send_messages,omitempty"`
	CanSendAudios         *bool `json:"can_send_audios,omitempty"`
	CanSendDocuments      *bool `json:"can_send_documents,omitempty"`
	CanSendPhotos         *bool `json:"can_send_photos,omitempty"`
	CanSendVideos         *bool `json:"can_send_videos,omitempty"`
	CanSendVideoNotes     *bool `json:"can_send_video_notes,omitempty"`
	CanSendVoiceNotes     *bool `json:"can_send_voice_notes,omitempty"`
	CanSendPolls          *bool `json:"can_send_polls,omitempty"`
	CanSendOtherMessages  *bool `json:"can_send_other_messages,omitempty"`
	CanAddWebPagePreviews *bool `json:"can_add_web_page_previews,omitempty"`
	CanChangeInfo         *bool `json:"can_change_info,omitempty"`
	CanInviteUsers        *bool `json:"can_invite_users,omitempty"`
	CanPinMessages        *bool `json:"can_pin_messages,omitempty"`
	CanManageTopics       *bool `json:"can_manage_topics,omitempty"`
}

type ChatResult struct {
	ID                            int64            `json:"id"`
	Type                          string           `json:"type"`
	Title                         string           `json:"title,omitempty"`
	Username                      *string          `json:"username,omitempty"`
	Description                   string           `json:"description,omitempty"`
	Photo                         *ChatPhoto       `json:"photo,omitempty"`
	HasProtectedContent           bool             `json:"has_protected_content,omitempty"`
	HasHiddenMembers              bool             `json:"has_hidden_members,omitempty"`
	HasAggressiveAntiSpamEnabled  bool             `json:"has_aggressive_anti_spam_enabled,omitempty"`
	JoinToSendMessages            bool             `json:"join_to_send_messages,omitempty"`
	JoinByRequest                 bool             `json:"join_by_request,omitempty"`
	SlowModeDelay                 int              `json:"slow_mode_delay,omitempty"`
	Permissions                   *ChatPermissions `json:"permissions,omitempty"`
}

type FileResult struct {
	FileID       string `json:"file_id"`
	FileUniqueID string `json:"file_unique_id"`
	FileSize     int    `json:"file_size,omitempty"`
	FilePath     string `json:"file_path,omitempty"`
}

func (c *BotAPIClient) GetChat(ctx context.Context, chatID interface{}) (*ChatResult, error) {
	resp, err := c.Request(ctx, "getChat", map[string]interface{}{
		"chat_id": chatID,
	})
	if err != nil {
		return nil, err
	}
	var res ChatResult
	if err := json.Unmarshal(resp, &res); err != nil {
		return nil, err
	}
	return &res, nil
}

func (c *BotAPIClient) SetChatPermissions(ctx context.Context, chatID interface{}, permissions ChatPermissions, useIndependentChatPermissions bool) error {
	payload := map[string]interface{}{
		"chat_id":                          chatID,
		"permissions":                      permissions,
		"use_independent_chat_permissions": useIndependentChatPermissions,
	}
	_, err := c.Request(ctx, "setChatPermissions", payload)
	return err
}

func (c *BotAPIClient) SetChatSlowModeDelay(ctx context.Context, chatID interface{}, slowModeDelay int) error {
	_, err := c.Request(ctx, "setChatSlowModeDelay", map[string]interface{}{
		"chat_id":         chatID,
		"slow_mode_delay": slowModeDelay,
	})
	return err
}

// GetFile retrieves file info from Telegram
func (c *BotAPIClient) GetFile(ctx context.Context, fileID string) (*FileResult, error) {
	resp, err := c.Request(ctx, "getFile", map[string]interface{}{
		"file_id": fileID,
	})
	if err != nil {
		return nil, err
	}
	var res FileResult
	if err := json.Unmarshal(resp, &res); err != nil {
		return nil, err
	}
	return &res, nil
}

// GetChatPhotoURL retrieves the direct download URL for a chat's profile photo
func (c *BotAPIClient) GetChatPhotoURL(ctx context.Context, chatID interface{}) (string, error) {
	chat, err := c.GetChat(ctx, chatID)
	if err != nil {
		return "", err
	}
	if chat.Photo == nil || chat.Photo.BigFileID == "" {
		return "", nil // No photo
	}

	fileRes, err := c.GetFile(ctx, chat.Photo.BigFileID)
	if err != nil {
		return "", err
	}

	if fileRes.FilePath == "" {
		return "", fmt.Errorf("file_path is empty")
	}

	// Construct the URL. The client struct needs the token, which it uses internally.
	// We can access c.token.
	url := fmt.Sprintf("https://api.telegram.org/file/bot%s/%s", c.token, fileRes.FilePath)
	return url, nil
}

// SetChatTitle sets a new title for the chat
func (c *BotAPIClient) SetChatTitle(ctx context.Context, chatID interface{}, title string) error {
	_, err := c.Request(ctx, "setChatTitle", map[string]interface{}{
		"chat_id": chatID,
		"title":   title,
	})
	return err
}

// SetChatDescription sets a new description for the chat
func (c *BotAPIClient) SetChatDescription(ctx context.Context, chatID interface{}, description string) error {
	_, err := c.Request(ctx, "setChatDescription", map[string]interface{}{
		"chat_id":     chatID,
		"description": description,
	})
	return err
}

// DeleteChatPhoto deletes the chat photo
func (c *BotAPIClient) DeleteChatPhoto(ctx context.Context, chatID interface{}) error {
	_, err := c.Request(ctx, "deleteChatPhoto", map[string]interface{}{
		"chat_id": chatID,
	})
	return err
}

// SetChatPhoto downloads a photo from URL and sets it as the chat profile photo
func (c *BotAPIClient) SetChatPhoto(ctx context.Context, chatID interface{}, photoURL string) error {
	// 1. Download the photo
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, photoURL, nil)
	if err != nil {
		return fmt.Errorf("failed to create download request for photo: %w", err)
	}

	resp, err := c.client.Do(req)
	if err != nil {
		return fmt.Errorf("failed to download photo: %w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("failed to download photo: status code %d", resp.StatusCode)
	}

	// 2. Prepare multipart/form-data
	body := &bytes.Buffer{}
	writer := multipart.NewWriter(body)

	// Add chat_id field
	chatIDStr := fmt.Sprintf("%v", chatID)
	_ = writer.WriteField("chat_id", chatIDStr)

	// Add photo field
	part, err := writer.CreateFormFile("photo", "photo.jpg")
	if err != nil {
		return fmt.Errorf("failed to create form file: %w", err)
	}

	if _, err = io.Copy(part, resp.Body); err != nil {
		return fmt.Errorf("failed to copy photo data: %w", err)
	}

	if err = writer.Close(); err != nil {
		return fmt.Errorf("failed to close multipart writer: %w", err)
	}

	// 3. Send to Telegram
	tgURL := fmt.Sprintf("%s/bot%s/setChatPhoto", c.baseURL, c.token)
	tgReq, err := http.NewRequestWithContext(ctx, http.MethodPost, tgURL, body)
	if err != nil {
		return fmt.Errorf("failed to create telegram request: %w", err)
	}
	tgReq.Header.Set("Content-Type", writer.FormDataContentType())

	tgResp, err := c.client.Do(tgReq)
	if err != nil {
		return c.maskTokenInError(fmt.Errorf("telegram setChatPhoto request failed: %w", err))
	}
	defer tgResp.Body.Close()

	var tgResult apiResponse
	if err := json.NewDecoder(tgResp.Body).Decode(&tgResult); err != nil {
		return c.maskTokenInError(fmt.Errorf("failed to decode setChatPhoto response: %w", err))
	}

	if !tgResult.OK {
		return c.maskTokenInError(fmt.Errorf("setChatPhoto failed: %s", tgResult.Description))
	}

	return nil
}

// SendDocumentBytes sends a document file from in-memory byte slice using multipart/form-data.
func (c *BotAPIClient) SendDocumentBytes(ctx context.Context, chatID int64, filename string, data []byte, caption string, replyToID *int, threadID *int) error {
	body := &bytes.Buffer{}
	writer := multipart.NewWriter(body)

	_ = writer.WriteField("chat_id", strconv.FormatInt(chatID, 10))
	if caption != "" {
		_ = writer.WriteField("caption", caption)
		_ = writer.WriteField("parse_mode", "HTML")
	}
	if replyToID != nil {
		_ = writer.WriteField("reply_to_message_id", strconv.Itoa(*replyToID))
	}
	if threadID != nil {
		_ = writer.WriteField("message_thread_id", strconv.Itoa(*threadID))
	}

	part, err := writer.CreateFormFile("document", filename)
	if err != nil {
		return fmt.Errorf("failed to create document form field: %w", err)
	}

	if _, err := io.Copy(part, bytes.NewReader(data)); err != nil {
		return fmt.Errorf("failed to copy document bytes: %w", err)
	}

	if err := writer.Close(); err != nil {
		return fmt.Errorf("failed to close multipart writer: %w", err)
	}

	tgURL := fmt.Sprintf("%s/bot%s/sendDocument", c.baseURL, c.token)
	tgReq, err := http.NewRequestWithContext(ctx, http.MethodPost, tgURL, body)
	if err != nil {
		return fmt.Errorf("failed to create telegram request: %w", err)
	}
	tgReq.Header.Set("Content-Type", writer.FormDataContentType())

	tgResp, err := c.client.Do(tgReq)
	if err != nil {
		return c.maskTokenInError(fmt.Errorf("telegram sendDocument request failed: %w", err))
	}
	defer tgResp.Body.Close()

	var tgResult apiResponse
	if err := json.NewDecoder(tgResp.Body).Decode(&tgResult); err != nil {
		return c.maskTokenInError(fmt.Errorf("failed to decode sendDocument response: %w", err))
	}

	if !tgResult.OK {
		return c.maskTokenInError(fmt.Errorf("sendDocument failed: %s", tgResult.Description))
	}

	return nil
}

// ForwardMessage forwards a Telegram message from one chat to another
func (c *BotAPIClient) ForwardMessage(ctx context.Context, targetChatID interface{}, fromChatID int64, messageID int) error {
	_, err := c.Request(ctx, "forwardMessage", map[string]interface{}{
		"chat_id":      targetChatID,
		"from_chat_id": fromChatID,
		"message_id":   messageID,
	})
	return err
}

type ChatMemberAdmin struct {
	User        User   `json:"user"`
	Status      string `json:"status"` // "creator", "administrator"
	CustomTitle string `json:"custom_title,omitempty"`
}

// GetChatAdministrators retrieves a list of administrators for a Telegram chat
func (c *BotAPIClient) GetChatAdministrators(ctx context.Context, chatID interface{}) ([]ChatMemberAdmin, error) {
	resp, err := c.Request(ctx, "getChatAdministrators", map[string]interface{}{
		"chat_id": chatID,
	})
	if err != nil {
		return nil, err
	}
	var admins []ChatMemberAdmin
	err = json.Unmarshal(resp, &admins)
	return admins, err
}

// handleEditError ignores non-critical errors during message edits in channels.
func handleEditError(err error) error {
	if err == nil {
		return nil
	}
	if errors.Is(err, ErrForbidden) {
		return nil
	}
	var apiErr *APIError
	if errors.As(err, &apiErr) {
		if apiErr.Code == 429 {
			return nil
		}
		if apiErr.Code == 400 && strings.Contains(strings.ToLower(apiErr.Message), "message is not modified") {
			return nil
		}
	}
	return err
}

// LeaveChat makes the bot leave a group or channel
func (c *BotAPIClient) LeaveChat(ctx context.Context, chatID interface{}) error {
	_, err := c.Request(ctx, "leaveChat", map[string]interface{}{
		"chat_id": chatID,
	})
	return err
}

// UnpinChatMessage unpins a message in a chat
func (c *BotAPIClient) UnpinChatMessage(ctx context.Context, chatID interface{}, messageID int) error {
	payload := map[string]interface{}{
		"chat_id": chatID,
	}
	if messageID > 0 {
		payload["message_id"] = messageID
	}
	_, err := c.Request(ctx, "unpinChatMessage", payload)
	return err
}

// UnpinAllChatMessages unpins all messages in a chat
func (c *BotAPIClient) UnpinAllChatMessages(ctx context.Context, chatID interface{}) error {
	_, err := c.Request(ctx, "unpinAllChatMessages", map[string]interface{}{
		"chat_id": chatID,
	})
	return err
}

// ExportChatInviteLink generates a new primary invite link for a chat
func (c *BotAPIClient) ExportChatInviteLink(ctx context.Context, chatID interface{}) (string, error) {
	resp, err := c.Request(ctx, "exportChatInviteLink", map[string]interface{}{
		"chat_id": chatID,
	})
	if err != nil {
		return "", err
	}
	var link string
	err = json.Unmarshal(resp, &link)
	return link, err
}



// EditMessageReplyMarkup edits the reply markup of a message
func (c *BotAPIClient) EditMessageReplyMarkup(ctx context.Context, chatID interface{}, messageID int, markup interface{}) error {
	payload := map[string]interface{}{
		"chat_id":    chatID,
		"message_id": messageID,
	}
	if !IsNil(markup) {
		payload["reply_markup"] = markup
	} else {
		payload["reply_markup"] = map[string]interface{}{
			"inline_keyboard": [][]interface{}{},
		}
	}
	_, err := c.Request(ctx, "editMessageReplyMarkup", payload)
	return handleEditError(err)
}

// EditMessageText edits the text of a message
func (c *BotAPIClient) EditMessageText(ctx context.Context, chatID interface{}, messageID int, text string, parseMode ...string) error {
	mode := "HTML"
	if len(parseMode) > 0 {
		mode = parseMode[0]
	}
	payload := map[string]interface{}{
		"chat_id":    chatID,
		"message_id": messageID,
		"text":       text,
	}
	if mode != "" {
		payload["parse_mode"] = mode
	}
	_, err := c.Request(ctx, "editMessageText", payload)
	if err != nil && mode != "" && strings.Contains(strings.ToLower(err.Error()), "can't parse entities") {
		delete(payload, "parse_mode")
		payload["text"] = StripHTMLTags(text)
		_, err = c.Request(ctx, "editMessageText", payload)
	}
	return handleEditError(err)
}

// EditMessageTextWithMarkup edits both text and markup of a message
func (c *BotAPIClient) EditMessageTextWithMarkup(ctx context.Context, chatID interface{}, messageID int, text string, markup interface{}, parseMode ...string) error {
	mode := "HTML"
	if len(parseMode) > 0 {
		mode = parseMode[0]
	}
	payload := map[string]interface{}{
		"chat_id":    chatID,
		"message_id": messageID,
		"text":       text,
	}
	if mode != "" {
		payload["parse_mode"] = mode
	}
	if !IsNil(markup) {
		payload["reply_markup"] = markup
	}
	_, err := c.Request(ctx, "editMessageText", payload)
	if err != nil && mode != "" && strings.Contains(strings.ToLower(err.Error()), "can't parse entities") {
		delete(payload, "parse_mode")
		payload["text"] = StripHTMLTags(text)
		_, err = c.Request(ctx, "editMessageText", payload)
	}
	return handleEditError(err)
}

// EditMessageCaptionWithMarkup edits the caption of a media message
func (c *BotAPIClient) EditMessageCaptionWithMarkup(ctx context.Context, chatID interface{}, messageID int, caption string, markup interface{}) error {
	payload := map[string]interface{}{
		"chat_id":    chatID,
		"message_id": messageID,
		"caption":    caption,
	}
	if !IsNil(markup) {
		payload["reply_markup"] = markup
	}
	_, err := c.Request(ctx, "editMessageCaption", payload)
	return handleEditError(err)
}

// CopyMessage copies messages of any kind
func (c *BotAPIClient) CopyMessage(ctx context.Context, targetChatID interface{}, fromChatID interface{}, messageID int, markup interface{}) error {
	payload := map[string]interface{}{
		"chat_id":      targetChatID,
		"from_chat_id": fromChatID,
		"message_id":   messageID,
	}
	if !IsNil(markup) {
		payload["reply_markup"] = markup
	}
	_, err := c.Request(ctx, "copyMessage", payload)
	return err
}

type StarTransaction struct {
	ID     string `json:"id"`
	Amount int    `json:"amount"`
	Date   int    `json:"date"`
	Source struct {
		Type string `json:"type"`
		User *User  `json:"user,omitempty"`
	} `json:"source"`
	Receiver struct {
		Type string `json:"type"`
	} `json:"receiver"`
}

type StarTransactions struct {
	Transactions []StarTransaction `json:"transactions"`
}

func (c *BotAPIClient) GetStarTransactions(ctx context.Context) (*StarTransactions, error) {
	resp, err := c.Request(ctx, "getStarTransactions", nil)
	if err != nil {
		return nil, err
	}
	var res StarTransactions
	if err := json.Unmarshal(resp, &res); err != nil {
		return nil, err
	}
	return &res, nil
}

// RefundStarPayment refunds a successful payment in Telegram Stars (Bot API 7.4+).
func (c *BotAPIClient) RefundStarPayment(ctx context.Context, userID int64, telegramPaymentChargeID string) error {
	_, err := c.Request(ctx, "refundStarPayment", map[string]interface{}{
		"user_id":                     userID,
		"telegram_payment_charge_id": telegramPaymentChargeID,
	})
	return err
}

// SendPhoto sends a photo by URL or file_id
func (c *BotAPIClient) SendPhoto(ctx context.Context, chatID int64, photoURL string, caption string, parseMode ...string) (*MessageResult, error) {
	mode := "HTML"
	if len(parseMode) > 0 {
		mode = parseMode[0]
	}
	payload := map[string]interface{}{
		"chat_id": chatID,
		"photo":   photoURL,
	}
	if caption != "" {
		payload["caption"] = caption
	}
	if mode != "" {
		payload["parse_mode"] = mode
	}

	resp, err := c.Request(ctx, "sendPhoto", payload)
	if err != nil {
		return nil, err
	}

	var res MessageResult
	if err := json.Unmarshal(resp, &res); err != nil {
		return nil, fmt.Errorf("failed to parse sendPhoto result: %w", err)
	}
	return &res, nil
}

// SendPhotoWithMarkup sends a photo by URL or file_id along with inline keyboard markup and optional threadID.
func (c *BotAPIClient) SendPhotoWithMarkup(ctx context.Context, chatID int64, photoURL string, caption string, markup interface{}, threadID *int, parseMode ...string) (*MessageResult, error) {
	mode := "HTML"
	if len(parseMode) > 0 {
		mode = parseMode[0]
	}
	payload := map[string]interface{}{
		"chat_id": chatID,
		"photo":   photoURL,
	}
	if caption != "" {
		payload["caption"] = caption
	}
	if !IsNil(markup) {
		payload["reply_markup"] = markup
	}
	if mode != "" {
		payload["parse_mode"] = mode
	}
	if threadID != nil && *threadID != 0 {
		payload["message_thread_id"] = *threadID
	}

	resp, err := c.Request(ctx, "sendPhoto", payload)
	if err != nil && mode != "" && strings.Contains(strings.ToLower(err.Error()), "can't parse entities") {
		delete(payload, "parse_mode")
		if caption != "" {
			payload["caption"] = StripHTMLTags(caption)
		}
		resp, err = c.Request(ctx, "sendPhoto", payload)
	}
	if err != nil {
		return nil, err
	}

	var res MessageResult
	if err := json.Unmarshal(resp, &res); err != nil {
		return nil, fmt.Errorf("failed to parse sendPhotoWithMarkup result: %w", err)
	}
	return &res, nil
}

// SendPhotoBytesWithMarkup uploads photo bytes directly using multipart/form-data with optional inline keyboard markup and threadID.
func (c *BotAPIClient) SendPhotoBytesWithMarkup(ctx context.Context, chatID int64, photoBytes []byte, caption string, markup interface{}, threadID *int, parseMode ...string) (*MessageResult, error) {
	mode := "HTML"
	if len(parseMode) > 0 {
		mode = parseMode[0]
	}

	fields := map[string]string{
		"chat_id": strconv.FormatInt(chatID, 10),
	}
	if caption != "" {
		fields["caption"] = caption
	}
	if mode != "" {
		fields["parse_mode"] = mode
	}
	if threadID != nil && *threadID != 0 {
		fields["message_thread_id"] = strconv.Itoa(*threadID)
	}
	if !IsNil(markup) {
		markupBytes, err := json.Marshal(markup)
		if err == nil {
			fields["reply_markup"] = string(markupBytes)
		}
	}

	files := map[string][]byte{
		"photo": photoBytes,
	}

	resp, err := c.RequestMultipart(ctx, "sendPhoto", fields, files)
	if err != nil && mode != "" && strings.Contains(strings.ToLower(err.Error()), "can't parse entities") {
		delete(fields, "parse_mode")
		if caption != "" {
			fields["caption"] = StripHTMLTags(caption)
		}
		resp, err = c.RequestMultipart(ctx, "sendPhoto", fields, files)
	}
	if err != nil {
		return nil, err
	}

	var res MessageResult
	if err := json.Unmarshal(resp, &res); err != nil {
		return nil, fmt.Errorf("failed to parse sendPhotoBytesWithMarkup result: %w", err)
	}
	return &res, nil
}

// SendTwoPhotosMediaGroupBytes uploads two photos together as a single Telegram album (sendMediaGroup)
// using multipart/form-data, attaching the caption to the first photo so both images appear side-by-side above the caption.
func (c *BotAPIClient) SendTwoPhotosMediaGroupBytes(ctx context.Context, chatID int64, photo1Bytes []byte, photo2Bytes []byte, caption string, threadID *int, parseMode ...string) ([]MessageResult, error) {
	mode := "HTML"
	if len(parseMode) > 0 {
		mode = parseMode[0]
	}

	buildMediaJSON := func(capText, capMode string) (string, error) {
		item1 := map[string]string{
			"type":  "photo",
			"media": "attach://photo1",
		}
		if capText != "" {
			item1["caption"] = capText
			if capMode != "" {
				item1["parse_mode"] = capMode
			}
		}
		item2 := map[string]string{
			"type":  "photo",
			"media": "attach://photo2",
		}
		b, err := json.Marshal([]map[string]string{item1, item2})
		return string(b), err
	}

	mediaStr, err := buildMediaJSON(caption, mode)
	if err != nil {
		return nil, fmt.Errorf("failed to marshal media group: %w", err)
	}

	fields := map[string]string{
		"chat_id": strconv.FormatInt(chatID, 10),
		"media":   mediaStr,
	}
	if threadID != nil && *threadID != 0 {
		fields["message_thread_id"] = strconv.Itoa(*threadID)
	}
	files := map[string][]byte{
		"photo1": photo1Bytes,
		"photo2": photo2Bytes,
	}

	resp, err := c.RequestMultipart(ctx, "sendMediaGroup", fields, files)
	if err != nil && mode != "" && strings.Contains(strings.ToLower(err.Error()), "can't parse entities") {
		if plainMedia, mErr := buildMediaJSON(StripHTMLTags(caption), ""); mErr == nil {
			fields["media"] = plainMedia
			resp, err = c.RequestMultipart(ctx, "sendMediaGroup", fields, files)
		}
	}
	if err != nil {
		return nil, err
	}

	var res []MessageResult
	if err := json.Unmarshal(resp, &res); err != nil {
		return nil, fmt.Errorf("failed to parse sendMediaGroup result: %w", err)
	}
	return res, nil
}



// FlexibleString handles unmarshaling JSON values that can be either numbers or strings.
type FlexibleString string

func (fs *FlexibleString) UnmarshalJSON(b []byte) error {
	if len(b) == 0 || string(b) == "null" {
		*fs = ""
		return nil
	}
	var s string
	if err := json.Unmarshal(b, &s); err == nil {
		*fs = FlexibleString(s)
		return nil
	}
	var i int64
	if err := json.Unmarshal(b, &i); err == nil {
		*fs = FlexibleString(strconv.FormatInt(i, 10))
		return nil
	}
	var f float64
	if err := json.Unmarshal(b, &f); err == nil {
		*fs = FlexibleString(strconv.FormatFloat(f, 'f', -1, 64))
		return nil
	}
	*fs = FlexibleString(string(b))
	return nil
}

func (fs FlexibleString) String() string {
	return string(fs)
}

type EphemeralMessageResult struct {
	MessageID          int            `json:"message_id"`
	EphemeralMessageID FlexibleString `json:"ephemeral_message_id"`
}

// EphemeralMessageParameters represents parameters for sending an ephemeral message (Bot API 10.3+).
type EphemeralMessageParameters struct {
	ReceiverUserID int64 `json:"receiver_user_id,omitempty"`
}

// SendEphemeralMessage sends a text message visible only to a specific user in a group chat.
func (c *BotAPIClient) SendEphemeralMessage(ctx context.Context, chatID int64, receiverUserID int64, text string, threadID *int, parseMode ...string) (*EphemeralMessageResult, error) {
	mode := "HTML"
	if len(parseMode) > 0 {
		mode = parseMode[0]
	}
	payload := map[string]interface{}{
		"chat_id": chatID,
		"ephemeral_message_parameters": map[string]interface{}{
			"receiver_user_id": receiverUserID,
		},
		"receiver_user_id": receiverUserID, // Kept for backwards compatibility with pre-10.3 servers
		"text":             text,
	}
	if mode != "" {
		payload["parse_mode"] = mode
	}
	if threadID != nil {
		payload["message_thread_id"] = *threadID
	}
	resp, err := c.Request(ctx, "sendMessage", payload)
	if err != nil {
		return nil, err
	}
	var res EphemeralMessageResult
	if err := json.Unmarshal(resp, &res); err != nil {
		return nil, fmt.Errorf("failed to parse ephemeral message result: %w", err)
	}
	if string(res.EphemeralMessageID) == "" && res.MessageID != 0 {
		res.EphemeralMessageID = FlexibleString(fmt.Sprintf("%d", res.MessageID))
	}
	return &res, nil
}

// SendEphemeralMessageWithMarkup sends a text message with inline markup visible only to a specific user in a group chat.
func (c *BotAPIClient) SendEphemeralMessageWithMarkup(ctx context.Context, chatID int64, receiverUserID int64, text string, markup interface{}, threadID *int, parseMode ...string) (*EphemeralMessageResult, error) {
	mode := "HTML"
	if len(parseMode) > 0 {
		mode = parseMode[0]
	}
	payload := map[string]interface{}{
		"chat_id": chatID,
		"ephemeral_message_parameters": map[string]interface{}{
			"receiver_user_id": receiverUserID,
		},
		"receiver_user_id": receiverUserID, // Kept for backwards compatibility with pre-10.3 servers
		"text":             text,
	}
	if !IsNil(markup) {
		payload["reply_markup"] = markup
	}
	if mode != "" {
		payload["parse_mode"] = mode
	}
	if threadID != nil {
		payload["message_thread_id"] = *threadID
	}
	resp, err := c.Request(ctx, "sendMessage", payload)
	if err != nil {
		return nil, err
	}
	var res EphemeralMessageResult
	if err := json.Unmarshal(resp, &res); err != nil {
		return nil, fmt.Errorf("failed to parse ephemeral message result with markup: %w", err)
	}
	if string(res.EphemeralMessageID) == "" && res.MessageID != 0 {
		res.EphemeralMessageID = FlexibleString(fmt.Sprintf("%d", res.MessageID))
	}
	return &res, nil
}

// EditEphemeralMessageText edits the text of an ephemeral message.
func (c *BotAPIClient) EditEphemeralMessageText(ctx context.Context, chatID interface{}, ephemeralMessageID string, text string, parseMode ...string) error {
	mode := "HTML"
	if len(parseMode) > 0 {
		mode = parseMode[0]
	}
	payload := map[string]interface{}{
		"chat_id":              chatID,
		"ephemeral_message_id": ephemeralMessageID,
		"text":                 text,
	}
	if mode != "" {
		payload["parse_mode"] = mode
	}
	_, err := c.Request(ctx, "editEphemeralMessageText", payload)
	return handleEditError(err)
}

// DeleteEphemeralMessage deletes an ephemeral message.
func (c *BotAPIClient) DeleteEphemeralMessage(ctx context.Context, chatID interface{}, ephemeralMessageID string, receiverUserID ...int64) error {
	if ephemeralMessageID == "" {
		return nil
	}
	var epID interface{} = ephemeralMessageID
	if num, err := strconv.ParseInt(ephemeralMessageID, 10, 64); err == nil {
		epID = num
	}
	payload := map[string]interface{}{
		"chat_id":              chatID,
		"ephemeral_message_id": epID,
	}
	if len(receiverUserID) > 0 && receiverUserID[0] != 0 {
		payload["receiver_user_id"] = receiverUserID[0]
		payload["user_id"] = receiverUserID[0]
	}
	_, err := c.Request(ctx, "deleteEphemeralMessage", payload)
	if err != nil {
		if num, ok := epID.(int64); ok && num > 0 {
			delPayload := map[string]interface{}{
				"chat_id":    chatID,
				"message_id": num,
			}
			if len(receiverUserID) > 0 && receiverUserID[0] != 0 {
				delPayload["receiver_user_id"] = receiverUserID[0]
				delPayload["user_id"] = receiverUserID[0]
			}
			_, errFallback := c.Request(ctx, "deleteMessage", delPayload)
			if errFallback == nil {
				return nil
			}
		}
	}
	return err
}


// DeleteMessages deletes multiple messages simultaneously (Telegram Bot API 7.0+)
func (c *BotAPIClient) DeleteMessages(ctx context.Context, chatID interface{}, messageIDs []int) error {
	if len(messageIDs) == 0 {
		return nil
	}
	payload := map[string]interface{}{
		"chat_id":     chatID,
		"message_ids": messageIDs,
	}
	_, err := c.Request(ctx, "deleteMessages", payload)
	if err != nil {
		var cID int64
		switch v := chatID.(type) {
		case int64:
			cID = v
		case int:
			cID = int64(v)
		case float64:
			cID = int64(v)
		}
		if cID != 0 {
			for _, mID := range messageIDs {
				_ = c.DeleteMessage(ctx, cID, mID)
			}
		}
	}
	return nil
}

// BotGift represents a Telegram Star Gift (Bot API 8.0+)
type BotGift struct {
	ID               string          `json:"id"`
	Sticker          json.RawMessage `json:"sticker"`
	StarCount        int             `json:"star_count"`
	TotalCount       int             `json:"total_count,omitempty"`
	RemainingCount   int             `json:"remaining_count,omitempty"`
	UpgradeStarCount int             `json:"upgrade_star_count,omitempty"`
}

// BotGiftsResponse is the response from getAvailableGifts
type BotGiftsResponse struct {
	Gifts []BotGift `json:"gifts"`
}

// SendGiftRequest contains parameters for sendGift (Bot API 8.0+)
type SendGiftRequest struct {
	UserID        int64  `json:"user_id,omitempty"`
	ChatID        int64  `json:"chat_id,omitempty"`
	GiftID        string `json:"gift_id"`
	PayForUpgrade bool   `json:"pay_for_upgrade,omitempty"`
	Text          string `json:"text,omitempty"`
	TextParseMode string `json:"text_parse_mode,omitempty"`
}

// GetAvailableGifts returns available star gifts directly from Telegram Bot API (8.0+)
func (c *BotAPIClient) GetAvailableGifts(ctx context.Context) (*BotGiftsResponse, error) {
	resp, err := c.Request(ctx, "getAvailableGifts", nil)
	if err != nil {
		return nil, err
	}
	var res BotGiftsResponse
	if err := json.Unmarshal(resp, &res); err != nil {
		return nil, err
	}
	return &res, nil
}

// SendGift sends a gift to a user or chat (Bot API 8.0+)
func (c *BotAPIClient) SendGift(ctx context.Context, req SendGiftRequest) (bool, error) {
	resp, err := c.Request(ctx, "sendGift", req)
	if err != nil {
		return false, err
	}
	var ok bool
	if err := json.Unmarshal(resp, &ok); err != nil {
		return false, err
	}
	return ok, nil
}

// InlineQueryResultArticle represents an article inline query result
type InlineQueryResultArticle struct {
	Type                string                 `json:"type"` // "article"
	ID                  string                 `json:"id"`
	Title               string                 `json:"title"`
	InputMessageContent map[string]interface{} `json:"input_message_content"`
	ReplyMarkup         map[string]interface{} `json:"reply_markup,omitempty"`
	Description         string                 `json:"description,omitempty"`
	ThumbURL            string                 `json:"thumb_url,omitempty"`
}

// WebAppInfo describes a Telegram Mini App URL.
type WebAppInfo struct {
	URL string `json:"url"`
}

// InlineQueryResultsButton represents a button shown over inline query results (Bot API 6.7+).
type InlineQueryResultsButton struct {
	Text           string      `json:"text"`
	WebApp         *WebAppInfo `json:"web_app,omitempty"`
	StartParameter string      `json:"start_parameter,omitempty"`
}

var telegramHTMLTagRe = regexp.MustCompile(`</?(?:b|strong|i|em|u|ins|s|strike|del|code|pre|a|blockquote|tg-emoji|tg-spoiler|span)(?:\s+[^>]*)?>`)

// StripHTMLTags removes Telegram HTML tags and unescapes HTML entities for clean plain-text fallback.
func StripHTMLTags(s string) string {
	cleaned := telegramHTMLTagRe.ReplaceAllString(s, "")
	return html.UnescapeString(cleaned)
}

// AnswerInlineQuery sends answers to an inline query
func (c *BotAPIClient) AnswerInlineQuery(ctx context.Context, inlineQueryID string, results []interface{}, cacheTime int, isPersonal bool) error {
	payload := map[string]interface{}{
		"inline_query_id": inlineQueryID,
		"results":         results,
		"cache_time":      cacheTime,
		"is_personal":     isPersonal,
	}
	_, err := c.Request(ctx, "answerInlineQuery", payload)
	return err
}

// AnswerInlineQueryWithButton sends answers to an inline query with a button (e.g. deep link to bot PM).
func (c *BotAPIClient) AnswerInlineQueryWithButton(ctx context.Context, inlineQueryID string, results []interface{}, cacheTime int, isPersonal bool, button *InlineQueryResultsButton) error {
	payload := map[string]interface{}{
		"inline_query_id": inlineQueryID,
		"results":         results,
		"cache_time":      cacheTime,
		"is_personal":     isPersonal,
	}
	if button != nil {
		payload["button"] = button
	}
	_, err := c.Request(ctx, "answerInlineQuery", payload)
	return err
}

// CustomEmojiSticker represents custom emoji sticker information from getCustomEmojiStickers
type CustomEmojiSticker struct {
	FileID          string `json:"file_id"`
	FileUniqueID    string `json:"file_unique_id"`
	CustomEmojiID   string `json:"custom_emoji_id"`
	Type            string `json:"type"`
	Width           int    `json:"width"`
	Height          int    `json:"height"`
	IsAnimated      bool   `json:"is_animated"`
	IsVideo         bool   `json:"is_video"`
	Emoji           string `json:"emoji"`
	SetName         string `json:"set_name"`
}

// GetCustomEmojiStickers fetches information about custom emoji stickers by their identifiers (Bot API 6.2+)
func (c *BotAPIClient) GetCustomEmojiStickers(ctx context.Context, customEmojiIDs []string) ([]CustomEmojiSticker, error) {
	if len(customEmojiIDs) == 0 {
		return nil, nil
	}
	payload := map[string]interface{}{
		"custom_emoji_ids": customEmojiIDs,
	}
	resp, err := c.Request(ctx, "getCustomEmojiStickers", payload)
	if err != nil {
		return nil, err
	}
	var stickers []CustomEmojiSticker
	if err := json.Unmarshal(resp, &stickers); err != nil {
		return nil, fmt.Errorf("failed to parse custom emoji stickers: %w", err)
	}
	return stickers, nil
}

// SendChatAction sends a chat action indicator (e.g. "typing", "upload_photo").
func (c *BotAPIClient) SendChatAction(ctx context.Context, chatID int64, action string, threadID *int) error {
	payload := map[string]interface{}{
		"chat_id": chatID,
		"action":  action,
	}
	if threadID != nil && *threadID != 0 {
		payload["message_thread_id"] = *threadID
	}
	_, err := c.Request(ctx, "sendChatAction", payload)
	return err
}
