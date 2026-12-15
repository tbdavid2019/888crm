// Package messenger is a minimal Meta Graph API client for the Facebook
// Messenger Platform (888crm milestone 4), modelled on internal/whatsapp:
// same Graph host, Bearer auth, Meta error envelope. It covers only what
// the messenger inbox channel needs: send (text/attachment/template),
// attachment upload, user profile, page/app webhook subscription and
// sender actions.
package messenger

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime/multipart"
	"net/http"
	"net/textproto"
	"net/url"
	"strings"
	"time"

	"github.com/zerodha/logf"
)

const (
	defaultGraphURL = "https://graph.facebook.com"
	defaultTimeout  = 30 * time.Second
	// Covers uploading an attachment up to Messenger's 25 MB cap.
	mediaTimeout = 5 * time.Minute

	// DefaultAPIVersion matches the WhatsApp channel's Graph version.
	DefaultAPIVersion = "v26.0"

	// MaxTextLength is Messenger's per-message text cap (characters).
	MaxTextLength = 2000
	// MaxAttachmentBytes is Messenger's attachment size cap (25 MB).
	MaxAttachmentBytes = 25 * 1024 * 1024
)

// Messaging types and the one message tag 888crm may use. HUMAN_AGENT is
// a separately reviewed feature; callers must not assume it is approved
// (see the human_agent_tag_enabled inbox setting).
const (
	MessagingTypeResponse   = "RESPONSE"
	MessagingTypeMessageTag = "MESSAGE_TAG"
	TagHumanAgent           = "HUMAN_AGENT"
)

// WebhookFields are the Page webhook fields 888crm subscribes to.
var WebhookFields = []string{
	"messages",
	"messaging_postbacks",
	"messaging_optins",
	"message_deliveries",
	"message_reads",
	"messaging_referrals",
}

var metaHostSuffixes = []string{"facebook.com", "fbcdn.net", "fbsbx.com"}

// Account is one Page's Messenger credentials. PageAccessToken and
// AppSecret arrive decrypted from the inbox config.
type Account struct {
	PageID          string
	AppID           string
	PageAccessToken string
	AppSecret       string
	APIVersion      string
}

func (a Account) Version() string {
	if a.APIVersion == "" {
		return DefaultAPIVersion
	}
	return a.APIVersion
}

// APIError is a Meta Graph API error response.
type APIError struct {
	StatusCode int
	Message    string
	Type       string
	Code       int
	Subcode    int
	UserMsg    string
	FBTraceID  string
}

func (e *APIError) Error() string {
	if e.UserMsg != "" {
		return e.UserMsg
	}
	if e.Message != "" {
		return e.Message
	}
	return fmt.Sprintf("meta api returned status %d", e.StatusCode)
}

// IsAuthError reports whether the Page token was rejected (expired /
// revoked / wrong app), for the inbox token-invalid indicator.
func (e *APIError) IsAuthError() bool {
	return e.StatusCode == http.StatusUnauthorized || e.Code == 190
}

type metaErrorEnvelope struct {
	Error struct {
		Message      string `json:"message"`
		Type         string `json:"type"`
		Code         int    `json:"code"`
		ErrorSubcode int    `json:"error_subcode"`
		ErrorUserMsg string `json:"error_user_msg"`
		FBTraceID    string `json:"fbtrace_id"`
	} `json:"error"`
}

type Client struct {
	httpClient      *http.Client
	mediaHTTPClient *http.Client
	lo              *logf.Logger
	baseURL         string
}

func New(lo *logf.Logger) *Client {
	return &Client{
		httpClient:      &http.Client{Timeout: defaultTimeout},
		mediaHTTPClient: &http.Client{Timeout: mediaTimeout},
		lo:              lo,
		baseURL:         defaultGraphURL,
	}
}

// SetBaseURL overrides the Graph host (tests).
func (c *Client) SetBaseURL(u string) { c.baseURL = strings.TrimRight(u, "/") }

// PageInfo is the subset of the Page node used for credential validation.
type PageInfo struct {
	ID   string `json:"id"`
	Name string `json:"name"`
}

