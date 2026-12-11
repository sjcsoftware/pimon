package main

import (
	"net/http"
	"os"
	"sort"
	"strings"
	"time"
)

const tailscaleSock = "/var/run/tailscale/tailscaled.sock"

type tailscaleCollector struct{ c *http.Client }

func newTailscaleCollector() *tailscaleCollector {
	return &tailscaleCollector{c: unixClient(tailscaleSock, 5*time.Second)}
}

type tsNode struct {
	HostName     string   `json:"HostName"`
	DNSName      string   `json:"DNSName"`
	OS           string   `json:"OS"`
	UserID       int64    `json:"UserID"`
	TailscaleIPs []string `json:"TailscaleIPs"`
	CurAddr      string   `json:"CurAddr"`
	Relay        string   `json:"Relay"`
	RxBytes      uint64   `json:"RxBytes"`
	TxBytes      uint64   `json:"TxBytes"`
	LastSeen     string   `json:"LastSeen"`
	Online       bool     `json:"Online"`
	Active       bool     `json:"Active"`
	ExitNode     bool     `json:"ExitNode"`
}

func (t *tailscaleCollector) collect() (*TailscaleSnap, error) {
	snap := &TailscaleSnap{Peers: []TSPeer{}}
	if _, err := os.Stat(tailscaleSock); err != nil {
		snap.Error = "Tailscale is not installed or not running"
		return snap, nil
	}
	var st struct {
		Version        string
		BackendState   string
		MagicDNSSuffix string
		CurrentTailnet *struct{ Name string }
		Self           *tsNode
		Peer           map[string]*tsNode
		User           map[string]struct{ LoginName string }
	}
	req, _ := http.NewRequest("GET", "http://local-tailscaled.sock/localapi/v0/status", nil)
	req.Host = "local-tailscaled.sock"
	resp, err := t.c.Do(req)
	if err != nil {
		snap.Error = "cannot reach tailscaled: " + err.Error()
		return snap, nil
	}
	defer resp.Body.Close()
	if err := decodeJSON(resp, &st); err != nil {
		snap.Error = "tailscaled: " + err.Error()
		return snap, nil
	}
	snap.Available = true
	snap.State = st.BackendState
	snap.Version = strings.SplitN(st.Version, "-", 2)[0]
	snap.Tailnet = st.MagicDNSSuffix
	if snap.Tailnet == "" && st.CurrentTailnet != nil {
		snap.Tailnet = st.CurrentTailnet.Name
	}
	conv := func(n *tsNode, self bool) TSPeer {
		p := TSPeer{Name: n.HostName, DNS: strings.TrimSuffix(n.DNSName, "."), IPs: n.TailscaleIPs, OS: n.OS,
			Online: n.Online || self, Active: n.Active, Self: self, Relay: n.Relay, Direct: n.CurAddr != "",
			RX: n.RxBytes, TX: n.TxBytes, ExitNode: n.ExitNode}
		if i := strings.IndexByte(p.DNS, '.'); i > 0 {
			p.Name = p.DNS[:i]
		}
		if p.IPs == nil {
			p.IPs = []string{}
		}
		if u, ok := st.User[itoa64(n.UserID)]; ok {
			p.Owner = u.LoginName
		}
		if ts, err := time.Parse(time.RFC3339Nano, n.LastSeen); err == nil && ts.Year() > 1 {
			p.LastSeen = ts.Unix()
		}
		if p.Online {
			p.LastSeen = time.Now().Unix()
		}
		return p
	}
	if st.Self != nil {
		snap.Peers = append(snap.Peers, conv(st.Self, true))
	}
	for _, n := range st.Peer {
		snap.Peers = append(snap.Peers, conv(n, false))
	}
	sort.SliceStable(snap.Peers, func(i, j int) bool {
		a, b := snap.Peers[i], snap.Peers[j]
		if a.Self != b.Self {
			return a.Self
		}
		if a.Online != b.Online {
			return a.Online
		}
		return a.Name < b.Name
	})
	return snap, nil
}
