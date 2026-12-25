package garminconnect

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"
)

func newTestClient(t *testing.T, handler http.HandlerFunc) (*Client, *httptest.Server) {
	t.Helper()
	server := httptest.NewServer(handler)
	t.Cleanup(server.Close)

	return New(Config{
		ClientID:     "client-1",
		ClientSecret: "secret-1",
		TokenURL:     server.URL + "/token",
		APIBase:      server.URL,
	}), server
}

func TestAuthURLCarriesPKCEAndNoScope(t *testing.T) {
	c := New(Config{ClientID: "client-1"})
	verifier, err := NewVerifier()
	if err != nil {
		t.Fatal(err)
	}
	if len(verifier) < 43 || len(verifier) > 128 {
		t.Fatalf("verifier length %d, want 43–128", len(verifier))
	}

	raw := c.AuthURL("st", "https://example.test/cb", verifier)
	if !strings.HasPrefix(raw, AuthorizeURL+"?") {
		t.Fatalf("wrong endpoint: %s", raw)
	}
	parsed, _ := url.Parse(raw)
	q := parsed.Query()
	for key, want := range map[string]string{
		"response_type": "code", "client_id": "client-1", "code_challenge_method": "S256",
		"code_challenge": Challenge(verifier), "redirect_uri": "https://example.test/cb", "state": "st",
	} {
		if q.Get(key) != want {
			t.Errorf("%s = %q, want %q", key, q.Get(key), want)
		}
	}
	if q.Has("scope") || q.Has("code_verifier") {
		t.Errorf("must not send scope or the verifier: %s", raw)
	}
}

func TestAuthURLOmitsEmptyOptionalParameters(t *testing.T) {
	q, _ := url.ParseQuery(strings.SplitN(New(Config{ClientID: "c"}).AuthURL("", "", "v"), "?", 2)[1])
	if q.Has("redirect_uri") || q.Has("state") {
		t.Fatalf("empty optional parameters must be omitted: %v", q)
	}
}

func TestChallengeMatchesAnIndependentComputation(t *testing.T) {
	// Expected value computed with:
	// printf %s VERIFIER | openssl dgst -sha256 -binary | base64 | tr '+/' '-_' | tr -d '='
	if got := Challenge("dBjftJeZ4CVP-mJ92K9oeYwgPnMuDkQnDeLGfLpqahI"); got != "2LSnxe5xH0pVpZhG51u3DEgPBvNw5c26_zJpMTpQShY" {
		t.Fatalf("challenge = %s", got)
	}
}

func TestVerifiersAreRandom(t *testing.T) {
	a, _ := NewVerifier()
	b, _ := NewVerifier()
	if a == b {
		t.Fatal("two verifiers must differ")
	}
}

func TestExchangeSendsFormAndReadsExpiries(t *testing.T) {
	c, _ := newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/token" || r.Method != http.MethodPost {
			t.Errorf("unexpected request %s %s", r.Method, r.URL.Path)
		}
		if ct := r.Header.Get("Content-Type"); ct != "application/x-www-form-urlencoded" {
			t.Errorf("content type %q", ct)
		}
		_ = r.ParseForm()
		for key, want := range map[string]string{
			"grant_type": "authorization_code", "client_id": "client-1", "client_secret": "secret-1",
			"code": "the-code", "code_verifier": "the-verifier", "redirect_uri": "https://example.test/cb",
		} {
			if r.PostForm.Get(key) != want {
				t.Errorf("%s = %q, want %q", key, r.PostForm.Get(key), want)
			}
		}
		_, _ = io.WriteString(w, `{"access_token":"at","refresh_token":"rt","expires_in":86400,"refresh_token_expires_in":7775998,"scope":"CONNECT_READ","token_type":"bearer"}`)
	})

	token, err := c.Exchange(context.Background(), "the-code", "the-verifier", "https://example.test/cb")
	if err != nil {
		t.Fatal(err)
	}
	if token.AccessToken != "at" || token.RefreshToken != "rt" || token.Scope != "CONNECT_READ" {
		t.Fatalf("token = %+v", token)
	}
	if d := time.Until(token.ExpiresAt); d < 23*time.Hour || d > 25*time.Hour {
		t.Errorf("access token lifetime %v", d)
	}
	if d := time.Until(token.RefreshExpiresAt); d < 89*24*time.Hour {
		t.Errorf("refresh token lifetime %v", d)
	}
	if token.NeedsRefresh(time.Now()) {
		t.Error("a fresh token must not need a refresh")
	}
	if !token.NeedsRefresh(token.ExpiresAt.Add(-5 * time.Minute)) {
		t.Error("five minutes before expiry must need a refresh")
	}
}

func TestExchangeValidatesInput(t *testing.T) {
	c := New(Config{ClientID: "c", TokenURL: "http://127.0.0.1:1/never-called"})
	if _, err := c.Exchange(context.Background(), "code", "", ""); err == nil {
		t.Error("missing verifier must fail before any request")
	}
	if _, err := c.Exchange(context.Background(), "", "v", ""); err == nil {
		t.Error("missing code must fail before any request")
	}
	if _, err := c.Refresh(context.Background(), ""); err == nil {
		t.Error("missing refresh token must fail before any request")
	}
}