// ValidateCredentials checks the Page token can read the configured Page
// and that the token belongs to that Page (a token for another Page of
// the same app would otherwise silently send as the wrong Page).
func (c *Client) ValidateCredentials(ctx context.Context, acc Account) (PageInfo, error) {
	endpoint := fmt.Sprintf("%s/%s/%s?fields=id,name", c.baseURL, acc.Version(), url.PathEscape(acc.PageID))
	body, err := c.doRequest(ctx, http.MethodGet, endpoint, nil, acc.PageAccessToken)
	if err != nil {
		return PageInfo{}, err
	}
	var page PageInfo
	if err := json.Unmarshal(body, &page); err != nil {
		return PageInfo{}, fmt.Errorf("decoding page response: %w", err)
	}
	if page.ID != acc.PageID {
		return PageInfo{}, fmt.Errorf("page access token belongs to page %s, not the configured page %s", page.ID, acc.PageID)
	}
	return page, nil
}

// SendRequest is one Send API call. Exactly one of Text / Attachment is
// set. MessagingType/Tag carry the 24-hour-window decision made by the
// prepare layer and re-checked at send time by the channel.
type SendRequest struct {
	PSID          string
	MessagingType string
	Tag           string
	Text          string
	// Attachment is a Messenger attachment object:
	// {"type":"image","payload":{"attachment_id":"..."}} or a template
	// {"type":"template","payload":{...generic template...}}.
	Attachment json.RawMessage
}

type sendResponse struct {
	RecipientID string `json:"recipient_id"`
	MessageID   string `json:"message_id"`
}

// Send delivers one message and returns Meta's message ID (mid).
func (c *Client) Send(ctx context.Context, acc Account, req SendRequest) (string, error) {
	message := map[string]any{}
	switch {
	case req.Attachment != nil:
		message["attachment"] = req.Attachment
	case req.Text != "":
		message["text"] = req.Text
	default:
		return "", fmt.Errorf("messenger send has neither text nor attachment")
	}
	payload := map[string]any{
		"recipient":      map[string]string{"id": req.PSID},
		"messaging_type": req.MessagingType,
		"message":        message,
	}
	if req.Tag != "" {
		payload["tag"] = req.Tag
	}
	endpoint := fmt.Sprintf("%s/%s/%s/messages", c.baseURL, acc.Version(), url.PathEscape(acc.PageID))
	body, err := c.doRequest(ctx, http.MethodPost, endpoint, payload, acc.PageAccessToken)
	if err != nil {
		return "", err
	}
	var resp sendResponse
	if err := json.Unmarshal(body, &resp); err != nil {
		return "", fmt.Errorf("decoding send response: %w", err)
	}
	if resp.MessageID == "" {
		return "", fmt.Errorf("no message_id in send response")
	}
	return resp.MessageID, nil
}

// UploadAttachment uploads a reusable attachment and returns its
// attachment_id, which Send then references. attachType is one of
// image/video/audio/file.
func (c *Client) UploadAttachment(ctx context.Context, acc Account, attachType, filename, contentType string, content []byte) (string, error) {
	var buf bytes.Buffer
	w := multipart.NewWriter(&buf)
	msgJSON, _ := json.Marshal(map[string]any{
		"attachment": map[string]any{
			"type":    attachType,
			"payload": map[string]any{"is_reusable": true},
		},
	})
	if err := w.WriteField("message", string(msgJSON)); err != nil {
		return "", err
	}
	header := textproto.MIMEHeader{}
	header.Set("Content-Disposition", fmt.Sprintf(`form-data; name="filedata"; filename=%q`, filename))
	if contentType != "" {
		header.Set("Content-Type", contentType)
	}
	part, err := w.CreatePart(header)
	if err != nil {
		return "", err
	}
	if _, err := part.Write(content); err != nil {
		return "", err
	}
	if err := w.Close(); err != nil {
		return "", err
	}

	endpoint := fmt.Sprintf("%s/%s/%s/message_attachments", c.baseURL, acc.Version(), url.PathEscape(acc.PageID))
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, &buf)
	if err != nil {
		return "", fmt.Errorf("building request: %w", err)
	}
	req.Header.Set("Authorization", "Bearer "+acc.PageAccessToken)
	req.Header.Set("Content-Type", w.FormDataContentType())
	resp, err := c.mediaHTTPClient.Do(req)
	if err != nil {
		return "", fmt.Errorf("calling meta api: %w", err)
	}
	defer resp.Body.Close()
	respBody, err := io.ReadAll(resp.Body)
	if err != nil {
		return "", fmt.Errorf("reading meta response: %w", err)
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return "", parseMetaError(resp.StatusCode, respBody)
	}
	var out struct {
		AttachmentID string `json:"attachment_id"`
	}
	if err := json.Unmarshal(respBody, &out); err != nil || out.AttachmentID == "" {
		return "", fmt.Errorf("no attachment_id in upload response")
	}
	return out.AttachmentID, nil
}

