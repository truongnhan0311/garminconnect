// Command server is a complete, minimal Garmin integration: connect a user with OAuth 2.0 PKCE,
// receive push notifications, download FIT files, and disconnect.
//
// It keeps everything in memory and is meant for learning and local testing. A real service
// must store tokens encrypted in a database and process notifications from a durable queue.
//
//	cp .env.example .env   # fill in your values
//	go run ./examples/server
//
// See TUTORIAL.md for the full walkthrough.
package main

import (
	"bufio"
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"html"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/truongnhan0311/garminconnect"
)

type config struct {
	clientID     string
	clientSecret string
	publicURL    string // e.g. https://abcd.trycloudflare.com, where Garmin can reach this server
	listen       string
	checkIP      bool
	dataDir      string
}

func loadConfig() (config, error) {
	loadDotEnv(".env")

	cfg := config{
		clientID:     os.Getenv("GARMIN_CLIENT_ID"),
		clientSecret: os.Getenv("GARMIN_CLIENT_SECRET"),
		publicURL:    strings.TrimRight(os.Getenv("PUBLIC_URL"), "/"),
		listen:       envOr("LISTEN_ADDR", ":8080"),
		checkIP:      os.Getenv("GARMIN_CHECK_IP") == "true",
		dataDir:      envOr("DATA_DIR", "./data"),
	}
	var missing []string
	for name, value := range map[string]string{
		"GARMIN_CLIENT_ID": cfg.clientID, "GARMIN_CLIENT_SECRET": cfg.clientSecret, "PUBLIC_URL": cfg.publicURL,
	} {
		if value == "" {
			missing = append(missing, name)
		}
	}
	if len(missing) > 0 {
		return cfg, fmt.Errorf("missing settings: %s (copy .env.example to .env)", strings.Join(missing, ", "))
	}

	return cfg, nil
}

// connection is what you would store per user (tokens encrypted at rest).
type connection struct {
	userID string
	token  garminconnect.Token
}

type app struct {
	cfg    config
	garmin *garminconnect.Client

	mu          sync.Mutex
	pending     map[string]string      // state -> PKCE verifier
	connections map[string]*connection // Garmin user id -> connection
}

func main() {
	cfg, err := loadConfig()
	if err != nil {
		log.Fatal(err)
	}
	if err := os.MkdirAll(cfg.dataDir, 0o700); err != nil {
		log.Fatal(err)
	}

	a := &app{
		cfg:         cfg,
		garmin:      garminconnect.New(garminconnect.Config{ClientID: cfg.clientID, ClientSecret: cfg.clientSecret}),
		pending:     map[string]string{},
		connections: map[string]*connection{},
	}

	mux := http.NewServeMux()
	mux.HandleFunc("GET /", a.home)
	mux.HandleFunc("GET /connect", a.connect)
	mux.HandleFunc("GET /oauth/callback", a.callback)
	mux.HandleFunc("POST /webhook", a.webhook)
	mux.HandleFunc("POST /disconnect", a.disconnect)

	log.Printf("listening on %s — open %s/ to connect a Garmin account", cfg.listen, cfg.publicURL)
	log.Printf("webhook URL for the Garmin endpoint tool: %s/webhook", cfg.publicURL)
	server := &http.Server{Addr: cfg.listen, Handler: mux, ReadHeaderTimeout: 10 * time.Second}
	log.Fatal(server.ListenAndServe())
}

func (a *app) redirectURI() string { return a.cfg.publicURL + "/oauth/callback" }

func (a *app) home(w http.ResponseWriter, r *http.Request) {
	if r.URL.Path != "/" {
		http.NotFound(w, r)

		return
	}
	a.mu.Lock()
	var users []string
	for id := range a.connections {
		users = append(users, html.EscapeString(id))
	}
	a.mu.Unlock()

	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	fmt.Fprintf(w, `<h1>garminconnect example</h1>
<p><a href="/connect">Connect a Garmin account</a></p>
<p>Connected users: %s</p>
<form method="post" action="/disconnect"><input name="user" placeholder="Garmin user id"><button>Disconnect</button></form>`,
		strings.Join(users, ", "))
}

