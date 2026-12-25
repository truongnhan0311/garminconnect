package garminconnect

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"
)

// Production endpoints.
const (
	AuthorizeURL = "https://connect.garmin.com/oauth2Confirm"
	TokenURL     = "https://diauth.garmin.com/di-oauth2-service/oauth/token"
	APIBase      = "https://apis.garmin.com"
)

const (
	userIDPath       = "/partner-gateway/rest/user/id"
	permissionsPath  = "/partner-gateway/rest/user/permissions"
	registrationPath = "/partner-gateway/rest/user/registration"
)

// maxFileBytes caps a downloaded activity file. Real FIT files are far smaller; anything larger
// is a broken response.
const maxFileBytes = 64 << 20

// Errors mapped from Garmin's HTTP status codes.
var (
	// ErrUnauthorized (401, or a rejected token request): the token is invalid or expired.
	// Refresh it and retry; if refreshing fails too, the user has to reconnect.
	ErrUnauthorized = errors.New("garminconnect: token rejected")
	// ErrConsentRevoked (403): the token is no longer valid, usually because the user removed
	// the connection in Garmin Connect. The user has to reconnect.
	ErrConsentRevoked = errors.New("garminconnect: access revoked by the user")
	// ErrPermissionMissing (412): the token is valid but the user turned off this data type.
	ErrPermissionMissing = errors.New("garminconnect: user has not granted this permission")
	// ErrFileGone (410): the file callback URL was already used or has expired.
	ErrFileGone = errors.New("garminconnect: file already downloaded or expired")
	// ErrForeignURL: a callback URL does not point to Garmin. It is never requested, so a
	// forged notification cannot make your server send a token elsewhere.
	ErrForeignURL = errors.New("garminconnect: callback URL is not a Garmin URL")
)

// APIError is any other non-2xx response. Message is Garmin's errorMessage, truncated. It never
// contains your tokens or secret.
type APIError struct {
	Status  int
	Message string
}

func (e *APIError) Error() string {
	if e.Message == "" {
		return fmt.Sprintf("garminconnect: HTTP %d", e.Status)
	}

	return fmt.Sprintf("garminconnect: HTTP %d: %s", e.Status, e.Message)
}

// Config configures a Client. Empty URLs mean the production endpoints; override them in tests.
type Config struct {
	ClientID     string
	ClientSecret string
	// HTTP lets you plug in your own client (logging, proxies). Nil means a client with a
	// 30-second timeout.
	HTTP *http.Client

	AuthorizeURL string
	TokenURL     string
	APIBase      string
}

// Client talks to Garmin. It is safe for concurrent use.
type Client struct {
	cfg  Config
	http *http.Client
}

// New returns a Client.
func New(cfg Config) *Client {
	if cfg.AuthorizeURL == "" {
		cfg.AuthorizeURL = AuthorizeURL
	}
	if cfg.TokenURL == "" {
		cfg.TokenURL = TokenURL
	}
	if cfg.APIBase == "" {
		cfg.APIBase = APIBase
	}
	cfg.APIBase = strings.TrimRight(cfg.APIBase, "/")

	client := cfg.HTTP
	if client == nil {
		client = &http.Client{Timeout: 30 * time.Second}
	}

	return &Client{cfg: cfg, http: client}
}

// ClientID returns the configured client id (public information).
func (c *Client) ClientID() string { return c.cfg.ClientID }

// --- PKCE --------------------------------------------------------------------

// NewVerifier returns a random PKCE code verifier (43 base64url characters).
// Keep it on your server, tied to the state value, until [Client.Exchange].
func NewVerifier() (string, error) {
	raw := make([]byte, 32)
	if _, err := rand.Read(raw); err != nil {
		return "", fmt.Errorf("garminconnect: generate code verifier: %w", err)
	}

	return base64.RawURLEncoding.EncodeToString(raw), nil
}

// Challenge derives the S256 code challenge from a verifier.
func Challenge(verifier string) string {
	sum := sha256.Sum256([]byte(verifier))

	return base64.RawURLEncoding.EncodeToString(sum[:])
}

// AuthURL returns the consent page URL to redirect the user to.
//
// state should be a random value you store and check on the callback. redirectURI may be empty,
// in which case Garmin uses the one registered for your app; if you pass it, pass the same value
// to Exchange. No scope is sent: Garmin uses your app's configuration, and the user picks data
// types on the consent page.
func (c *Client) AuthURL(state, redirectURI, verifier string) string {
	query := url.Values{}
	query.Set("response_type", "code")
	query.Set("client_id", c.cfg.ClientID)
	query.Set("code_challenge", Challenge(verifier))
	query.Set("code_challenge_method", "S256")
	if redirectURI != "" {
		query.Set("redirect_uri", redirectURI)
	}
	if state != "" {
		query.Set("state", state)
	}

	return c.cfg.AuthorizeURL + "?" + query.Encode()
}

// --- Tokens ------------------------------------------------------------------

