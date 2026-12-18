package main

import (
	"bytes"
	"compress/gzip"
	"crypto/sha256"
	"embed"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io/fs"
	"log"
	"mime"
	"net"
	"net/http"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"time"
)

//go:embed web
var webFS embed.FS

type Settings struct {
	Accent string `json:"accent"`
	BG     string `json:"bg"`
}

var defaultSettings = Settings{Accent: "#4c8dff", BG: "#0e0f11"}

type asset struct {
	ctype string
	raw   []byte
	gz    []byte
	etag  string
}

type Server struct {
	cfg      *Config
	stateDir string
	mock     bool
	prov     Provider
	lan      lanNets
	lim      limiter
	topics   map[string]*topic
	hist     *history
	assets   map[string]*asset
	setMu    sync.Mutex
	settings Settings
	files    *fileBrowser
	tls      *tlsManager // nil when HTTPS is off
}

func newServer(cfg *Config, stateDir string, prov Provider, mock bool, filesRoot string, upload bool, tlsm *tlsManager) (*Server, error) {
	s := &Server{cfg: cfg, stateDir: stateDir, prov: prov, mock: mock, lim: limiter{hits: map[string][]time.Time{}},
		hist: newHistory(180), settings: defaultSettings, files: newFileBrowser(filesRoot, stateDir, upload), tls: tlsm}
	s.loadSettings()
	s.topics = map[string]*topic{
		"system": newTopic("system", time.Second, func() (any, error) {
			v, err := prov.System()
			if err == nil {
				s.hist.add(v)
			}
			return v, err
		}),
		"docker":    newTopic("docker", 2*time.Second, func() (any, error) { return prov.Docker() }),
		"systemd":   newTopic("systemd", 3*time.Second, func() (any, error) { return prov.Systemd() }),
		"tailscale": newTopic("tailscale", 5*time.Second, func() (any, error) { return prov.Tailscale() }),
	}
	if err := s.loadAssets(); err != nil {
		return nil, err
	}
	return s, nil
}

func (s *Server) loadAssets() error {
	s.assets = map[string]*asset{}
	return fs.WalkDir(webFS, "web", func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		raw, err := webFS.ReadFile(p)
		if err != nil {
			return err
		}
		var gz bytes.Buffer
		w, _ := gzip.NewWriterLevel(&gz, gzip.BestCompression)
		w.Write(raw)
		w.Close()
		sum := sha256.Sum256(raw)
		ct := mime.TypeByExtension(filepath.Ext(p))
		if ct == "" {
			ct = "application/octet-stream"
		}
		s.assets["/"+strings.TrimPrefix(p, "web/")] = &asset{ctype: ct, raw: raw, gz: gz.Bytes(), etag: `"` + hex.EncodeToString(sum[:8]) + `"`}
		return nil
	})
}

func (s *Server) settingsPath() string { return filepath.Join(s.stateDir, "settings.json") }

func (s *Server) loadSettings() {
	b, err := os.ReadFile(s.settingsPath())
	if err != nil {
		return
	}
	var st Settings
	if json.Unmarshal(b, &st) == nil && hexColor.MatchString(st.Accent) && hexColor.MatchString(st.BG) {
		s.settings = st
	}
}

var hexColor = regexp.MustCompile(`^#[0-9a-fA-F]{6}$`)

func (s *Server) routes() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /api/me", s.handleMe)
	mux.HandleFunc("POST /api/login", s.handleLogin)
	mux.HandleFunc("POST /api/logout", s.handleLogout)
	mux.HandleFunc("GET /api/settings", s.auth(s.handleGetSettings))
	mux.HandleFunc("PUT /api/settings", s.auth(s.mutating(s.handlePutSettings)))
	mux.HandleFunc("GET /api/stream", s.auth(s.handleStream))
	mux.HandleFunc("POST /api/docker/action", s.auth(s.mutating(s.handleDockerAction)))
	mux.HandleFunc("POST /api/systemd/action", s.auth(s.mutating(s.handleSystemdAction)))
	if b := s.files; b != nil {
		mux.HandleFunc("GET /api/files/list", s.filesAuth(b.handleList))
		mux.HandleFunc("GET /api/files/stat", s.filesAuth(b.handleStat))
		mux.HandleFunc("GET /api/files/raw", s.filesAuth(b.handleRaw))
		mux.HandleFunc("GET /api/files/archive", s.filesAuth(b.handleArchive))
		mux.HandleFunc("GET /api/files/pins", s.filesAuth(b.handleGetPins))
		mux.HandleFunc("PUT /api/files/pins", s.filesAuth(s.mutating(b.handlePutPins)))
		mux.HandleFunc("PUT /api/files/upload", s.filesAuth(s.mutating(b.handleUpload)))
	}
	mux.HandleFunc("GET /", s.handleStatic)
	return s.gate(mux)
}

