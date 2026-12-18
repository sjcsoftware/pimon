package main

// realProvider reads live data from /proc, /sys, cgroups, the Docker Engine
// socket, systemd and tailscaled.
type realProvider struct {
	sys *sysCollector
	dk  *dockerCollector
	sd  *systemdCollector
	ts  *tailscaleCollector
}

func newRealProvider() *realProvider {
	return &realProvider{sys: newSysCollector(), dk: newDockerCollector(), sd: newSystemdCollector(), ts: newTailscaleCollector()}
}

func (p *realProvider) System() (*SystemSnap, error)         { return p.sys.collect() }
func (p *realProvider) Docker() (*DockerSnap, error)         { return p.dk.collect() }
func (p *realProvider) Systemd() (*SystemdSnap, error)       { return p.sd.collect() }
func (p *realProvider) Tailscale() (*TailscaleSnap, error)   { return p.ts.collect() }
func (p *realProvider) DockerAction(id, action string) error { return p.dk.action(id, action) }
func (p *realProvider) SystemdAction(scope, user, unit, action string) error {
	return p.sd.action(scope, user, unit, action)
}
