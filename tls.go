package main

import (
	"bytes"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"io"
	"log"
	"math/big"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

// HTTPS is served on the same port as HTTP: the first byte of every
// connection tells TLS (0x16, a handshake record) from plain HTTP.
//
// Certificates: when the tailnet has HTTPS enabled, tailscaled hands out a
// real Let's Encrypt certificate for this machine's *.ts.net name. Every
// other name (LAN IP, hostname.local) gets a self-signed certificate that is
// generated once and kept in the state directory.

type tlsManager struct {
	stateDir string
	mu       sync.RWMutex
	self     *tls.Certificate
	ts       *tls.Certificate
	tsDomain string
}

func newTLSManager(stateDir string) (*tlsManager, error) {
	m := &tlsManager{stateDir: stateDir}
	c, err := m.loadSelfSigned()
	if err != nil {
		return nil, err
	}
	m.self = c
	go m.tailscaleLoop()
	return m, nil
}

func (m *tlsManager) config() *tls.Config {
	return &tls.Config{
		MinVersion: tls.VersionTLS12,
		NextProtos: []string{"http/1.1"},
		GetCertificate: func(h *tls.ClientHelloInfo) (*tls.Certificate, error) {
			m.mu.RLock()
			defer m.mu.RUnlock()
			if m.ts != nil && strings.EqualFold(strings.TrimSuffix(h.ServerName, "."), m.tsDomain) {
				return m.ts, nil
			}
			return m.self, nil
		},
	}
}

// trustedHost reports whether host has a publicly trusted certificate, i.e.
// plain-HTTP visits to it can be redirected to HTTPS.
func (m *tlsManager) trustedHost(host string) bool {
	if h, _, err := net.SplitHostPort(host); err == nil {
		host = h
	}
	m.mu.RLock()
	defer m.mu.RUnlock()
	return m.ts != nil && strings.EqualFold(strings.TrimSuffix(host, "."), m.tsDomain)
}

func (m *tlsManager) domain() string {
	m.mu.RLock()
	defer m.mu.RUnlock()
	if m.ts == nil {
		return ""
	}
	return m.tsDomain
}

// ---- self-signed ----

func localNames() ([]string, []net.IP) {
	names := []string{"localhost"}
	if h, err := os.Hostname(); err == nil && h != "" {
		names = append(names, h, h+".local")
	}
	ips := []net.IP{net.IPv4(127, 0, 0, 1), net.IPv6loopback}
	ifs, _ := net.Interfaces()
	for _, ifc := range ifs {
		// container bridges come and go; they would force a new certificate
		if strings.HasPrefix(ifc.Name, "docker") || strings.HasPrefix(ifc.Name, "br-") || strings.HasPrefix(ifc.Name, "veth") ||
			strings.HasPrefix(ifc.Name, "virbr") || strings.HasPrefix(ifc.Name, "cni") || strings.HasPrefix(ifc.Name, "lxc") {
			continue
		}
		addrs, _ := ifc.Addrs()
		for _, a := range addrs {
			if n, ok := a.(*net.IPNet); ok && n.IP.IsGlobalUnicast() {
				ips = append(ips, n.IP)
			}
		}
	}
	return names, ips
}

// certCovers reports whether c is valid for a while yet and names every
// current hostname and global unicast address.
func certCovers(c *x509.Certificate) bool {
	if time.Until(c.NotAfter) < 30*24*time.Hour {
		return false
	}
	names, ips := localNames()
	for _, n := range names {
		if c.VerifyHostname(n) != nil {
			return false
		}
	}
	for _, ip := range ips {
		if c.VerifyHostname(ip.String()) != nil {
			return false
		}
	}
	return true
}

func (m *tlsManager) loadSelfSigned() (*tls.Certificate, error) {
	p := filepath.Join(m.stateDir, "tls-self.pem")
	if raw, err := os.ReadFile(p); err == nil {
		if c, err := tls.X509KeyPair(raw, raw); err == nil {
			if leaf, err := x509.ParseCertificate(c.Certificate[0]); err == nil && certCovers(leaf) {
				return &c, nil
			}
		}
	}
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return nil, err
	}
	serial, _ := rand.Int(rand.Reader, new(big.Int).Lsh(big.NewInt(1), 120))
	names, ips := localNames()
	tmpl := &x509.Certificate{
		SerialNumber: serial,
		Subject:      pkix.Name{CommonName: names[len(names)-1], Organization: []string{"PiMon"}},
		DNSNames:     names,
		IPAddresses:  ips,
		NotBefore:    time.Now().Add(-time.Hour),
		NotAfter:     time.Now().Add(397 * 24 * time.Hour), // Apple rejects longer-lived certs
		KeyUsage:     x509.KeyUsageDigitalSignature,
		ExtKeyUsage:  []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &key.PublicKey, key)
	if err != nil {
		return nil, err
	}
	kder, err := x509.MarshalECPrivateKey(key)
	if err != nil {
		return nil, err
	}
	var buf bytes.Buffer
	pem.Encode(&buf, &pem.Block{Type: "CERTIFICATE", Bytes: der})
	pem.Encode(&buf, &pem.Block{Type: "EC PRIVATE KEY", Bytes: kder})
	if err := os.WriteFile(p, buf.Bytes(), 0o600); err != nil {
		log.Printf("tls: cannot save %s: %v", p, err)
	}
	c, err := tls.X509KeyPair(buf.Bytes(), buf.Bytes())
	return &c, err
}

