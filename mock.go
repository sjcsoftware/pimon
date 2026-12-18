package main

import (
	"fmt"
	"math"
	"math/rand"
	"sync"
	"time"
)

// mockProvider generates plausible, smoothly varying data for UI development.
type mockProvider struct {
	mu      sync.Mutex
	start   time.Time
	cpu     []float64
	mem     float64
	rx, tx  float64
	rd, wr  float64
	temp    float64
	ctr     []Container
	units   []Unit
	sysUnit []Unit
}

func walk(v, min, max, step float64) float64 {
	v += (rand.Float64()*2 - 1) * step
	return math.Max(min, math.Min(max, v))
}

func fp(v float64) *float64 { return &v }

func newMockProvider() *mockProvider {
	now := time.Now().Unix()
	m := &mockProvider{start: time.Now().Add(-73 * time.Hour), cpu: []float64{12, 8, 21, 6}, mem: 3.1e9, temp: 52}
	m.ctr = []Container{
		{ID: "a01d9c3ed513", Name: "jellyfin", Image: "jellyfin/jellyfin:latest", State: "running", Health: "healthy", Project: "media", Created: now - 86400*12, Started: now - 3*3600, Ports: []string{"8096:8096/tcp"}, Mem: 412e6, MemLimit: 8e9},
		{ID: "c8a5a034f7e9", Name: "n8n", Image: "docker.n8n.io/n8nio/n8n:latest", State: "running", Project: "automation", Created: now - 86400*30, Started: now - 3*3600, Ports: []string{"5678:5678/tcp"}, Mem: 268e6, MemLimit: 8e9},
		{ID: "cec88d985b6f", Name: "gitea", Image: "gitea/gitea:1.22", State: "running", Health: "healthy", Project: "gitea", Created: now - 86400*2, Started: now - 3*3600, Ports: []string{"3000:3000/tcp", "127.0.0.1:2222:22/tcp"}, Mem: 655e6, MemLimit: 8e9},
		{ID: "77be01a2c3d4", Name: "pihole", Image: "pihole/pihole:2026.09.0", State: "exited", Status: "Exited (0) 2 days ago", Project: "", Created: now - 86400*90, Ports: []string{}, MemLimit: 8e9},
		{ID: "19f0e2d3c4b5", Name: "homeassistant", Image: "ghcr.io/home-assistant/home-assistant:stable", State: "exited", Status: "Exited (137) 5 days ago", Project: "home", Created: now - 86400*60, Ports: []string{}, MemLimit: 8e9},
	}
	mk := func(u, d, a, s, en, path string, owned bool) Unit {
		x := Unit{Unit: u, Desc: d, Load: "loaded", Active: a, Sub: s, Enabled: en, Scope: "system", Owned: owned, Path: path}
		if a == "active" {
			x.Since = now - int64(rand.Intn(200000)+3600)
			mem := uint64(rand.Intn(300e6) + 5e6)
			x.Mem = &mem
		}
		return x
	}
	m.units = []Unit{
		mk("gameserver.service", "Multiplayer game server", "active", "running", "enabled", "/etc/systemd/system/gameserver.service", true),
		mk("minecraft.service", "Minecraft Server", "inactive", "dead", "disabled", "/etc/systemd/system/minecraft.service", true),
		mk("db-backup.service", "Database backup", "inactive", "dead", "static", "/etc/systemd/system/db-backup.service", true),
		mk("nightly-backup.service", "Nightly offsite backup", "inactive", "dead", "static", "/etc/systemd/system/nightly-backup.service", true),
		mk("backup-retention.service", "Backup retention", "failed", "failed", "static", "/etc/systemd/system/backup-retention.service", true),
	}
	cloud := mk("cloud-backup.service", "Pull-only backup of a GitHub repo into rotating zips", "inactive", "dead", "timer", "/home/pi/.config/systemd/user/cloud-backup.service", true)
	cloud.Scope, cloud.User = "user", "pi"
	m.units = append(m.units, cloud)
	sys := [][4]string{
		{"accounts-daemon.service", "Accounts Service", "active", "running"},
		{"avahi-daemon.service", "Avahi mDNS/DNS-SD Stack", "active", "running"},
		{"bluetooth.service", "Bluetooth service", "active", "running"},
		{"containerd.service", "containerd container runtime", "active", "running"},
		{"cron.service", "Regular background program processing daemon", "active", "running"},
		{"dbus.service", "D-Bus System Message Bus", "active", "running"},
		{"docker.service", "Docker Application Container Engine", "active", "running"},
		{"fwupd.service", "Firmware update daemon", "active", "running"},
		{"gdm.service", "GNOME Display Manager", "active", "running"},
		{"ModemManager.service", "Modem Manager", "active", "running"},
		{"NetworkManager.service", "Network Manager", "active", "running"},
		{"pimon.service", "PiMon system monitor", "active", "running"},
		{"polkit.service", "Authorization Manager", "active", "running"},
		{"rsyslog.service", "System Logging Service", "active", "running"},
		{"snapd.service", "Snap Daemon", "active", "running"},
		{"ssh.service", "OpenBSD Secure Shell server", "active", "running"},
		{"systemd-journald.service", "Journal Service", "active", "running"},
		{"systemd-logind.service", "User Login Management", "active", "running"},
		{"systemd-oomd.service", "Userspace Out-Of-Memory (OOM) Killer", "active", "running"},
		{"systemd-resolved.service", "Network Name Resolution", "active", "running"},
		{"systemd-timesyncd.service", "Network Time Synchronization", "active", "running"},
		{"systemd-udevd.service", "Rule-based Manager for Device Events and Files", "active", "running"},
		{"tailscaled.service", "Tailscale node agent", "active", "running"},
		{"udisks2.service", "Disk Manager", "active", "running"},
		{"apt-daily.service", "Daily apt download activities", "inactive", "dead"},
		{"fstrim.service", "Discard unused blocks on filesystems", "inactive", "dead"},
		{"logrotate.service", "Rotate log files", "inactive", "dead"},
		{"systemd-networkd-wait-online.service", "Wait for Network to be Configured", "failed", "failed"},
	}
	for _, s := range sys {
		m.sysUnit = append(m.sysUnit, Unit{Unit: s[0], Desc: s[1], Load: "loaded", Active: s[2], Sub: s[3], Scope: "system", Self: s[0] == "pimon.service"})
	}
	return m
}

