package server

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"crypto/subtle"
	_ "embed"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/RohitLad/goku/internal/config"
	"github.com/RohitLad/goku/internal/deploy"
	"github.com/RohitLad/goku/internal/system"
)

//go:embed web/index.html
var indexHTML []byte

//go:embed web/favicon.ico
var faviconICO []byte

//go:embed web/favicon-16x16.png
var favicon16PNG []byte

//go:embed web/favicon-32x32.png
var favicon32PNG []byte

//go:embed web/apple-touch-icon.png
var appleTouchIconPNG []byte

//go:embed web/android-chrome-192x192.png
var androidChrome192PNG []byte

//go:embed web/android-chrome-512x512.png
var androidChrome512PNG []byte

//go:embed web/site.webmanifest
var webManifest []byte

const (
	sessionCookie    = "goku_session"
	sessionTTL       = 7 * 24 * time.Hour
	loginWindow      = 15 * time.Minute
	maxLoginFailures = 5
)

type loginBucket struct {
	failures     int
	windowStart  time.Time
	blockedUntil time.Time
}

// Server is Goku's small management UI and API.
type Server struct {
	ConfigPath string

	mu      sync.Mutex
	jobs    map[string]*Job
	loginMu sync.Mutex
	logins  map[string]*loginBucket
}

// Job is one deploy run for an app.
type Job struct {
	ID       string    `json:"id"`
	App      string    `json:"app"`
	Status   string    `json:"status"`
	Release  string    `json:"release,omitempty"`
	Error    string    `json:"error,omitempty"`
	Lines    []string  `json:"lines"`
	Started  time.Time `json:"started"`
	Finished time.Time `json:"finished,omitempty"`

	mu sync.Mutex
}

func (j *Job) add(line string) {
	j.mu.Lock()
	defer j.mu.Unlock()
	j.Lines = append(j.Lines, line)
	if len(j.Lines) > 4000 {
		j.Lines = append([]string(nil), j.Lines[len(j.Lines)-4000:]...)
	}
}

func (j *Job) finish(release string, err error) {
	j.mu.Lock()
	defer j.mu.Unlock()
	j.Finished = time.Now()
	j.Release = release
	if err != nil {
		j.Status = "failed"
		j.Error = err.Error()
		j.Lines = append(j.Lines, "ERROR: "+err.Error())
	} else {
		j.Status = "done"
	}
}

func (j *Job) snapshot() Job {
	j.mu.Lock()
	defer j.mu.Unlock()
	return Job{
		ID:       j.ID,
		App:      j.App,
		Status:   j.Status,
		Release:  j.Release,
		Error:    j.Error,
		Lines:    append([]string(nil), j.Lines...),
		Started:  j.Started,
		Finished: j.Finished,
	}
}

func New(configPath string) *Server {
	return &Server{ConfigPath: configPath, jobs: map[string]*Job{}, logins: map[string]*loginBucket{}}
}

func (s *Server) Handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /", s.handleIndex)
	mux.HandleFunc("GET /favicon.ico", staticAsset(faviconICO, "image/x-icon"))
	mux.HandleFunc("GET /favicon-16x16.png", staticAsset(favicon16PNG, "image/png"))
	mux.HandleFunc("GET /favicon-32x32.png", staticAsset(favicon32PNG, "image/png"))
	mux.HandleFunc("GET /apple-touch-icon.png", staticAsset(appleTouchIconPNG, "image/png"))
	mux.HandleFunc("GET /android-chrome-192x192.png", staticAsset(androidChrome192PNG, "image/png"))
	mux.HandleFunc("GET /android-chrome-512x512.png", staticAsset(androidChrome512PNG, "image/png"))
	mux.HandleFunc("GET /site.webmanifest", staticAsset(webManifest, "application/manifest+json"))
	mux.HandleFunc("POST /api/login", s.handleLogin)
	mux.HandleFunc("POST /api/logout", s.handleLogout)
	mux.HandleFunc("GET /api/me", s.handleMe)
	mux.HandleFunc("GET /api/apps", s.auth(s.handleApps))
	mux.HandleFunc("POST /api/apps", s.auth(s.handleAddApp))
	mux.HandleFunc("GET /api/apps/{name}", s.auth(s.handleGetApp))
	mux.HandleFunc("PUT /api/apps/{name}", s.auth(s.handleUpdateApp))
	mux.HandleFunc("DELETE /api/apps/{name}", s.auth(s.handleDeleteApp))
	mux.HandleFunc("POST /api/apps/{name}/deploy", s.auth(s.handleDeploy))
	mux.HandleFunc("GET /api/apps/{name}/deploy", s.auth(s.handleDeployStatus))
	mux.HandleFunc("POST /api/apps/{name}/restart", s.auth(s.handleRestart))
	mux.HandleFunc("GET /api/apps/{name}/logs", s.auth(s.handleLogs))
	mux.HandleFunc("DELETE /api/apps/{name}/logs", s.auth(s.handleClearLogs))
	mux.HandleFunc("POST /hooks/github/{name}", s.handleWebhook)

	return mux
}