// gate rejects anything that is neither LAN nor tailnet.
func (s *Server) gate(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if s.classify(r) == netDenied {
			http.Error(w, "forbidden", http.StatusForbidden)
			return
		}
		// The tailnet name has a real certificate, so never serve it in clear.
		if r.TLS == nil && s.tls != nil && s.tls.trustedHost(r.Host) && (r.Method == "GET" || r.Method == "HEAD") {
			http.Redirect(w, r, "https://"+r.Host+r.URL.RequestURI(), http.StatusTemporaryRedirect)
			return
		}
		h := w.Header()
		h.Set("X-Content-Type-Options", "nosniff")
		h.Set("X-Frame-Options", "DENY")
		h.Set("Referrer-Policy", "no-referrer")
		h.Set("Content-Security-Policy", "default-src 'self'; img-src 'self' data:; style-src 'self' 'unsafe-inline'; connect-src 'self'; frame-ancestors 'none'")
		next.ServeHTTP(w, r)
	})
}

func (s *Server) authed(r *http.Request) bool {
	return s.classify(r) == netLAN || s.validSession(r)
}

func (s *Server) auth(h http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if !s.authed(r) {
			writeJSON(w, http.StatusUnauthorized, map[string]string{"error": "login required"})
			return
		}
		h(w, r)
	}
}

// filesAuth is auth plus a Host check. LAN clients are trusted by IP alone,
// so a DNS-rebinding page opened by someone on the LAN could otherwise read
// files through their browser. Rebinding needs a public hostname, so
// IP-trusted requests must address PiMon by IP or a local name; anything
// else needs a session.
func (s *Server) filesAuth(h http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if !s.filesAllowed(r) {
			writeJSON(w, http.StatusForbidden, map[string]string{"error": "Open PiMon by IP address or local hostname to browse files"})
			return
		}
		h(w, r)
	}
}

func (s *Server) filesAllowed(r *http.Request) bool {
	return s.validSession(r) || (s.classify(r) == netLAN && localHost(r.Host))
}

func localHost(host string) bool {
	if h, _, err := net.SplitHostPort(host); err == nil {
		host = h
	}
	host = strings.TrimSuffix(strings.ToLower(strings.Trim(host, "[]")), ".")
	if host == "" {
		return false
	}
	if net.ParseIP(host) != nil || !strings.Contains(host, ".") {
		return true
	}
	if hn, err := os.Hostname(); err == nil && strings.EqualFold(host, hn) {
		return true
	}
	for _, suf := range []string{".local", ".lan", ".home", ".home.arpa", ".internal", ".localdomain", ".localhost", ".ts.net"} {
		if strings.HasSuffix(host, suf) {
			return true
		}
	}
	return false
}

// mutating requires a custom header, which browsers cannot send cross-origin
// without a CORS preflight (that we never grant) - this blocks CSRF.
func (s *Server) mutating(h http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("X-PiMon") != "1" {
			writeJSON(w, http.StatusForbidden, map[string]string{"error": "missing header"})
			return
		}
		h(w, r)
	}
}

func writeJSON(w http.ResponseWriter, code int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(code)
	json.NewEncoder(w).Encode(v)
}

func readJSON(r *http.Request, v any) error {
	return json.NewDecoder(http.MaxBytesReader(nil, r.Body, 4096)).Decode(v)
}

