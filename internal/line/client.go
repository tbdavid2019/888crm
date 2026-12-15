// Package line is a minimal LINE Messaging API client (888crm
// milestone 5), modelled on internal/messenger / internal/telegram.
// It covers only what the LINE OA inbox channel needs: reply/push
// sends (<=5 message objects per call), user profile, bot info
// (credential validation), message content download, webhook endpoint
// registration/verification, the loading animation, and quota
// reconciliation reads.
//
// Reply tokens are single-use and valid ~1 minute; reply sends are
// free, push sends count against the OA's monthly quota. The channel
// layer owns the claim/fallback policy; this client is transport only.
package line

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/zerodha/logf"
)

const (
	defaultAPIURL     = "https://api.line.me"
	defaultDataAPIURL = "https://api-data.line.me"
	defaultTimeout    = 30 * time.Second
	// Covers downloading inbound media (video/file can be large).
	mediaTimeout = 5 * time.Minute

	// MaxTextLength is LINE's per-text-message cap (characters).
	MaxTextLength = 5000
	// MaxObjectsPerCall is LINE's cap on message objects in one
	// reply/push call. Push quota is counted per recipient per call
	// object set as documented by LINE; coalescing into one call is
	// what keeps an AI turn to at most one push.
	MaxObjectsPerCall = 5
	// MaxAltTextLength is the Flex Message altText cap.
	MaxAltTextLength = 400
	// MaxPostbackDataLength is the postback action data cap.
	MaxPostbackDataLength = 300
	// ReplyTokenTTL is the documented reply-token validity window.
	// Callers claim with a safety margin inside it.
	ReplyTokenTTL = time.Minute
)

// Account is one OA channel's credentials. ChannelSecret and
// ChannelAccessToken arrive decrypted from the inbox config.
type Account struct {
	ChannelSecret      string
	ChannelAccessToken string
}

// APIError is a LINE Messaging API error response
// ({"message":"...","details":[...]}).
type APIError struct {
	StatusCode int
	Message    string
	Details    []struct {
		Message  string `json:"message"`
		Property string `json:"property"`
	}
}

func (e *APIError) Error() string {
	if e.Message != "" {
		return fmt.Sprintf("line api status %d: %s", e.StatusCode, e.Message)
	}
	return fmt.Sprintf("line api returned status %d", e.StatusCode)
}

// IsAuthError reports whether the channel access token was rejected
// (401), for the inbox token-invalid indicator.
func (e *APIError) IsAuthError() bool { return e.StatusCode == http.StatusUnauthorized }

// IsInvalidReplyToken reports the 400 LINE returns for an expired or
// already-used reply token. The channel falls back to push on this:
// the token was claimed locally but LINE considers it dead (clock
// skew, redelivery race, token already spent by another system).
func (e *APIError) IsInvalidReplyToken() bool {
	return e.StatusCode == http.StatusBadRequest &&
		strings.Contains(strings.ToLower(e.Message), "reply token")
}

type Client struct {
	httpClient      *http.Client
	mediaHTTPClient *http.Client
	lo              *logf.Logger
	baseURL         string
	dataBaseURL     string
}

func New(lo *logf.Logger) *Client {
	return &Client{
		httpClient:      &http.Client{Timeout: defaultTimeout},
		mediaHTTPClient: &http.Client{Timeout: mediaTimeout},
		lo:              lo,
		baseURL:         defaultAPIURL,
		dataBaseURL:     defaultDataAPIURL,
	}
}

// SetBaseURLs overrides the API hosts (tests).
func (c *Client) SetBaseURLs(apiURL, dataURL string) {
	c.baseURL = strings.TrimRight(apiURL, "/")
	c.dataBaseURL = strings.TrimRight(dataURL, "/")
}

// BotInfo is the subset of GET /v2/bot/info used for credential
// validation and stamping the OA display name into the inbox config.
type BotInfo struct {
	UserID         string `json:"userId"`
	BasicID        string `json:"basicId"`
	DisplayName    string `json:"displayName"`
	PictureURL     string `json:"pictureUrl"`
	ChatMode       string `json:"chatMode"`
	MarkAsReadMode string `json:"markAsReadMode"`
}