func (s *Server) loadConfig() (*config.Config, error) {
	return config.Load(s.ConfigPath)
}

func staticAsset(body []byte, contentType string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", contentType)
		w.Header().Set("Cache-Control", "public, max-age=86400")
		_, _ = w.Write(body)
	}
}

func (s *Server) handleIndex(w http.ResponseWriter, r *http.Request) {
	if r.URL.Path != "/" {
		http.NotFound(w, r)
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	_, _ = w.Write(indexHTML)
}

func (s *Server) handleMe(w http.ResponseWriter, r *http.Request) {
	cfg, err := s.loadConfig()
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"authenticated": s.isAuthenticated(r, cfg),
		"password_set":  cfg.AdminPassword != "",
		"root":          cfg.Root,
		"listen":        cfg.Listen,
	})
}

func (s *Server) handleLogin(w http.ResponseWriter, r *http.Request) {
	cfg, err := s.loadConfig()
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	var body struct {
		Password string `json:"password"`
	}
	if err := decodeJSON(r, &body); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	ip := clientIP(r)
	if s.loginBlocked(ip) {
		w.Header().Set("Retry-After", strconv.Itoa(int(loginWindow.Seconds())))
		writeError(w, http.StatusTooManyRequests, "too many failed login attempts")
		return
	}
	if cfg.AdminPassword == "" || subtle.ConstantTimeCompare([]byte(body.Password), []byte(cfg.AdminPassword)) != 1 {
		s.recordLoginFailure(ip)
		writeError(w, http.StatusUnauthorized, "invalid password")
		return
	}
	s.clearLoginFailures(ip)
	http.SetCookie(w, &http.Cookie{
		Name:     sessionCookie,
		Value:    makeSessionToken(cfg.AdminPassword),
		Path:     "/",
		MaxAge:   int(sessionTTL.Seconds()),
		HttpOnly: true,
		SameSite: http.SameSiteLaxMode,
		Secure:   isHTTPS(r),
	})
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

func clientIP(r *http.Request) string {
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		host = r.RemoteAddr
	}
	remote := net.ParseIP(host)
	if remote != nil && remote.IsLoopback() {
		if forwarded := r.Header.Get("X-Forwarded-For"); forwarded != "" {
			if first, _, ok := strings.Cut(forwarded, ","); ok {
				forwarded = first
			}
			if ip := strings.TrimSpace(forwarded); ip != "" {
				return ip
			}
		}
	}

	return host
}

func (s *Server) loginBlocked(ip string) bool {
	s.loginMu.Lock()
	defer s.loginMu.Unlock()
	b := s.logins[ip]
	if b == nil {
		return false
	}
	now := time.Now()
	if !b.blockedUntil.IsZero() && now.Before(b.blockedUntil) {
		return true
	}
	if now.Sub(b.windowStart) > loginWindow {
		delete(s.logins, ip)
	}

	return false
}

func (s *Server) recordLoginFailure(ip string) {
	s.loginMu.Lock()
	defer s.loginMu.Unlock()
	now := time.Now()
	b := s.logins[ip]
	if b == nil || now.Sub(b.windowStart) > loginWindow {
		b = &loginBucket{windowStart: now}
		s.logins[ip] = b
	}
	b.failures++
	if b.failures >= maxLoginFailures {
		b.blockedUntil = now.Add(loginWindow)
		b.failures = 0
	}
}

func (s *Server) clearLoginFailures(ip string) {
	s.loginMu.Lock()
	defer s.loginMu.Unlock()
	delete(s.logins, ip)
}