func TestRefreshErrorNeverLeaksTheResponseBody(t *testing.T) {
	c, _ := newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		_ = r.ParseForm()
		if r.PostForm.Get("grant_type") != "refresh_token" || r.PostForm.Get("refresh_token") != "old" {
			t.Errorf("refresh form %v", r.PostForm)
		}
		w.WriteHeader(http.StatusBadRequest)
		_, _ = io.WriteString(w, `{"error":"invalid_grant","echo":"secret-1"}`)
	})

	_, err := c.Refresh(context.Background(), "old")
	if !errors.Is(err, ErrUnauthorized) {
		t.Fatalf("want ErrUnauthorized, got %v", err)
	}
	if strings.Contains(err.Error(), "secret-1") {
		t.Fatal("error must not contain the response body")
	}
}

func TestTokenResponseWithoutAccessTokenFails(t *testing.T) {
	c, _ := newTestClient(t, func(w http.ResponseWriter, _ *http.Request) {
		_, _ = io.WriteString(w, `{"refresh_token":"rt"}`)
	})
	if _, err := c.Refresh(context.Background(), "old"); err == nil {
		t.Fatal("a response without access_token must fail")
	}
}

func TestUserEndpoints(t *testing.T) {
	var deleted bool
	c, _ := newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer at" {
			t.Errorf("missing bearer token: %q", r.Header.Get("Authorization"))
		}
		switch r.Method + " " + r.URL.Path {
		case "GET /partner-gateway/rest/user/id":
			_, _ = io.WriteString(w, `{"userId":"u-1"}`)
		case "GET /partner-gateway/rest/user/permissions":
			_, _ = io.WriteString(w, `{"permissions":["ACTIVITY_EXPORT","HEALTH_EXPORT"]}`)
		case "DELETE /partner-gateway/rest/user/registration":
			deleted = true
			w.WriteHeader(http.StatusNoContent)
		default:
			t.Errorf("unexpected request %s %s", r.Method, r.URL.Path)
			w.WriteHeader(http.StatusNotFound)
		}
	})
	ctx := context.Background()

	id, err := c.UserID(ctx, "at")
	if err != nil || id != "u-1" {
		t.Fatalf("UserID = %q, %v", id, err)
	}
	perms, err := c.Permissions(ctx, "at")
	if err != nil || len(perms) != 2 || perms[0] != PermissionActivityExport {
		t.Fatalf("Permissions = %v, %v", perms, err)
	}
	if err := c.DeleteRegistration(ctx, "at"); err != nil || !deleted {
		t.Fatalf("DeleteRegistration: %v, deleted=%v", err, deleted)
	}
}

func TestDeleteRegistrationWithDeadTokenCountsAsDone(t *testing.T) {
	c, _ := newTestClient(t, func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusForbidden) })
	if err := c.DeleteRegistration(context.Background(), "dead"); err != nil {
		t.Fatalf("a dead token counts as removed: %v", err)
	}
}

func TestErrorMapping(t *testing.T) {
	cases := map[int]error{
		http.StatusUnauthorized:       ErrUnauthorized,
		http.StatusForbidden:          ErrConsentRevoked,
		http.StatusPreconditionFailed: ErrPermissionMissing,
		http.StatusGone:               ErrFileGone,
	}
	for status, want := range cases {
		c, _ := newTestClient(t, func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(status) })
		if _, err := c.UserID(context.Background(), "at"); !errors.Is(err, want) {
			t.Errorf("HTTP %d: want %v, got %v", status, want, err)
		}
	}

	c, _ := newTestClient(t, func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusBadRequest)
		_, _ = io.WriteString(w, `{"errorMessage":"timestamp appears to be in milliseconds"}`)
	})
	_, err := c.UserID(context.Background(), "at")
	var apiErr *APIError
	if !errors.As(err, &apiErr) || apiErr.Status != 400 || !strings.Contains(apiErr.Message, "milliseconds") {
		t.Fatalf("want APIError 400 with errorMessage, got %v", err)
	}
}

func TestDownloadFileWorksOnceThenIsGone(t *testing.T) {
	calls := 0
	c, server := newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		calls++
		if r.URL.Query().Get("token") != "file-token" {
			t.Errorf("lost the URL token: %s", r.URL)
		}
		if r.Header.Get("Authorization") != "Bearer at" {
			t.Errorf("missing bearer token")
		}
		if calls > 1 {
			w.WriteHeader(http.StatusGone)

			return
		}
		w.Header().Set("Content-Type", "application/octet-stream")
		_, _ = w.Write([]byte{0x0e, 0x10, '.', 'F', 'I', 'T'})
	})
	callback := server.URL + "/wellness-api/rest/activityFile?id=1&token=file-token"

	file, err := c.DownloadFile(context.Background(), callback, "at")
	if err != nil || len(file.Data) != 6 || file.ContentType != "application/octet-stream" {
		t.Fatalf("download: %+v, %v", file, err)
	}
	if _, err := c.DownloadFile(context.Background(), callback, "at"); !errors.Is(err, ErrFileGone) {
		t.Fatalf("second download must be ErrFileGone, got %v", err)
	}
}

func TestDownloadFileRefusesForeignURLs(t *testing.T) {
	c := New(Config{ClientID: "client-1"})
	for _, raw := range []string{
		"https://evil.example/activityFile?id=1",
		"http://apis.garmin.com/wellness-api/rest/activityFile?id=1",
		"https://garmin.com.evil.example/x",
		"https://evilgarmin.com/x",
		"https://user:pass@apis.garmin.com/x",
		"not a url",
	} {
		if _, err := c.DownloadFile(context.Background(), raw, "at"); !errors.Is(err, ErrForeignURL) {
			t.Errorf("%s: want ErrForeignURL, got %v", raw, err)
		}
	}
	if !c.trustedURL("https://apis.garmin.com/wellness-api/rest/activityFile?id=1&token=x") {
		t.Error("apis.garmin.com must be trusted")
	}
}