func (s *Server) handleMe(w http.ResponseWriter, r *http.Request) {
	c := s.classify(r)
	writeJSON(w, 200, map[string]any{
		"net":          map[netClass]string{netLAN: "lan", netTailscale: "tailscale"}[c],
		"authRequired": c == netTailscale,
		"authed":       s.authed(r),
		"mock":         s.mock,
		"files":        s.files != nil && (c != netLAN || s.filesAllowed(r)),
		"upload":       s.files != nil && s.files.upload,
		"https":        s.tls != nil,
		"httpsHost":    s.httpsHost(),
		"version":      version,
	})
}

// httpsHost is the name with a trusted certificate, if any.
func (s *Server) httpsHost() string {
	if s.tls == nil {
		return ""
	}
	return s.tls.domain()
}

func (s *Server) handleLogin(w http.ResponseWriter, r *http.Request) {
	ip, _, _ := net.SplitHostPort(r.RemoteAddr)
	if s.lim.blocked(ip) {
		writeJSON(w, http.StatusTooManyRequests, map[string]string{"error": "Too many attempts. Try again later."})
		return
	}
	var req struct{ User, Pass string }
	if err := readJSON(r, &req); err != nil {
		writeJSON(w, 400, map[string]string{"error": "bad request"})
		return
	}
	userOK := s.cfg.AdminUser != "" && req.User == s.cfg.AdminUser
	passOK := checkPassword(req.Pass, s.cfg.AdminHash)
	if !userOK || !passOK {
		s.lim.fail(ip)
		time.Sleep(400 * time.Millisecond)
		writeJSON(w, http.StatusUnauthorized, map[string]string{"error": "Invalid ID or password"})
		return
	}
	http.SetCookie(w, &http.Cookie{Name: cookieName, Value: s.newSession(req.User), Path: "/", HttpOnly: true,
		SameSite: http.SameSiteStrictMode, MaxAge: int(sessionTTL.Seconds()), Secure: r.TLS != nil})
	writeJSON(w, 200, map[string]bool{"ok": true})
}

func (s *Server) handleLogout(w http.ResponseWriter, r *http.Request) {
	http.SetCookie(w, &http.Cookie{Name: cookieName, Value: "", Path: "/", HttpOnly: true, SameSite: http.SameSiteStrictMode, MaxAge: -1})
	writeJSON(w, 200, map[string]bool{"ok": true})
}

func (s *Server) handleGetSettings(w http.ResponseWriter, r *http.Request) {
	s.setMu.Lock()
	st := s.settings
	s.setMu.Unlock()
	writeJSON(w, 200, st)
}

func (s *Server) handlePutSettings(w http.ResponseWriter, r *http.Request) {
	var st Settings
	if err := readJSON(r, &st); err != nil || !hexColor.MatchString(st.Accent) || !hexColor.MatchString(st.BG) {
		writeJSON(w, 400, map[string]string{"error": "invalid colors"})
		return
	}
	st.Accent, st.BG = strings.ToLower(st.Accent), strings.ToLower(st.BG)
	s.setMu.Lock()
	s.settings = st
	b, _ := json.MarshalIndent(st, "", "  ")
	os.MkdirAll(s.stateDir, 0o755)
	err := os.WriteFile(s.settingsPath(), b, 0o644)
	s.setMu.Unlock()
	if err != nil {
		writeJSON(w, 500, map[string]string{"error": err.Error()})
		return
	}
	writeJSON(w, 200, st)
}