func (s *Server) handleLogout(w http.ResponseWriter, _ *http.Request) {
	http.SetCookie(w, &http.Cookie{Name: sessionCookie, Value: "", Path: "/", MaxAge: -1, HttpOnly: true, SameSite: http.SameSiteLaxMode})
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

func (s *Server) auth(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		cfg, err := s.loadConfig()
		if err != nil {
			writeError(w, http.StatusInternalServerError, err.Error())
			return
		}
		if !s.isAuthenticated(r, cfg) {
			writeError(w, http.StatusUnauthorized, "login required")
			return
		}
		next(w, r)
	}
}

func (s *Server) isAuthenticated(r *http.Request, cfg *config.Config) bool {
	if cfg.AdminPassword == "" {
		return true
	}
	cookie, err := r.Cookie(sessionCookie)
	if err != nil {
		return false
	}

	return validSessionToken(cookie.Value, cfg.AdminPassword)
}

func makeSessionToken(password string) string {
	exp := time.Now().Add(sessionTTL).Unix()
	payload := strconv.FormatInt(exp, 10)
	mac := hmac.New(sha256.New, sessionKey(password))
	mac.Write([]byte(payload))

	return payload + "." + hex.EncodeToString(mac.Sum(nil))
}

func validSessionToken(token, password string) bool {
	payload, sigHex, ok := strings.Cut(token, ".")
	if !ok {
		return false
	}
	exp, err := strconv.ParseInt(payload, 10, 64)
	if err != nil || time.Now().Unix() > exp {
		return false
	}
	mac := hmac.New(sha256.New, sessionKey(password))
	mac.Write([]byte(payload))
	sig, err := hex.DecodeString(sigHex)
	if err != nil {
		return false
	}

	return hmac.Equal(sig, mac.Sum(nil))
}

func sessionKey(password string) []byte {
	sum := sha256.Sum256([]byte("goku-session:" + password))
	return sum[:]
}

type appView struct {
	Name          string            `json:"name"`
	Repo          string            `json:"repo"`
	Branch        string            `json:"branch"`
	Domain        string            `json:"domain"`
	Port          int               `json:"port"`
	SSRPort       int               `json:"ssr_port"`
	Services      []string          `json:"services"`
	Env           map[string]string `json:"env"`
	WebhookSecret string            `json:"webhook_secret"`
	Current       string            `json:"current"`
	Status        map[string]string `json:"status"`
	Deploy        *Job              `json:"deploy,omitempty"`
}

func (s *Server) appView(cfg *config.Config, app *config.App) appView {
	view := appView{
		Name:          app.Name,
		Repo:          app.Repo,
		Branch:        app.Branch,
		Domain:        app.Domain,
		Port:          app.Port,
		SSRPort:       app.SSRPort,
		Services:      app.Services,
		Env:           app.Env,
		WebhookSecret: app.WebhookSecret,
		Status:        system.SystemStatus(context.Background(), cfg, app),
	}
	if view.Env == nil {
		view.Env = map[string]string{}
	}
	if target, err := filepath.EvalSymlinks(cfg.CurrentLink(app.Name)); err == nil {
		view.Current = filepath.Base(target)
	}
	s.mu.Lock()
	job := s.jobs[app.Name]
	s.mu.Unlock()
	if job != nil {
		snap := job.snapshot()
		// Keep the app list lightweight; full deploy logs are served by
		// GET /api/apps/{name}/deploy.
		snap.Lines = nil
		view.Deploy = &snap
	}

	return view
}

func (s *Server) handleApps(w http.ResponseWriter, r *http.Request) {
	cfg, err := s.loadConfig()
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	names := make([]string, 0, len(cfg.Apps))
	for name := range cfg.Apps {
		names = append(names, name)
	}
	sort.Strings(names)
	apps := make([]appView, 0, len(names))
	for _, name := range names {
		apps = append(apps, s.appView(cfg, cfg.Apps[name]))
	}
	writeJSON(w, http.StatusOK, map[string]any{"apps": apps, "root": cfg.Root})
}

type appInput struct {
	Name          string            `json:"name"`
	Repo          string            `json:"repo"`
	Branch        string            `json:"branch"`
	Domain        string            `json:"domain"`
	Port          int               `json:"port"`
	SSRPort       int               `json:"ssr_port"`
	Services      []string          `json:"services"`
	Env           map[string]string `json:"env"`
	WebhookSecret string            `json:"webhook_secret"`
}

