package main

import (
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"
)

// Config holds credentials and is stored outside the repository
// (default /var/lib/pimon/config.json, mode 0600).
type Config struct {
	AdminUser     string `json:"admin_user"`
	AdminHash     string `json:"admin_hash"`
	SessionSecret string `json:"session_secret"`
}

const pbkdf2Iter = 120000

func pbkdf2SHA256(password, salt []byte, iter, keyLen int) []byte {
	prf := hmac.New(sha256.New, password)
	hLen := prf.Size()
	blocks := (keyLen + hLen - 1) / hLen
	out := make([]byte, 0, blocks*hLen)
	buf := make([]byte, 4)
	for b := 1; b <= blocks; b++ {
		buf[0], buf[1], buf[2], buf[3] = byte(b>>24), byte(b>>16), byte(b>>8), byte(b)
		prf.Reset()
		prf.Write(salt)
		prf.Write(buf)
		u := prf.Sum(nil)
		t := append([]byte(nil), u...)
		for i := 1; i < iter; i++ {
			prf.Reset()
			prf.Write(u)
			u = prf.Sum(u[:0])
			for j := range t {
				t[j] ^= u[j]
			}
		}
		out = append(out, t...)
	}
	return out[:keyLen]
}

func hashPassword(pw string) string {
	salt := make([]byte, 16)
	rand.Read(salt)
	dk := pbkdf2SHA256([]byte(pw), salt, pbkdf2Iter, 32)
	return fmt.Sprintf("pbkdf2-sha256$%d$%s$%s", pbkdf2Iter, hex.EncodeToString(salt), hex.EncodeToString(dk))
}

func checkPassword(pw, encoded string) bool {
	p := strings.Split(encoded, "$")
	if len(p) != 4 || p[0] != "pbkdf2-sha256" {
		return false
	}
	iter, err := strconv.Atoi(p[1])
	if err != nil || iter < 1 {
		return false
	}
	salt, err1 := hex.DecodeString(p[2])
	want, err2 := hex.DecodeString(p[3])
	if err1 != nil || err2 != nil {
		return false
	}
	return subtle.ConstantTimeCompare(pbkdf2SHA256([]byte(pw), salt, iter, len(want)), want) == 1
}

func loadConfig(path string) (*Config, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	var c Config
	if err := json.Unmarshal(b, &c); err != nil {
		return nil, err
	}
	if c.SessionSecret == "" {
		return nil, errors.New("config: missing session_secret")
	}
	return &c, nil
}

func saveConfig(path string, c *Config) error {
	if c.SessionSecret == "" {
		s := make([]byte, 32)
		rand.Read(s)
		c.SessionSecret = hex.EncodeToString(s)
	}
	b, _ := json.MarshalIndent(c, "", "  ")
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, b, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}

// ---- sessions ----

const cookieName = "pimon_session"
const sessionTTL = 30 * 24 * time.Hour

func (s *Server) sign(payload string) string {
	m := hmac.New(sha256.New, []byte(s.cfg.SessionSecret))
	m.Write([]byte(payload))
	return base64.RawURLEncoding.EncodeToString(m.Sum(nil))
}

func (s *Server) newSession(user string) string {
	payload := base64.RawURLEncoding.EncodeToString([]byte(fmt.Sprintf("%s|%d", user, time.Now().Add(sessionTTL).Unix())))
	return payload + "." + s.sign(payload)
}

func (s *Server) validSession(r *http.Request) bool {
	c, err := r.Cookie(cookieName)
	if err != nil {
		return false
	}
	payload, sig, ok := strings.Cut(c.Value, ".")
	if !ok || !hmac.Equal([]byte(sig), []byte(s.sign(payload))) {
		return false
	}
	raw, err := base64.RawURLEncoding.DecodeString(payload)
	if err != nil {
		return false
	}
	user, exp, ok := strings.Cut(string(raw), "|")
	if !ok || user != s.cfg.AdminUser {
		return false
	}
	e, err := strconv.ParseInt(exp, 10, 64)
	return err == nil && time.Now().Unix() < e
}

// ---- login throttling ----

type limiter struct {
	mu   sync.Mutex
	hits map[string][]time.Time
}

func (l *limiter) blocked(ip string) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	cut := time.Now().Add(-10 * time.Minute)
	h := l.hits[ip][:0]
	for _, t := range l.hits[ip] {
		if t.After(cut) {
			h = append(h, t)
		}
	}
	l.hits[ip] = h
	return len(h) >= 8
}

func (l *limiter) fail(ip string) {
	l.mu.Lock()
	l.hits[ip] = append(l.hits[ip], time.Now())
	l.mu.Unlock()
}

// ---- network classification ----

type netClass int

const (
	netDenied netClass = iota
	netLAN
	netTailscale
)

var (
	tsV4 = mustCIDR("100.64.0.0/10")
	tsV6 = mustCIDR("fd7a:115c:a1e0::/48")
)

func mustCIDR(s string) *net.IPNet {
	_, n, err := net.ParseCIDR(s)
	if err != nil {
		panic(err)
	}
	return n
}

type lanNets struct {
	mu   sync.Mutex
	nets []*net.IPNet
	at   time.Time
}

// get returns the subnets of physical interfaces (ethernet / wifi). Docker
// bridges, veths and the tailscale interface are deliberately excluded.
func (l *lanNets) get() []*net.IPNet {
	l.mu.Lock()
	defer l.mu.Unlock()
	if time.Since(l.at) < 30*time.Second {
		return l.nets
	}
	l.nets = nil
	ifs, _ := net.Interfaces()
	for _, ifc := range ifs {
		n := ifc.Name
		if ifc.Flags&net.FlagLoopback != 0 || strings.HasPrefix(n, "docker") || strings.HasPrefix(n, "br-") ||
			strings.HasPrefix(n, "veth") || strings.HasPrefix(n, "tailscale") || strings.HasPrefix(n, "virbr") ||
			strings.HasPrefix(n, "cni") || strings.HasPrefix(n, "flannel") || strings.HasPrefix(n, "tun") || strings.HasPrefix(n, "wg") {
			continue
		}
		addrs, _ := ifc.Addrs()
		for _, a := range addrs {
			if ipn, ok := a.(*net.IPNet); ok && !ipn.IP.IsLinkLocalUnicast() {
				l.nets = append(l.nets, ipn)
			}
		}
	}
	l.at = time.Now()
	return l.nets
}

func (s *Server) classify(r *http.Request) netClass {
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		return netDenied
	}
	ip := net.ParseIP(host)
	if ip == nil {
		return netDenied
	}
	if v4 := ip.To4(); v4 != nil {
		ip = v4
	}
	switch {
	case ip.IsLoopback():
		return netLAN
	case tsV4.Contains(ip) || tsV6.Contains(ip):
		return netTailscale
	}
	for _, n := range s.lan.get() {
		if n.Contains(ip) {
			return netLAN
		}
	}
	return netDenied
}