func (s *Server) handleStream(w http.ResponseWriter, r *http.Request) {
	fl, ok := w.(http.Flusher)
	if !ok {
		http.Error(w, "streaming unsupported", 500)
		return
	}
	type sub struct {
		name string
		t    *topic
		ch   chan []byte
	}
	var subs []sub
	for _, n := range strings.Split(r.URL.Query().Get("t"), ",") {
		if t := s.topics[n]; t != nil {
			subs = append(subs, sub{n, t, t.subscribe()})
		}
	}
	defer func() {
		for _, sb := range subs {
			sb.t.unsubscribe(sb.ch)
		}
	}()
	h := w.Header()
	h.Set("Content-Type", "text/event-stream")
	h.Set("Cache-Control", "no-store")
	h.Set("X-Accel-Buffering", "no")
	w.WriteHeader(200)

	for _, sb := range subs {
		if sb.name == "system" {
			b, _ := json.Marshal(s.hist.snapshot())
			fmt.Fprintf(w, "event: history\ndata: %s\n\n", b)
		}
	}
	fl.Flush()

	// Fan-in: one goroutine per subscription forwarding into a single writer.
	type msg struct {
		name string
		b    []byte
	}
	out := make(chan msg, len(subs)+1)
	done := r.Context().Done()
	for _, sb := range subs {
		go func(sb sub) {
			for {
				select {
				case b := <-sb.ch:
					select {
					case out <- msg{sb.name, b}:
					case <-done:
						return
					}
				case <-done:
					return
				}
			}
		}(sb)
	}
	ping := time.NewTicker(25 * time.Second)
	defer ping.Stop()
	for {
		select {
		case m := <-out:
			fmt.Fprintf(w, "event: %s\ndata: %s\n\n", m.name, m.b)
			fl.Flush()
		case <-ping.C:
			fmt.Fprint(w, ": ping\n\n")
			fl.Flush()
		case <-done:
			return
		}
	}
}

var validAction = map[string]bool{"start": true, "stop": true, "restart": true}

func (s *Server) handleDockerAction(w http.ResponseWriter, r *http.Request) {
	var req struct{ ID, Action string }
	if err := readJSON(r, &req); err != nil || !validAction[req.Action] || req.ID == "" {
		writeJSON(w, 400, map[string]string{"error": "bad request"})
		return
	}
	if err := s.prov.DockerAction(req.ID, req.Action); err != nil {
		writeJSON(w, 500, map[string]string{"error": err.Error()})
		return
	}
	s.topics["docker"].refresh()
	writeJSON(w, 200, map[string]bool{"ok": true})
}

func (s *Server) handleSystemdAction(w http.ResponseWriter, r *http.Request) {
	var req struct{ Scope, User, Unit, Action string }
	if err := readJSON(r, &req); err != nil || !validAction[req.Action] || req.Unit == "" {
		writeJSON(w, 400, map[string]string{"error": "bad request"})
		return
	}
	if err := s.prov.SystemdAction(req.Scope, req.User, req.Unit, req.Action); err != nil {
		writeJSON(w, 500, map[string]string{"error": err.Error()})
		return
	}
	s.topics["systemd"].refresh()
	writeJSON(w, 200, map[string]bool{"ok": true})
}

func (s *Server) handleStatic(w http.ResponseWriter, r *http.Request) {
	p := path.Clean(r.URL.Path)
	a := s.assets[p]
	if a == nil || p == "/index.html" {
		a, p = s.assets["/index.html"], "/index.html"
	}
	h := w.Header()
	h.Set("Content-Type", a.ctype)
	h.Set("ETag", a.etag)
	h.Set("Vary", "Accept-Encoding")
	if p == "/index.html" {
		h.Set("Cache-Control", "no-cache")
	} else {
		h.Set("Cache-Control", "public, max-age=300")
	}
	if r.Header.Get("If-None-Match") == a.etag {
		w.WriteHeader(http.StatusNotModified)
		return
	}
	if strings.Contains(r.Header.Get("Accept-Encoding"), "gzip") {
		h.Set("Content-Encoding", "gzip")
		w.Write(a.gz)
		return
	}
	w.Write(a.raw)
}

func logRequests(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if os.Getenv("PIMON_DEBUG") != "" {
			log.Printf("%s %s %s", r.RemoteAddr, r.Method, r.URL.Path)
		}
		next.ServeHTTP(w, r)
	})
}

// sampleIdle keeps the chart history warm while nobody is watching the
// system topic, at a lower rate than the live stream.
func (s *Server) sampleIdle(every time.Duration) {
	for range time.Tick(every) {
		if s.topics["system"].active() {
			continue
		}
		if v, err := s.prov.System(); err == nil {
			s.hist.add(v)
		}
	}
}