func (in appInput) app(name string) *config.App {
	return &config.App{
		Name:          name,
		Repo:          strings.TrimSpace(in.Repo),
		Branch:        strings.TrimSpace(in.Branch),
		Domain:        in.Domain,
		Port:          in.Port,
		SSRPort:       in.SSRPort,
		Services:      in.Services,
		Env:           cleanEnv(in.Env),
		WebhookSecret: strings.TrimSpace(in.WebhookSecret),
	}
}

func cleanEnv(env map[string]string) map[string]string {
	out := map[string]string{}
	for key, value := range env {
		key = strings.TrimSpace(key)
		if key != "" {
			out[key] = value
		}
	}

	return out
}

func (s *Server) handleAddApp(w http.ResponseWriter, r *http.Request) {
	cfg, err := s.loadConfig()
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	var in appInput
	if err := decodeJSON(r, &in); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	in.Name = strings.ToLower(strings.TrimSpace(in.Name))
	app := in.app(in.Name)
	if err := cfg.Add(s.ConfigPath, app); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	writeJSON(w, http.StatusCreated, s.appView(cfg, app))
}

func (s *Server) handleGetApp(w http.ResponseWriter, r *http.Request) {
	cfg, err := s.loadConfig()
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	name := r.PathValue("name")
	app, ok := cfg.Apps[name]
	if !ok {
		writeError(w, http.StatusNotFound, "app not found")
		return
	}
	writeJSON(w, http.StatusOK, s.appView(cfg, app))
}

func (s *Server) handleUpdateApp(w http.ResponseWriter, r *http.Request) {
	cfg, err := s.loadConfig()
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	name := r.PathValue("name")
	if _, ok := cfg.Apps[name]; !ok {
		writeError(w, http.StatusNotFound, "app not found")
		return
	}
	var in appInput
	if err := decodeJSON(r, &in); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	app := in.app(name)
	if err := cfg.Update(s.ConfigPath, app); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	if err := s.applyConfig(r.Context(), cfg, app); err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, s.appView(cfg, app))
}

func (s *Server) applyConfig(ctx context.Context, cfg *config.Config, app *config.App) error {
	if err := system.WriteEnvFile(cfg, app); err != nil {
		return err
	}
	if _, err := system.CurrentRelease(cfg, app.Name); err != nil {
		return nil
	}
	log := func(string) {}
	if err := system.ReconcileCaddy(ctx, cfg, app, log); err != nil {
		return err
	}
	return system.SyncAppUnits(ctx, cfg, app, log)
}

func (s *Server) handleDeleteApp(w http.ResponseWriter, r *http.Request) {
	cfg, err := s.loadConfig()
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	name := r.PathValue("name")
	if _, ok := cfg.Apps[name]; !ok {
		writeError(w, http.StatusNotFound, "app not found")
		return
	}
	if err := cfg.Remove(s.ConfigPath, name); err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	if err := system.RemoveApp(r.Context(), cfg, name, func(string) {}); err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

func (s *Server) handleDeploy(w http.ResponseWriter, r *http.Request) {
	cfg, err := s.loadConfig()
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	name := r.PathValue("name")
	if _, ok := cfg.Apps[name]; !ok {
		writeError(w, http.StatusNotFound, "app not found")
		return
	}
	job, err := s.startDeploy(cfg, name)
	if err != nil {
		writeError(w, http.StatusConflict, err.Error())
		return
	}
	writeJSON(w, http.StatusAccepted, job.snapshot())
}

func (s *Server) startDeploy(cfg *config.Config, name string) (*Job, error) {
	s.mu.Lock()
	if existing := s.jobs[name]; existing != nil {
		existing.mu.Lock()
		running := existing.Status == "running"
		existing.mu.Unlock()
		if running {
			s.mu.Unlock()
			return nil, fmt.Errorf("deploy already running for %s", name)
		}
	}
	token, err := config.RandomToken(8)
	if err != nil {
		s.mu.Unlock()
		return nil, err
	}
	job := &Job{ID: token, App: name, Status: "running", Started: time.Now()}
	s.jobs[name] = job
	s.mu.Unlock()

	snapshot := *cfg
	snapshot.Apps = map[string]*config.App{}
	for key, app := range cfg.Apps {
		copied := *app
		snapshot.Apps[key] = &copied
	}
	go func() {
		deployer := deploy.Deployer{
			Cfg: &snapshot,
			Ops: system.Ops{},
			Log: job.add,
		}
		release, err := deployer.Deploy(context.Background(), name)
		job.finish(release, err)
	}()

	return job, nil
}

func (s *Server) handleDeployStatus(w http.ResponseWriter, r *http.Request) {
	name := r.PathValue("name")
	s.mu.Lock()
	job := s.jobs[name]
	s.mu.Unlock()
	if job == nil {
		writeJSON(w, http.StatusOK, nil)
		return
	}
	writeJSON(w, http.StatusOK, job.snapshot())
}

func (s *Server) handleRestart(w http.ResponseWriter, r *http.Request) {
	cfg, err := s.loadConfig()
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	app, ok := cfg.Apps[r.PathValue("name")]
	if !ok {
		writeError(w, http.StatusNotFound, "app not found")
		return
	}
	var lines []string
	if err := system.RestartApp(r.Context(), cfg, app, func(line string) { lines = append(lines, line) }); err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "output": strings.Join(lines, "\n")})
}