// Token is a user's OAuth token set.
type Token struct {
	AccessToken      string
	RefreshToken     string
	Scope            string
	ExpiresAt        time.Time
	RefreshExpiresAt time.Time
}

// NeedsRefresh reports whether the access token should be refreshed now. It keeps a 10-minute
// margin, as Garmin recommends refreshing well before expiry.
func (t Token) NeedsRefresh(now time.Time) bool {
	return t.ExpiresAt.IsZero() || !now.Add(10*time.Minute).Before(t.ExpiresAt)
}

type tokenResponse struct {
	AccessToken           string `json:"access_token"`
	RefreshToken          string `json:"refresh_token"`
	ExpiresIn             int64  `json:"expires_in"`
	RefreshTokenExpiresIn int64  `json:"refresh_token_expires_in"`
	Scope                 string `json:"scope"`
}

// Exchange trades an authorization code for tokens. Call it from your server only.
// redirectURI must match what you passed to AuthURL (empty if you passed none).
func (c *Client) Exchange(ctx context.Context, code, verifier, redirectURI string) (Token, error) {
	if code == "" {
		return Token{}, errors.New("garminconnect: missing authorization code")
	}
	if verifier == "" {
		return Token{}, errors.New("garminconnect: missing code verifier")
	}
	form := url.Values{
		"grant_type":    {"authorization_code"},
		"client_id":     {c.cfg.ClientID},
		"client_secret": {c.cfg.ClientSecret},
		"code":          {code},
		"code_verifier": {verifier},
	}
	if redirectURI != "" {
		form.Set("redirect_uri", redirectURI)
	}

	return c.postToken(ctx, form)
}

// Refresh gets a new access token. Garmin returns a NEW refresh token every time; always store
// it, or the connection dies when the old one expires.
func (c *Client) Refresh(ctx context.Context, refreshToken string) (Token, error) {
	if refreshToken == "" {
		return Token{}, errors.New("garminconnect: missing refresh token")
	}

	return c.postToken(ctx, url.Values{
		"grant_type":    {"refresh_token"},
		"client_id":     {c.cfg.ClientID},
		"client_secret": {c.cfg.ClientSecret},
		"refresh_token": {refreshToken},
	})
}

func (c *Client) postToken(ctx context.Context, form url.Values) (Token, error) {
	request, err := http.NewRequestWithContext(ctx, http.MethodPost, c.cfg.TokenURL, strings.NewReader(form.Encode()))
	if err != nil {
		return Token{}, fmt.Errorf("garminconnect: build token request: %w", err)
	}
	request.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	request.Header.Set("Accept", "application/json")

	response, err := c.http.Do(request)
	if err != nil {
		return Token{}, fmt.Errorf("garminconnect: token request: %w", err)
	}
	defer response.Body.Close()

	if response.StatusCode != http.StatusOK {
		// The body is deliberately dropped: errors end up in logs.
		_, _ = io.Copy(io.Discard, io.LimitReader(response.Body, 64<<10))
		if response.StatusCode == http.StatusBadRequest || response.StatusCode == http.StatusUnauthorized {
			return Token{}, fmt.Errorf("%w (HTTP %d from token endpoint)", ErrUnauthorized, response.StatusCode)
		}

		return Token{}, &APIError{Status: response.StatusCode}
	}

	var parsed tokenResponse
	if err := json.NewDecoder(io.LimitReader(response.Body, 1<<20)).Decode(&parsed); err != nil {
		return Token{}, fmt.Errorf("garminconnect: decode token response: %w", err)
	}
	if parsed.AccessToken == "" {
		return Token{}, errors.New("garminconnect: token response has no access_token")
	}

	now := time.Now().UTC()
	token := Token{AccessToken: parsed.AccessToken, RefreshToken: parsed.RefreshToken, Scope: parsed.Scope}
	if parsed.ExpiresIn > 0 {
		token.ExpiresAt = now.Add(time.Duration(parsed.ExpiresIn) * time.Second)
	}
	if parsed.RefreshTokenExpiresIn > 0 {
		token.RefreshExpiresAt = now.Add(time.Duration(parsed.RefreshTokenExpiresIn) * time.Second)
	}

	return token, nil
}

// --- User endpoints ----------------------------------------------------------

// UserID returns the user's Garmin API user id. It is stable across reconnections and is the only
// identifier in notifications, so store it right after Exchange.
func (c *Client) UserID(ctx context.Context, accessToken string) (string, error) {
	var payload struct {
		UserID string `json:"userId"`
	}
	if err := c.getJSON(ctx, accessToken, userIDPath, &payload); err != nil {
		return "", err
	}
	if payload.UserID == "" {
		return "", errors.New("garminconnect: empty user id")
	}

	return payload.UserID, nil
}

// Permissions returns the permissions the user granted, such as [PermissionActivityExport].
func (c *Client) Permissions(ctx context.Context, accessToken string) ([]string, error) {
	var payload struct {
		Permissions []string `json:"permissions"`
	}
	if err := c.getJSON(ctx, accessToken, permissionsPath, &payload); err != nil {
		return nil, err
	}

	return payload.Permissions, nil
}