func (m *mockProvider) System() (*SystemSnap, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	var sum float64
	for i := range m.cpu {
		m.cpu[i] = walk(m.cpu[i], 1, 96, 7)
		sum += m.cpu[i]
	}
	usage := sum / float64(len(m.cpu))
	m.mem = walk(m.mem, 2.6e9, 3.8e9, 4e7)
	m.rx = walk(m.rx, 2e3, 9e6, 6e5)
	m.tx = walk(m.tx, 1e3, 3e6, 2e5)
	m.rd = walk(m.rd, 0, 40e6, 3e6)
	m.wr = walk(m.wr, 0, 25e6, 2e6)
	m.temp = walk(m.temp+(40+usage*0.35-m.temp)*0.1, 38, 85, 0.6)
	freq := 1500 + usage/100*900
	if usage < 10 {
		freq = 1500
	}
	cores := append([]float64(nil), m.cpu...)
	return &SystemSnap{
		T: time.Now().UnixMilli(),
		Host: HostInfo{Hostname: "raspberrypi", Model: "Raspberry Pi 5", OS: "Ubuntu 24.04.5 LTS",
			Kernel: "6.8.0-1068-raspi", Arch: "aarch64", Uptime: time.Since(m.start).Seconds(),
			Load: [3]float64{usage / 25, usage / 28, usage / 30}},
		CPU: CPUInfo{Usage: usage, Cores: cores, Temp: fp(m.temp), Freq: math.Round(freq/100) * 100, FreqMax: 2400,
			Fan: fp(math.Round(2000 + (m.temp-45)*90)), Model: "Cortex-A76 × 4"},
		GPU: &GPUInfo{Name: "Mock GPU (hidden on the Pi)", Usage: fp(usage * 0.6), Temp: fp(m.temp - 4), Power: fp(4 + usage*0.08), VRAMUsed: fp(1.2e9), VRAMTotal: fp(4e9)},
		Mem: MemInfo{Total: 8.2e9, Used: uint64(m.mem), Available: uint64(8.2e9 - m.mem), Cached: 4.1e9, SwapTotal: 1.07e9, SwapUsed: 210e6},
		Net: NetInfo{RX: m.rx, TX: m.tx, Ifaces: []NetIface{
			{Name: "eth0", RX: m.rx * 0.85, TX: m.tx * 0.8, RXTotal: 412e9, TXTotal: 96e9},
			{Name: "tailscale0", RX: m.rx * 0.15, TX: m.tx * 0.2, RXTotal: 18e9, TXTotal: 31e9},
		}},
		Disks: []DiskInfo{{Name: "nvme0n1", Model: "CLOUD M.2 NVMe 512GB", Size: 512e9, Temp: fp(m.temp - 7), Read: m.rd, Write: m.wr}},
		FS: []FSInfo{
			{Mount: "/", Dev: "nvme0n1p2", Type: "ext4", Total: 469e9, Used: 187e9},
			{Mount: "/boot/firmware", Dev: "nvme0n1p1", Type: "vfat", Total: 268e6, Used: 92e6},
		},
	}, nil
}