func (s *Server) handleLogs(w http.ResponseWriter, r *http.Request) {
	cfg, err := s.loadConfig()
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	name := r.PathValue("name")
	if _, ok := cfg.Apps[name]; !ok {
		writeError(w, http.StatusNotFound, "app not found")
		return
	}
	role := r.URL.Query().Get("role")
	if role == "" {
		role = config.ServiceWeb
	}
	lines, _ := strconv.Atoi(r.URL.Query().Get("lines"))
	logs, err := system.AppLogs(r.Context(), cfg, name, role, lines)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"logs": logs})
}

func (s *Server) handleClearLogs(w http.ResponseWriter, r *http.Request) {
	cfg, err := s.loadConfig()
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	name := r.PathValue("name")
	if _, ok := cfg.Apps[name]; !ok {
		writeError(w, http.StatusNotFound, "app not found")
		return
	}
	role := r.URL.Query().Get("role")
	if role == "" {
		role = config.ServiceWeb
	}
	switch role {
	case config.ServiceWeb, config.ServiceQueue, config.ServiceScheduler, config.ServiceSSR:
	default:
		writeError(w, http.StatusBadRequest, "unknown log role")
		return
	}
	if err := system.ClearAppLogs(cfg, name, role); err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

func (s *Server) handleWebhook(w http.ResponseWriter, r *http.Request) {
	cfg, err := s.loadConfig()
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	name := r.PathValue("name")
	app, ok := cfg.Apps[name]
	if !ok || app.WebhookSecret == "" {
		writeError(w, http.StatusNotFound, "webhook not configured")
		return
	}
	body, err := io.ReadAll(io.LimitReader(r.Body, 2<<20))
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	expected := "sha256=" + hmacHex(app.WebhookSecret, body)
	if subtle.ConstantTimeCompare([]byte(r.Header.Get("X-Hub-Signature-256")), []byte(expected)) != 1 {
		writeError(w, http.StatusUnauthorized, "invalid signature")
		return
	}
	event := r.Header.Get("X-GitHub-Event")
	if event == "ping" {
		writeJSON(w, http.StatusOK, map[string]any{"ok": true})
		return
	}
	if event != "push" {
		writeJSON(w, http.StatusOK, map[string]any{"ignored": true})
		return
	}
	var payload struct {
		Ref string `json:"ref"`
	}
	if err := json.Unmarshal(body, &payload); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	if payload.Ref != "refs/heads/"+app.Branch {
		writeJSON(w, http.StatusOK, map[string]any{"ignored": true})
		return
	}
	job, err := s.startDeploy(cfg, name)
	if err != nil {
		writeError(w, http.StatusConflict, err.Error())
		return
	}
	writeJSON(w, http.StatusAccepted, job.snapshot())
}

func hmacHex(secret string, body []byte) string {
	mac := hmac.New(sha256.New, []byte(secret))
	mac.Write(body)

	return hex.EncodeToString(mac.Sum(nil))
}

func decodeJSON(r *http.Request, dst any) error {
	defer r.Body.Close()
	dec := json.NewDecoder(io.LimitReader(r.Body, 2<<20))
	if err := dec.Decode(dst); err != nil {
		return fmt.Errorf("invalid request body: %w", err)
	}

	return nil
}

func writeJSON(w http.ResponseWriter, status int, value any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(value)
}

func writeError(w http.ResponseWriter, status int, message string) {
	writeJSON(w, status, map[string]any{"error": message})
}

func isHTTPS(r *http.Request) bool {
	return r.TLS != nil || strings.EqualFold(r.Header.Get("X-Forwarded-Proto"), "https")
}