// connect starts OAuth: create state and verifier, remember them, redirect to Garmin.
func (a *app) connect(w http.ResponseWriter, r *http.Request) {
	verifier, err := garminconnect.NewVerifier()
	if err != nil {
		http.Error(w, "internal error", http.StatusInternalServerError)

		return
	}
	state := randomHex(16)

	a.mu.Lock()
	a.pending[state] = verifier
	a.mu.Unlock()

	http.Redirect(w, r, a.garmin.AuthURL(state, a.redirectURI(), verifier), http.StatusFound)
}

// callback finishes OAuth: check state, exchange the code, fetch and store the user id.
func (a *app) callback(w http.ResponseWriter, r *http.Request) {
	state, code := r.URL.Query().Get("state"), r.URL.Query().Get("code")

	a.mu.Lock()
	verifier, ok := a.pending[state]
	delete(a.pending, state)
	a.mu.Unlock()
	if !ok || code == "" {
		http.Error(w, "unknown state or missing code (did the user decline?)", http.StatusBadRequest)

		return
	}

	ctx, cancel := context.WithTimeout(r.Context(), 30*time.Second)
	defer cancel()

	token, err := a.garmin.Exchange(ctx, code, verifier, a.redirectURI())
	if err != nil {
		log.Printf("exchange: %v", err)
		http.Error(w, "could not connect to Garmin", http.StatusBadGateway)

		return
	}
	userID, err := a.garmin.UserID(ctx, token.AccessToken)
	if err != nil {
		log.Printf("user id: %v", err)
		http.Error(w, "could not read the Garmin user id", http.StatusBadGateway)

		return
	}
	if permissions, err := a.garmin.Permissions(ctx, token.AccessToken); err == nil {
		log.Printf("user %s granted %v", userID, permissions)
	}

	a.mu.Lock()
	a.connections[userID] = &connection{userID: userID, token: token}
	a.mu.Unlock()

	log.Printf("connected Garmin user %s", userID)
	http.Redirect(w, r, "/", http.StatusFound)
}

// webhook validates a notification, answers 200 at once and processes it in the background.
func (a *app) webhook(w http.ResponseWriter, r *http.Request) {
	push, err := garminconnect.ReadPush(r, garminconnect.PushOptions{ClientID: a.cfg.clientID, CheckIP: a.cfg.checkIP})
	w.WriteHeader(http.StatusOK) // always 200: Garmin retries anything else for days
	if err != nil {
		log.Printf("ignored notification: %v", err)

		return
	}
	if len(push.Unknown) > 0 {
		log.Printf("notification types not handled by this example: %v", push.Unknown)
	}

	go a.process(push)
}

func (a *app) process(push garminconnect.Push) {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()

	for _, activity := range push.Activities {
		if a.known(activity.UserID) {
			log.Printf("[%s] activity %s: %s %s, %ds", activity.UserID, activity.Key(), activity.ActivityType, activity.ActivityName, activity.DurationInSeconds)
		}
	}
	for _, detail := range push.ActivityDetails {
		if a.known(detail.UserID) {
			moving, _ := detail.MovingSeconds()
			log.Printf("[%s] details %s: %d samples, %d laps, moving %ds", detail.UserID, detail.Key(), len(detail.Samples), len(detail.Laps), moving)
		}
	}
	for _, file := range push.ActivityFiles {
		if a.known(file.UserID) {
			a.saveFile(ctx, file)
		}
	}
	for _, daily := range push.Dailies {
		if a.known(daily.UserID) && daily.RestingHeartRateInBeatsPerMinute != nil {
			log.Printf("[%s] %s resting HR %d", daily.UserID, daily.CalendarDate, *daily.RestingHeartRateInBeatsPerMinute)
		}
	}
	for _, metrics := range push.UserMetrics {
		if a.known(metrics.UserID) && metrics.Vo2MaxCycling != nil {
			log.Printf("[%s] %s cycling VO2max %.1f", metrics.UserID, metrics.CalendarDate, *metrics.Vo2MaxCycling)
		}
	}
	for _, gone := range push.Deregistrations {
		a.mu.Lock()
		delete(a.connections, gone.UserID)
		a.mu.Unlock()
		log.Printf("[%s] disconnected on Garmin's side", gone.UserID)
	}
}