func (m *mockProvider) Docker() (*DockerSnap, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := &DockerSnap{Available: true, Version: "28.5.1"}
	now := time.Now().Unix()
	for i := range m.ctr {
		c := &m.ctr[i]
		if c.State == "running" {
			c.CPU = walk(c.CPU, 0.1, 60, 3)
			c.Mem = uint64(walk(float64(c.Mem), 30e6, 1.5e9, 8e6))
			c.NetRX = walk(c.NetRX, 0, 4e6, 2e5)
			c.NetTX = walk(c.NetTX, 0, 2e6, 1e5)
			up := time.Duration(now-c.Started) * time.Second
			c.Status = fmt.Sprintf("Up %s", humanDur(up))
			if c.Health != "" {
				c.Status += " (" + c.Health + ")"
			}
		} else {
			c.CPU, c.Mem, c.NetRX, c.NetTX = 0, 0, 0, 0
		}
		out.Containers = append(out.Containers, *c)
	}
	return out, nil
}

func humanDur(d time.Duration) string {
	switch {
	case d < time.Minute:
		return "a few seconds"
	case d < time.Hour:
		return fmt.Sprintf("%d minutes", int(d.Minutes()))
	case d < 48*time.Hour:
		return fmt.Sprintf("%d hours", int(d.Hours()))
	default:
		return fmt.Sprintf("%d days", int(d.Hours()/24))
	}
}

func (m *mockProvider) DockerAction(id, action string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	time.Sleep(600 * time.Millisecond)
	for i := range m.ctr {
		c := &m.ctr[i]
		if c.ID != id {
			continue
		}
		switch action {
		case "start", "restart":
			c.State, c.Started = "running", time.Now().Unix()
			c.Mem = 80e6
		case "stop":
			c.State, c.Status = "exited", "Exited (0) a few seconds ago"
		}
		return nil
	}
	return fmt.Errorf("no such container")
}

func (m *mockProvider) Systemd() (*SystemdSnap, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	for i := range m.units {
		u := &m.units[i]
		if u.Active == "active" && u.Mem != nil {
			v := uint64(walk(float64(*u.Mem), 4e6, 900e6, 2e6))
			u.Mem = &v
			u.CPU = walk(u.CPU, 0, 25, 1.5)
		}
	}
	return &SystemdSnap{User: append([]Unit(nil), m.units...), System: append([]Unit(nil), m.sysUnit...)}, nil
}

func (m *mockProvider) SystemdAction(scope, user, unit, action string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	time.Sleep(500 * time.Millisecond)
	for i := range m.units {
		u := &m.units[i]
		if u.Unit != unit || u.Scope != scope || u.User != user {
			continue
		}
		if u.Self {
			return fmt.Errorf("refusing to control PiMon itself")
		}
		switch action {
		case "start", "restart":
			u.Active, u.Sub, u.Since = "active", "running", time.Now().Unix()
			mem := uint64(40e6)
			u.Mem = &mem
		case "stop":
			u.Active, u.Sub, u.Mem, u.CPU, u.Since = "inactive", "dead", nil, 0, 0
		}
		return nil
	}
	return fmt.Errorf("unit not controllable")
}

func (m *mockProvider) Tailscale() (*TailscaleSnap, error) {
	now := time.Now().Unix()
	return &TailscaleSnap{Available: true, State: "Running", Tailnet: "example.ts.net", Version: "1.90.6", Peers: []TSPeer{
		{Name: "raspberrypi", DNS: "raspberrypi.example.ts.net", IPs: []string{"100.101.102.10", "fd7a:115c:a1e0::1"}, OS: "linux", Online: true, Self: true, Owner: "user@"},
		{Name: "workstation", DNS: "workstation.example.ts.net", IPs: []string{"100.101.102.11"}, OS: "linux", Online: true, Active: true, Direct: true, RX: 1.2e9, TX: 380e6, Owner: "user@", LastSeen: now},
		{Name: "laptop", DNS: "laptop.example.ts.net", IPs: []string{"100.101.102.12"}, OS: "macOS", Online: true, Active: true, Relay: "tok", RX: 92520, TX: 15668, Owner: "user@", LastSeen: now},
		{Name: "phone", DNS: "phone.example.ts.net", IPs: []string{"100.101.102.13"}, OS: "iOS", Online: true, Owner: "user@", LastSeen: now},
		{Name: "old-thinkpad", DNS: "old-thinkpad.example.ts.net", IPs: []string{"100.101.102.14"}, OS: "linux", Online: false, LastSeen: now - 3600, Owner: "user@"},
		{Name: "gaming-pc", DNS: "gaming-pc.example.ts.net", IPs: []string{"100.101.102.15"}, OS: "windows", Online: false, LastSeen: now - 17*86400, Owner: "user@"},
		{Name: "tablet", DNS: "tablet.example.ts.net", IPs: []string{"100.101.102.16"}, OS: "android", Online: false, LastSeen: now - 3*86400, Owner: "user@"},
	}}, nil
}

// prefillHistory seeds the chart history so mock charts look like a running system.
func (s *Server) prefillHistory(n int) {
	now := time.Now().UnixMilli()
	for i := n; i > 0; i-- {
		if v, err := s.prov.System(); err == nil {
			v.T = now - int64(i)*1000
			s.hist.add(v)
		}
	}
}