// ValidateCredentials checks the channel access token can read the
// bot info. A wrong/expired token fails here at inbox save time
// instead of on the first customer reply.
func (c *Client) ValidateCredentials(ctx context.Context, acc Account) (BotInfo, error) {
	body, err := c.doRequest(ctx, http.MethodGet, c.baseURL+"/v2/bot/info", nil, acc.ChannelAccessToken, "")
	if err != nil {
		return BotInfo{}, err
	}
	var info BotInfo
	if err := json.Unmarshal(body, &info); err != nil {
		return BotInfo{}, fmt.Errorf("decoding bot info response: %w", err)
	}
	if info.UserID == "" {
		return BotInfo{}, fmt.Errorf("bot info response has no userId")
	}
	return info, nil
}

// SentMessage is one entry of the sentMessages array LINE returns.
type SentMessage struct {
	ID         string `json:"id"`
	QuoteToken string `json:"quoteToken"`
}

type sendResponse struct {
	SentMessages []SentMessage `json:"sentMessages"`
}

// Reply sends message objects with a reply token (free, single-use).
// objects are raw LINE message objects (text/flex/image/...), at most
// MaxObjectsPerCall. Returns the sent message IDs.
func (c *Client) Reply(ctx context.Context, acc Account, replyToken string, objects []json.RawMessage) ([]string, error) {
	if replyToken == "" {
		return nil, fmt.Errorf("line reply token is required")
	}
	payload := map[string]any{
		"replyToken": replyToken,
		"messages":   objects,
	}
	return c.send(ctx, acc, "/v2/bot/message/reply", payload, "")
}

// Push sends message objects to a userId (counts against quota).
// retryKey makes the call idempotent on LINE's side: a retry with the
// same key after a timeout does not double-send or double-charge.
func (c *Client) Push(ctx context.Context, acc Account, userID string, objects []json.RawMessage, retryKey string) ([]string, error) {
	if userID == "" {
		return nil, fmt.Errorf("line push recipient userId is required")
	}
	payload := map[string]any{
		"to":       userID,
		"messages": objects,
	}
	return c.send(ctx, acc, "/v2/bot/message/push", payload, retryKey)
}

func (c *Client) send(ctx context.Context, acc Account, path string, payload map[string]any, retryKey string) ([]string, error) {
	objects, _ := payload["messages"].([]json.RawMessage)
	if len(objects) == 0 {
		return nil, fmt.Errorf("line send has no message objects")
	}
	if len(objects) > MaxObjectsPerCall {
		return nil, fmt.Errorf("line send has %d message objects, max %d per call", len(objects), MaxObjectsPerCall)
	}
	body, err := c.doRequest(ctx, http.MethodPost, c.baseURL+path, payload, acc.ChannelAccessToken, retryKey)
	if err != nil {
		return nil, err
	}
	var resp sendResponse
	if err := json.Unmarshal(body, &resp); err != nil {
		// LINE accepted the send (2xx) but the body is unexpected;
		// treat as sent with no IDs rather than retrying into a
		// duplicate (push) or a dead token (reply).
		if c.lo != nil {
			c.lo.Warn("line send accepted but response undecodable", "error", err)
		}
		return nil, nil
	}
	ids := make([]string, 0, len(resp.SentMessages))
	for _, m := range resp.SentMessages {
		if m.ID != "" {
			ids = append(ids, m.ID)
		}
	}
	return ids, nil
}

// NewRetryKey returns a random X-Line-Retry-Key (UUID-shaped hex).
func NewRetryKey() string {
	b := make([]byte, 16)
	if _, err := rand.Read(b); err != nil {
		return fmt.Sprintf("%d", time.Now().UnixNano())
	}
	return hex.EncodeToString(b)
}

// UserProfile is GET /v2/bot/profile/{userId}. Only available for
// users who have added the OA as a friend (or interacted in a way
// LINE exposes); callers degrade to a nameless contact on error.
type UserProfile struct {
	DisplayName   string `json:"displayName"`
	UserID        string `json:"userId"`
	PictureURL    string `json:"pictureUrl"`
	StatusMessage string `json:"statusMessage"`
	Language      string `json:"language"`
}