// saveFile downloads a FIT file right away: the callback URL works only once.
func (a *app) saveFile(ctx context.Context, file garminconnect.ActivityFile) {
	token, err := a.accessToken(ctx, file.UserID)
	if err != nil {
		log.Printf("[%s] no usable token: %v", file.UserID, err)

		return
	}
	downloaded, err := a.garmin.DownloadFile(ctx, file.CallbackURL, token)
	if err != nil {
		log.Printf("[%s] download %s: %v", file.UserID, file.Key(), err)

		return
	}
	ext := strings.ToLower(file.FileType)
	if ext == "" {
		ext = "fit"
	}
	name := filepath.Join(a.cfg.dataDir, safeName(file.UserID+"-"+file.Key())+"."+safeName(ext))
	if err := os.WriteFile(name, downloaded.Data, 0o600); err != nil {
		log.Printf("[%s] save %s: %v", file.UserID, name, err)

		return
	}
	log.Printf("[%s] saved %s (%d bytes)", file.UserID, name, len(downloaded.Data))
}

// accessToken returns a valid access token, refreshing it first when needed.
func (a *app) accessToken(ctx context.Context, userID string) (string, error) {
	a.mu.Lock()
	conn, ok := a.connections[userID]
	a.mu.Unlock()
	if !ok {
		return "", errors.New("unknown user")
	}
	if !conn.token.NeedsRefresh(time.Now()) {
		return conn.token.AccessToken, nil
	}

	fresh, err := a.garmin.Refresh(ctx, conn.token.RefreshToken)
	if err != nil {
		return "", err
	}
	a.mu.Lock()
	conn.token = fresh // Garmin rotates the refresh token: always keep the new one
	a.mu.Unlock()

	return fresh.AccessToken, nil
}

// disconnect removes the connection on Garmin's side too, as Garmin requires.
func (a *app) disconnect(w http.ResponseWriter, r *http.Request) {
	userID := strings.TrimSpace(r.FormValue("user"))
	token, err := a.accessToken(r.Context(), userID)
	if err != nil {
		http.Error(w, "unknown user", http.StatusNotFound)

		return
	}
	if err := a.garmin.DeleteRegistration(r.Context(), token); err != nil {
		log.Printf("[%s] delete registration: %v", userID, err)
		http.Error(w, "Garmin did not accept the disconnect, try again", http.StatusBadGateway)

		return
	}
	a.mu.Lock()
	delete(a.connections, userID)
	a.mu.Unlock()
	http.Redirect(w, r, "/", http.StatusFound)
}

// known reports whether a user id belongs to a connection this server created. Notifications
// are unsigned, so data for unknown users is ignored.
func (a *app) known(userID string) bool {
	a.mu.Lock()
	defer a.mu.Unlock()
	_, ok := a.connections[userID]
	if !ok {
		log.Printf("ignored data for unknown user %q", userID)
	}

	return ok
}

func randomHex(n int) string {
	buf := make([]byte, n)
	if _, err := rand.Read(buf); err != nil {
		panic(err)
	}

	return hex.EncodeToString(buf)
}

// safeName keeps only characters that are safe in a file name.
func safeName(s string) string {
	return strings.Map(func(r rune) rune {
		switch {
		case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z', r >= '0' && r <= '9', r == '-', r == '_':
			return r
		}

		return '_'
	}, s)
}

func envOr(name, fallback string) string {
	if value := os.Getenv(name); value != "" {
		return value
	}

	return fallback
}

// loadDotEnv reads KEY=VALUE lines from a file into the environment, without overriding
// variables that are already set. Missing file is fine.
func loadDotEnv(path string) {
	file, err := os.Open(path)
	if err != nil {
		return
	}
	defer file.Close()

	scanner := bufio.NewScanner(file)
	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		key, value, ok := strings.Cut(line, "=")
		if !ok {
			continue
		}
		key = strings.TrimSpace(key)
		value = strings.Trim(strings.TrimSpace(value), `"'`)
		if _, exists := os.LookupEnv(key); !exists {
			_ = os.Setenv(key, value)
		}
	}
}