// DeleteRegistration removes the user's connection on Garmin's side. Call it whenever your app
// offers "disconnect" or "delete my account". A token that is already dead (401/403) counts as
// removed.
func (c *Client) DeleteRegistration(ctx context.Context, accessToken string) error {
	request, err := c.apiRequest(ctx, http.MethodDelete, c.cfg.APIBase+registrationPath, accessToken)
	if err != nil {
		return err
	}
	response, err := c.http.Do(request)
	if err != nil {
		return fmt.Errorf("garminconnect: delete registration: %w", err)
	}
	defer response.Body.Close()

	switch response.StatusCode {
	case http.StatusOK, http.StatusNoContent, http.StatusAccepted, http.StatusUnauthorized, http.StatusForbidden:
		_, _ = io.Copy(io.Discard, io.LimitReader(response.Body, 64<<10))

		return nil
	}

	return errorFor(response)
}

// File is a downloaded activity file.
type File struct {
	Data        []byte
	ContentType string
}

// DownloadFile fetches the file announced by an [ActivityFile] notification.
//
// A callback URL works once and only for about a day: the second download returns ErrFileGone,
// so save the file as soon as you get it. Only https URLs on garmin.com (or on the configured
// APIBase, for tests) are requested. The user's access token is sent when given; the token in
// the URL is a download token, not the user's.
func (c *Client) DownloadFile(ctx context.Context, callbackURL, accessToken string) (File, error) {
	if !c.trustedURL(callbackURL) {
		return File{}, ErrForeignURL
	}

	request, err := c.apiRequest(ctx, http.MethodGet, callbackURL, accessToken)
	if err != nil {
		return File{}, err
	}
	request.Header.Set("Accept", "*/*")

	response, err := c.http.Do(request)
	if err != nil {
		return File{}, fmt.Errorf("garminconnect: download file: %w", err)
	}
	defer response.Body.Close()

	if response.StatusCode != http.StatusOK {
		return File{}, errorFor(response)
	}

	data, err := io.ReadAll(io.LimitReader(response.Body, maxFileBytes+1))
	if err != nil {
		return File{}, fmt.Errorf("garminconnect: read file: %w", err)
	}
	if len(data) > maxFileBytes {
		return File{}, fmt.Errorf("garminconnect: file larger than %d MB", maxFileBytes>>20)
	}

	return File{Data: data, ContentType: response.Header.Get("Content-Type")}, nil
}

// trustedURL accepts https on garmin.com or a subdomain, or the exact scheme and host of APIBase.
func (c *Client) trustedURL(raw string) bool {
	parsed, err := url.Parse(raw)
	if err != nil || parsed.Host == "" || parsed.User != nil {
		return false
	}
	if base, err := url.Parse(c.cfg.APIBase); err == nil && base.Scheme == parsed.Scheme && base.Host == parsed.Host {
		return true
	}
	host := strings.ToLower(parsed.Hostname())

	return parsed.Scheme == "https" && (host == "garmin.com" || strings.HasSuffix(host, ".garmin.com"))
}

func (c *Client) apiRequest(ctx context.Context, method, endpoint, accessToken string) (*http.Request, error) {
	request, err := http.NewRequestWithContext(ctx, method, endpoint, nil)
	if err != nil {
		return nil, fmt.Errorf("garminconnect: build request: %w", err)
	}
	if accessToken != "" {
		request.Header.Set("Authorization", "Bearer "+accessToken)
	}
	request.Header.Set("Accept", "application/json")

	return request, nil
}

func (c *Client) getJSON(ctx context.Context, accessToken, path string, dest any) error {
	request, err := c.apiRequest(ctx, http.MethodGet, c.cfg.APIBase+path, accessToken)
	if err != nil {
		return err
	}
	response, err := c.http.Do(request)
	if err != nil {
		return fmt.Errorf("garminconnect: GET %s: %w", path, err)
	}
	defer response.Body.Close()

	if response.StatusCode != http.StatusOK {
		return errorFor(response)
	}
	if err := json.NewDecoder(io.LimitReader(response.Body, 1<<20)).Decode(dest); err != nil {
		return fmt.Errorf("garminconnect: decode %s: %w", path, err)
	}

	return nil
}

// errorFor turns an error response into one of the package errors.
func errorFor(response *http.Response) error {
	body, _ := io.ReadAll(io.LimitReader(response.Body, 64<<10))

	switch response.StatusCode {
	case http.StatusUnauthorized:
		return ErrUnauthorized
	case http.StatusForbidden:
		return ErrConsentRevoked
	case http.StatusPreconditionFailed:
		return ErrPermissionMissing
	case http.StatusGone:
		return ErrFileGone
	}

	var parsed struct {
		ErrorMessage string `json:"errorMessage"`
	}
	_ = json.Unmarshal(body, &parsed)
	message := parsed.ErrorMessage
	if len(message) > 200 {
		message = message[:200]
	}

	return &APIError{Status: response.StatusCode, Message: message}
}