// GetProfile fetches the display name / picture for a userId.
func (c *Client) GetProfile(ctx context.Context, acc Account, userID string) (UserProfile, error) {
	endpoint := fmt.Sprintf("%s/v2/bot/profile/%s", c.baseURL, url.PathEscape(userID))
	body, err := c.doRequest(ctx, http.MethodGet, endpoint, nil, acc.ChannelAccessToken, "")
	if err != nil {
		return UserProfile{}, err
	}
	var profile UserProfile
	if err := json.Unmarshal(body, &profile); err != nil {
		return UserProfile{}, fmt.Errorf("decoding profile response: %w", err)
	}
	return profile, nil
}

// ErrContentTooLarge is permanent; a retry cannot help.
var ErrContentTooLarge = errors.New("line message content exceeds the size limit")

// DownloadContent fetches inbound media via the message content API
// (api-data.line.me). LINE retains content only for a limited time,
// so ingest downloads promptly. maxBytes caps the read.
func (c *Client) DownloadContent(ctx context.Context, acc Account, messageID string, maxBytes int64) (body []byte, contentType string, err error) {
	endpoint := fmt.Sprintf("%s/v2/bot/message/%s/content", c.dataBaseURL, url.PathEscape(messageID))
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return nil, "", fmt.Errorf("building request: %w", err)
	}
	req.Header.Set("Authorization", "Bearer "+acc.ChannelAccessToken)
	resp, err := c.mediaHTTPClient.Do(req)
	if err != nil {
		return nil, "", fmt.Errorf("calling line api: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		respBody, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
		return nil, "", parseAPIError(resp.StatusCode, respBody)
	}
	limit := maxBytes
	if limit <= 0 {
		limit = 100 * 1024 * 1024
	}
	body, err = io.ReadAll(io.LimitReader(resp.Body, limit+1))
	if err != nil {
		return nil, "", fmt.Errorf("reading line content: %w", err)
	}
	if int64(len(body)) > limit {
		return nil, "", ErrContentTooLarge
	}
	return body, resp.Header.Get("Content-Type"), nil
}

// WebhookEndpoint is GET /v2/bot/channel/webhook/endpoint.
type WebhookEndpoint struct {
	Endpoint string `json:"endpoint"`
	Active   bool   `json:"active"`
}

// GetWebhookEndpoint reads the channel's current webhook URL. One OA
// binds exactly one webhook URL; the inbox save flow warns when the
// existing endpoint points somewhere else (another system would stop
// receiving events if we overwrite it).
func (c *Client) GetWebhookEndpoint(ctx context.Context, acc Account) (WebhookEndpoint, error) {
	body, err := c.doRequest(ctx, http.MethodGet, c.baseURL+"/v2/bot/channel/webhook/endpoint", nil, acc.ChannelAccessToken, "")
	if err != nil {
		return WebhookEndpoint{}, err
	}
	var ep WebhookEndpoint
	if err := json.Unmarshal(body, &ep); err != nil {
		return WebhookEndpoint{}, fmt.Errorf("decoding webhook endpoint response: %w", err)
	}
	return ep, nil
}

// SetWebhookEndpoint points the channel webhook at endpoint. This
// replaces any existing endpoint on the OA.
func (c *Client) SetWebhookEndpoint(ctx context.Context, acc Account, endpoint string) error {
	payload := map[string]any{"endpoint": endpoint}
	_, err := c.doRequest(ctx, http.MethodPut, c.baseURL+"/v2/bot/channel/webhook/endpoint", payload, acc.ChannelAccessToken, "")
	return err
}

// TestWebhook asks LINE to send a test webhook event to the endpoint
// (POST /v2/bot/channel/webhook/test). success=false with a reason
// means LINE could not reach/verify the URL.
func (c *Client) TestWebhook(ctx context.Context, acc Account, endpoint string) (bool, string, error) {
	payload := map[string]any{"endpoint": endpoint}
	body, err := c.doRequest(ctx, http.MethodPost, c.baseURL+"/v2/bot/channel/webhook/test", payload, acc.ChannelAccessToken, "")
	if err != nil {
		return false, "", err
	}
	var resp struct {
		Success bool   `json:"success"`
		Reason  string `json:"reason"`
		Detail  string `json:"detail"`
	}
	if err := json.Unmarshal(body, &resp); err != nil {
		return false, "", fmt.Errorf("decoding webhook test response: %w", err)
	}
	reason := resp.Reason
	if resp.Detail != "" {
		reason = strings.TrimSpace(reason + " " + resp.Detail)
	}
	return resp.Success, reason, nil
}