// ---- tailscale ----

func (m *tlsManager) tailscaleLoop() {
	for {
		wait := 12 * time.Hour
		if err := m.fetchTailscale(); err != nil {
			if !errors.Is(err, errNoTSCert) {
				log.Printf("tls: tailscale certificate: %v", err)
			}
			wait = 15 * time.Minute
		}
		time.Sleep(wait)
	}
}

var errNoTSCert = errors.New("tailnet has no HTTPS certificates")

func (m *tlsManager) fetchTailscale() error {
	if _, err := os.Stat(tailscaleSock); err != nil {
		return errNoTSCert
	}
	c := unixClient(tailscaleSock, 3*time.Minute) // issuing a new certificate can take a while
	var st struct{ CertDomains []string }
	req, _ := http.NewRequest("GET", "http://local-tailscaled.sock/localapi/v0/status?peers=false", nil)
	req.Host = "local-tailscaled.sock"
	resp, err := c.Do(req)
	if err != nil {
		return err
	}
	err = json.NewDecoder(resp.Body).Decode(&st)
	resp.Body.Close()
	if err != nil {
		return err
	}
	if len(st.CertDomains) == 0 {
		return errNoTSCert
	}
	domain := st.CertDomains[0]
	req, _ = http.NewRequest("GET", "http://local-tailscaled.sock/localapi/v0/cert/"+domain+"?type=pair", nil)
	req.Host = "local-tailscaled.sock"
	resp, err = c.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		return err
	}
	if resp.StatusCode != 200 {
		return fmt.Errorf("tailscaled: %s", strings.TrimSpace(string(raw)))
	}
	cert, err := tls.X509KeyPair(raw, raw)
	if err != nil {
		return err
	}
	m.mu.Lock()
	first := m.ts == nil
	m.ts, m.tsDomain = &cert, domain
	m.mu.Unlock()
	if first {
		log.Printf("tls: using Tailscale certificate for %s", domain)
	}
	return nil
}

// ---- listener ----

// sniffListener hands out *tls.Conn for TLS connections (so net/http fills in
// r.TLS) and plain connections otherwise. Sniffing happens off the accept
// loop so a silent client cannot stall other connections.
type sniffListener struct {
	net.Listener
	cfg  *tls.Config
	ch   chan net.Conn
	errc chan error
	done chan struct{}
	once sync.Once
}

func newSniffListener(l net.Listener, cfg *tls.Config) *sniffListener {
	s := &sniffListener{Listener: l, cfg: cfg, ch: make(chan net.Conn), errc: make(chan error, 1), done: make(chan struct{})}
	go s.loop()
	return s
}

func (s *sniffListener) loop() {
	for {
		c, err := s.Listener.Accept()
		if err != nil {
			var ne net.Error
			if errors.As(err, &ne) && ne.Timeout() {
				time.Sleep(50 * time.Millisecond)
				continue
			}
			s.errc <- err
			return
		}
		go s.sniff(c)
	}
}

func (s *sniffListener) sniff(c net.Conn) {
	c.SetReadDeadline(time.Now().Add(10 * time.Second))
	b := make([]byte, 1)
	n, err := c.Read(b)
	c.SetReadDeadline(time.Time{})
	if err != nil || n == 0 {
		c.Close()
		return
	}
	var out net.Conn = &prefixConn{Conn: c, pre: b[:n]}
	if b[0] == 0x16 {
		out = tls.Server(out, s.cfg)
	}
	select {
	case s.ch <- out:
	case <-s.done:
		c.Close()
	}
}

func (s *sniffListener) Accept() (net.Conn, error) {
	select {
	case c := <-s.ch:
		return c, nil
	case err := <-s.errc:
		return nil, err
	case <-s.done:
		return nil, net.ErrClosed
	}
}

func (s *sniffListener) Close() error {
	s.once.Do(func() { close(s.done) })
	return s.Listener.Close()
}

type prefixConn struct {
	net.Conn
	pre []byte
}

func (c *prefixConn) Read(p []byte) (int, error) {
	if len(c.pre) > 0 {
		n := copy(p, c.pre)
		c.pre = c.pre[n:]
		return n, nil
	}
	return c.Conn.Read(p)
}