// UserProfile is the Messenger user profile. Reading it needs the
// pages_messaging permission and, for people who are not app-role users,
// advanced access; callers must degrade to a nameless contact on error.
type UserProfile struct {
	FirstName  string `json:"first_name"`
	LastName   string `json:"last_name"`
	ProfilePic string `json:"profile_pic"`
}

// GetUserProfile fetches name/profile picture for a PSID.
func (c *Client) GetUserProfile(ctx context.Context, acc Account, psid string) (UserProfile, error) {
	endpoint := fmt.Sprintf("%s/%s/%s?fields=first_name,last_name,profile_pic",
		c.baseURL, acc.Version(), url.PathEscape(psid))
	body, err := c.doRequest(ctx, http.MethodGet, endpoint, nil, acc.PageAccessToken)
	if err != nil {
		return UserProfile{}, err
	}
	var profile UserProfile
	if err := json.Unmarshal(body, &profile); err != nil {
		return UserProfile{}, fmt.Errorf("decoding profile response: %w", err)
	}
	return profile, nil
}

// SendSenderAction sends typing_on / typing_off / mark_seen. Sender
// actions are only valid inside the 24-hour window; failures are
// best-effort for callers.
func (c *Client) SendSenderAction(ctx context.Context, acc Account, psid, action string) error {
	payload := map[string]any{
		"recipient":     map[string]string{"id": psid},
		"sender_action": action,
	}
	endpoint := fmt.Sprintf("%s/%s/%s/messages", c.baseURL, acc.Version(), url.PathEscape(acc.PageID))
	_, err := c.doRequest(ctx, http.MethodPost, endpoint, payload, acc.PageAccessToken)
	return err
}

// SubscribePage subscribes the app to the Page's webhook fields using the
// Page token. The callback URL itself is an app-level setting (see
// SubscribeAppWebhook / docs/messenger-app-review.md).
func (c *Client) SubscribePage(ctx context.Context, acc Account) error {
	endpoint := fmt.Sprintf("%s/%s/%s/subscribed_apps?subscribed_fields=%s",
		c.baseURL, acc.Version(), url.PathEscape(acc.PageID),
		url.QueryEscape(strings.Join(WebhookFields, ",")))
	_, err := c.doRequest(ctx, http.MethodPost, endpoint, nil, acc.PageAccessToken)
	return err
}

// UnsubscribePage removes the app's subscription to the Page.
func (c *Client) UnsubscribePage(ctx context.Context, acc Account) error {
	endpoint := fmt.Sprintf("%s/%s/%s/subscribed_apps",
		c.baseURL, acc.Version(), url.PathEscape(acc.PageID))
	_, err := c.doRequest(ctx, http.MethodDelete, endpoint, nil, acc.PageAccessToken)
	return err
}

// SubscribeAppWebhook points the app's Page-object webhook at callbackURL
// using an app access token (app_id|app_secret). Meta verifies the URL
// with the GET hub.challenge handshake, so it must be publicly reachable
// before this is called. This replaces any existing Page-object callback
// on the app; the manual Meta dashboard setup stays as fallback.
func (c *Client) SubscribeAppWebhook(ctx context.Context, acc Account, callbackURL, verifyToken string) error {
	if acc.AppID == "" || acc.AppSecret == "" {
		return fmt.Errorf("app_id and app_secret are required to register the webhook callback")
	}
	form := url.Values{
		"object":       {"page"},
		"callback_url": {callbackURL},
		"verify_token": {verifyToken},
		"fields":       {strings.Join(WebhookFields, ",")},
	}
	endpoint := fmt.Sprintf("%s/%s/%s/subscriptions", c.baseURL, acc.Version(), url.PathEscape(acc.AppID))
	_, err := c.doFormRequest(ctx, http.MethodPost, endpoint, form, acc.AppID+"|"+acc.AppSecret)
	return err
}

