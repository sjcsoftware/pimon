package main

// Snapshot types shared by the real and mock providers. Field names are kept
// short because they are streamed to the browser every second.

type HostInfo struct {
	Hostname string     `json:"hostname"`
	Model    string     `json:"model"`
	OS       string     `json:"os"`
	Kernel   string     `json:"kernel"`
	Arch     string     `json:"arch"`
	Uptime   float64    `json:"uptime"`
	Load     [3]float64 `json:"load"`
}

type CPUInfo struct {
	Usage   float64   `json:"usage"`
	Cores   []float64 `json:"cores"`
	Temp    *float64  `json:"temp"`
	Freq    float64   `json:"freq"`
	FreqMax float64   `json:"freqMax"`
	Fan     *float64  `json:"fan"`
	Model   string    `json:"model"`
}

type GPUInfo struct {
	Name      string   `json:"name"`
	Usage     *float64 `json:"usage"`
	Temp      *float64 `json:"temp"`
	Power     *float64 `json:"power"`
	VRAMUsed  *float64 `json:"vramUsed"`
	VRAMTotal *float64 `json:"vramTotal"`
}

type MemInfo struct {
	Total     uint64 `json:"total"`
	Used      uint64 `json:"used"`
	Available uint64 `json:"available"`
	Cached    uint64 `json:"cached"`
	SwapTotal uint64 `json:"swapTotal"`
	SwapUsed  uint64 `json:"swapUsed"`
}

type NetIface struct {
	Name    string  `json:"name"`
	RX      float64 `json:"rx"`
	TX      float64 `json:"tx"`
	RXTotal uint64  `json:"rxTotal"`
	TXTotal uint64  `json:"txTotal"`
}

type NetInfo struct {
	RX     float64    `json:"rx"`
	TX     float64    `json:"tx"`
	Ifaces []NetIface `json:"ifaces"`
}

type DiskInfo struct {
	Name  string   `json:"name"`
	Model string   `json:"model"`
	Size  uint64   `json:"size"`
	Temp  *float64 `json:"temp"`
	Read  float64  `json:"read"`
	Write float64  `json:"write"`
}

type FSInfo struct {
	Mount string `json:"mount"`
	Dev   string `json:"dev"`
	Type  string `json:"type"`
	Total uint64 `json:"total"`
	Used  uint64 `json:"used"`
}

type SystemSnap struct {
	T     int64      `json:"t"`
	Host  HostInfo   `json:"host"`
	CPU   CPUInfo    `json:"cpu"`
	GPU   *GPUInfo   `json:"gpu"`
	Mem   MemInfo    `json:"mem"`
	Net   NetInfo    `json:"net"`
	Disks []DiskInfo `json:"disks"`
	FS    []FSInfo   `json:"fs"`
}

type Container struct {
	ID       string   `json:"id"`
	Name     string   `json:"name"`
	Image    string   `json:"image"`
	State    string   `json:"state"`
	Status   string   `json:"status"`
	Health   string   `json:"health"`
	Project  string   `json:"project"`
	Created  int64    `json:"created"`
	Started  int64    `json:"started"`
	CPU      float64  `json:"cpu"`
	Mem      uint64   `json:"mem"`
	MemLimit uint64   `json:"memLimit"`
	NetRX    float64  `json:"netRx"`
	NetTX    float64  `json:"netTx"`
	Ports    []string `json:"ports"`
}

type DockerSnap struct {
	Available  bool        `json:"available"`
	Error      string      `json:"error,omitempty"`
	Version    string      `json:"version"`
	Containers []Container `json:"containers"`
}

type Unit struct {
	Unit    string  `json:"unit"`
	Desc    string  `json:"desc"`
	Load    string  `json:"load"`
	Active  string  `json:"active"`
	Sub     string  `json:"sub"`
	Enabled string  `json:"enabled,omitempty"`
	Scope   string  `json:"scope"`          // "system" or "user" (systemd --user manager)
	User    string  `json:"user,omitempty"` // account whose --user manager runs it (scope "user")
	Owned   bool    `json:"owned"`          // created by the user (controllable)
	Self    bool    `json:"self,omitempty"` // PiMon itself
	Mem     *uint64 `json:"mem,omitempty"`
	CPU     float64 `json:"cpu,omitempty"`
	Since   int64   `json:"since,omitempty"`
	Path    string  `json:"path,omitempty"`
}

type SystemdSnap struct {
	User   []Unit `json:"user"`
	System []Unit `json:"system"`
}

type TSPeer struct {
	Name     string   `json:"name"`
	DNS      string   `json:"dns"`
	IPs      []string `json:"ips"`
	OS       string   `json:"os"`
	Online   bool     `json:"online"`
	Active   bool     `json:"active"`
	Self     bool     `json:"self"`
	LastSeen int64    `json:"lastSeen"`
	Relay    string   `json:"relay"`
	Direct   bool     `json:"direct"`
	RX       uint64   `json:"rx"`
	TX       uint64   `json:"tx"`
	ExitNode bool     `json:"exitNode"`
	Owner    string   `json:"owner"`
}

type TailscaleSnap struct {
	Available bool     `json:"available"`
	Error     string   `json:"error,omitempty"`
	State     string   `json:"state"`
	Tailnet   string   `json:"tailnet"`
	Version   string   `json:"version"`
	Peers     []TSPeer `json:"peers"`
}

type Provider interface {
	System() (*SystemSnap, error)
	Docker() (*DockerSnap, error)
	Systemd() (*SystemdSnap, error)
	Tailscale() (*TailscaleSnap, error)
	DockerAction(id, action string) error
	SystemdAction(scope, user, unit, action string) error
}