// StartLoadingAnimation shows the "…" loading animation in the 1-to-1
// chat (POST /v2/bot/chat/loading/start). loadingSeconds must be a
// multiple of 5 between 5 and 60; the animation stops when a message
// is sent. Best-effort for callers (AI persona runs).
func (c *Client) StartLoadingAnimation(ctx context.Context, acc Account, userID string, loadingSeconds int) error {
	if loadingSeconds < 5 {
		loadingSeconds = 5
	}
	if loadingSeconds > 60 {
		loadingSeconds = 60
	}
	loadingSeconds = (loadingSeconds / 5) * 5
	payload := map[string]any{
		"chatId":         userID,
		"loadingSeconds": loadingSeconds,
	}
	_, err := c.doRequest(ctx, http.MethodPost, c.baseURL+"/v2/bot/chat/loading/start", payload, acc.ChannelAccessToken, "")
	return err
}

// Quota is GET /v2/bot/message/quota (monthly push target limit;
// type "none" = unlimited) plus consumption so far this month.
type Quota struct {
	Type       string `json:"type"` // limited | none
	Value      int64  `json:"value"`
	TotalUsage int64  `json:"totalUsage"`
}

// GetQuota reads the monthly push quota and consumption for
// reconciliation against locally recorded push counts.
func (c *Client) GetQuota(ctx context.Context, acc Account) (Quota, error) {
	body, err := c.doRequest(ctx, http.MethodGet, c.baseURL+"/v2/bot/message/quota", nil, acc.ChannelAccessToken, "")
	if err != nil {
		return Quota{}, err
	}
	var quota Quota
	if err := json.Unmarshal(body, &quota); err != nil {
		return Quota{}, fmt.Errorf("decoding quota response: %w", err)
	}
	body, err = c.doRequest(ctx, http.MethodGet, c.baseURL+"/v2/bot/message/quota/consumption", nil, acc.ChannelAccessToken, "")
	if err != nil {
		return quota, err
	}
	var consumption struct {
		TotalUsage int64 `json:"totalUsage"`
	}
	if err := json.Unmarshal(body, &consumption); err != nil {
		return quota, fmt.Errorf("decoding quota consumption response: %w", err)
	}
	quota.TotalUsage = consumption.TotalUsage
	return quota, nil
}

func (c *Client) doRequest(ctx context.Context, method, endpoint string, body any, token, retryKey string) ([]byte, error) {
	var reader io.Reader
	if body != nil {
		raw, err := json.Marshal(body)
		if err != nil {
			return nil, fmt.Errorf("encoding request body: %w", err)
		}
		reader = bytes.NewReader(raw)
	}
	req, err := http.NewRequestWithContext(ctx, method, endpoint, reader)
	if err != nil {
		return nil, fmt.Errorf("building request: %w", err)
	}
	req.Header.Set("Authorization", "Bearer "+token)
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if retryKey != "" {
		req.Header.Set("X-Line-Retry-Key", retryKey)
	}
	resp, err := c.httpClient.Do(req)
	if err != nil {
		return nil, fmt.Errorf("calling line api: %w", err)
	}
	defer resp.Body.Close()
	respBody, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil, fmt.Errorf("reading line response: %w", err)
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return respBody, parseAPIError(resp.StatusCode, respBody)
	}
	return respBody, nil
}

func parseAPIError(statusCode int, respBody []byte) error {
	var apiErr APIError
	apiErr.StatusCode = statusCode
	if err := json.Unmarshal(respBody, &apiErr); err != nil || apiErr.Message == "" {
		apiErr.Message = fmt.Sprintf("line api returned status %d: %s", statusCode, string(respBody))
	}
	return &apiErr
}

// SourceID is the dedupe namespace for LINE events:
// line:{inbox}:{userId}:{webhookEventId}.
func SourceID(inboxID int, userID, eventID string) string {
	return fmt.Sprintf("line:%d:%s:%s", inboxID, userID, eventID)
}