// ErrAttachmentTooLarge is permanent; a retry cannot help.
var ErrAttachmentTooLarge = errors.New("messenger attachment exceeds the size limit")

// DownloadAttachment fetches an inbound attachment URL from a webhook.
// The URL comes from Meta's payload, so the host is allowlisted before
// any request is made (no credentials are attached either way).
func (c *Client) DownloadAttachment(ctx context.Context, rawURL string, maxBytes int64) (body []byte, contentType string, err error) {
	if err := checkMetaHost(rawURL); err != nil {
		return nil, "", err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, rawURL, nil)
	if err != nil {
		return nil, "", fmt.Errorf("building request: %w", err)
	}
	resp, err := c.mediaHTTPClient.Do(req)
	if err != nil {
		return nil, "", fmt.Errorf("downloading messenger attachment: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, "", fmt.Errorf("downloading messenger attachment: status %d", resp.StatusCode)
	}
	limit := maxBytes
	if limit <= 0 || limit > MaxAttachmentBytes {
		limit = MaxAttachmentBytes
	}
	body, err = io.ReadAll(io.LimitReader(resp.Body, limit+1))
	if err != nil {
		return nil, "", fmt.Errorf("reading messenger attachment: %w", err)
	}
	if int64(len(body)) > limit {
		return nil, "", ErrAttachmentTooLarge
	}
	return body, resp.Header.Get("Content-Type"), nil
}

func checkMetaHost(raw string) error {
	u, err := url.Parse(raw)
	if err != nil || u.Host == "" {
		return fmt.Errorf("refusing to fetch malformed url %q", raw)
	}
	if u.Scheme != "https" {
		return fmt.Errorf("refusing to fetch non-https url %q", raw)
	}
	host := strings.ToLower(u.Hostname())
	for _, suffix := range metaHostSuffixes {
		if host == suffix || strings.HasSuffix(host, "."+suffix) {
			return nil
		}
	}
	return fmt.Errorf("refusing to fetch unexpected host %q", host)
}

func (c *Client) doRequest(ctx context.Context, method, endpoint string, body any, token string) ([]byte, error) {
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
	return c.do(req)
}

func (c *Client) doFormRequest(ctx context.Context, method, endpoint string, form url.Values, token string) ([]byte, error) {
	req, err := http.NewRequestWithContext(ctx, method, endpoint, strings.NewReader(form.Encode()))
	if err != nil {
		return nil, fmt.Errorf("building request: %w", err)
	}
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	return c.do(req)
}

func (c *Client) do(req *http.Request) ([]byte, error) {
	resp, err := c.httpClient.Do(req)
	if err != nil {
		return nil, fmt.Errorf("calling meta api: %w", err)
	}
	defer resp.Body.Close()
	respBody, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil, fmt.Errorf("reading meta response: %w", err)
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return respBody, parseMetaError(resp.StatusCode, respBody)
	}
	return respBody, nil
}

func parseMetaError(statusCode int, respBody []byte) error {
	var env metaErrorEnvelope
	if err := json.Unmarshal(respBody, &env); err != nil || env.Error.Message == "" {
		return &APIError{
			StatusCode: statusCode,
			Message:    fmt.Sprintf("meta api returned status %d: %s", statusCode, string(respBody)),
		}
	}
	return &APIError{
		StatusCode: statusCode,
		Message:    env.Error.Message,
		Type:       env.Error.Type,
		Code:       env.Error.Code,
		Subcode:    env.Error.ErrorSubcode,
		UserMsg:    env.Error.ErrorUserMsg,
		FBTraceID:  env.Error.FBTraceID,
	}
}

// SourceID is the dedupe namespace for Messenger messages:
// messenger:{inbox}:{psid}:{mid}.
func SourceID(inboxID int, psid, mid string) string {
	return fmt.Sprintf("messenger:%d:%s:%s", inboxID, psid, mid)
}
