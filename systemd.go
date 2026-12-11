package main

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

// Units whose unit file lives in one of these directories, is a regular file
// (not a symlink/alias) and is not shipped by a package are considered
// "created by the user" and may be started/stopped from PiMon.
var ownedDirs = []string{"/etc/systemd/system", "/usr/local/lib/systemd/system"}

type unitPrev struct {
	t  time.Time
	ns uint64
}

type systemdCollector struct {
	mu      sync.Mutex
	self    string
	dpkg    map[string]bool
	dpkgMod time.Time
	prev    map[string]unitPrev
	owned   map[string]bool
	hasCtl  bool
}

func newSystemdCollector() *systemdCollector {
	c := &systemdCollector{prev: map[string]unitPrev{}, self: selfUnit()}
	_, err := exec.LookPath("systemctl")
	c.hasCtl = err == nil
	return c
}

// selfUnit returns the service PiMon runs in, from its own cgroup.
func selfUnit() string {
	for _, l := range strings.Split(readStr("/proc/self/cgroup"), "\n") {
		if i := strings.LastIndex(l, "/"); i >= 0 && strings.HasSuffix(l, ".service") {
			return l[i+1:]
		}
	}
	return "pimon.service"
}

// packaged returns the set of unit paths shipped by dpkg packages.
func (c *systemdCollector) packaged() map[string]bool {
	st, err := os.Stat("/var/lib/dpkg/info")
	if err != nil {
		return nil
	}
	if c.dpkg != nil && st.ModTime().Equal(c.dpkgMod) {
		return c.dpkg
	}
	set := map[string]bool{}
	lists, _ := filepath.Glob("/var/lib/dpkg/info/*.list")
	for _, l := range lists {
		f, err := os.Open(l)
		if err != nil {
			continue
		}
		sc := bufio.NewScanner(f)
		for sc.Scan() {
			t := sc.Text()
			for _, d := range ownedDirs {
				if strings.HasPrefix(t, d+"/") {
					set[t] = true
				}
			}
		}
		f.Close()
	}
	c.dpkg, c.dpkgMod = set, st.ModTime()
	return set
}

func (c *systemdCollector) ownedUnits() map[string]string {
	pkg := c.packaged()
	out := map[string]string{}
	for _, d := range ownedDirs {
		ents, _ := os.ReadDir(d)
		for _, e := range ents {
			n := e.Name()
			if !e.Type().IsRegular() || !strings.HasSuffix(n, ".service") || strings.HasPrefix(n, "snap.") ||
				strings.HasSuffix(n, "@.service") || pkg[d+"/"+n] || c.isSelf(n) {
				continue
			}
			if _, dup := out[n]; !dup {
				out[n] = d + "/" + n
			}
		}
	}
	return out
}

// isSelf reports whether unit is PiMon's own service. PiMon is never treated
// as a user service, so it can't be stopped from its own UI.
func (c *systemdCollector) isSelf(unit string) bool {
	return unit == c.self || unit == "pimon.service"
}

func systemctl(ctx context.Context, args ...string) ([]byte, error) {
	cmd := exec.CommandContext(ctx, "systemctl", append([]string{"--no-pager"}, args...)...)
	cmd.Env = append(os.Environ(), "SYSTEMD_COLORS=0", "LC_ALL=C")
	out, err := cmd.Output()
	if ee, ok := err.(*exec.ExitError); ok && len(ee.Stderr) > 0 {
		return out, errors.New(strings.TrimSpace(string(ee.Stderr)))
	}
	return out, err
}

func (c *systemdCollector) collect() (*SystemdSnap, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if !c.hasCtl {
		return nil, errors.New("systemctl not found")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	owned := c.ownedUnits()
	snap := &SystemdSnap{User: []Unit{}, System: []Unit{}}

	out, err := systemctl(ctx, "list-units", "--type=service", "--all", "-o", "json")
	if err != nil {
		return nil, fmt.Errorf("list-units: %w", err)
	}
	var list []struct{ Unit, Load, Active, Sub, Description string }
	if err := json.Unmarshal(out, &list); err != nil {
		return nil, fmt.Errorf("list-units: %w", err)
	}
	for _, u := range list {
		if _, ok := owned[u.Unit]; ok || u.Load != "loaded" {
			continue
		}
		snap.System = append(snap.System, Unit{Unit: u.Unit, Desc: u.Description, Load: u.Load, Active: u.Active, Sub: u.Sub, Scope: "system", Self: c.isSelf(u.Unit)})
	}
	sort.Slice(snap.System, func(i, j int) bool {
		return strings.ToLower(snap.System[i].Unit) < strings.ToLower(snap.System[j].Unit)
	})

	names := make([]string, 0, len(owned))
	for n := range owned {
		names = append(names, n)
	}
	sort.Strings(names)
	c.owned = map[string]bool{}
	if len(names) > 0 {
		args := append([]string{"show", "--timestamp=unix", "-p", "Id,Description,LoadState,ActiveState,SubState,UnitFileState,FragmentPath,ActiveEnterTimestamp,MemoryCurrent,CPUUsageNSec", "--"}, names...)
		out, err := systemctl(ctx, args...)
		if err != nil {
			return nil, fmt.Errorf("show: %w", err)
		}
		now := time.Now()
		for _, blk := range strings.Split(strings.TrimSpace(string(out)), "\n\n") {
			p := map[string]string{}
			for _, l := range strings.Split(blk, "\n") {
				if k, v, ok := strings.Cut(l, "="); ok {
					p[k] = v
				}
			}
			id := p["Id"]
			if id == "" {
				continue
			}
			c.owned[id] = true
			u := Unit{Unit: id, Desc: p["Description"], Load: p["LoadState"], Active: p["ActiveState"], Sub: p["SubState"],
				Enabled: p["UnitFileState"], Scope: "system", Owned: true, Path: p["FragmentPath"]}
			if u.Path == "" {
				u.Path = owned[id]
			}
			if u.Active == "active" || u.Active == "reloading" || u.Active == "deactivating" {
				if ts, ok := strings.CutPrefix(p["ActiveEnterTimestamp"], "@"); ok {
					u.Since, _ = strconv.ParseInt(ts, 10, 64)
				}
				if m, err := strconv.ParseUint(p["MemoryCurrent"], 10, 64); err == nil && m < 1<<62 {
					u.Mem = &m
				}
				if ns, err := strconv.ParseUint(p["CPUUsageNSec"], 10, 64); err == nil && ns < 1<<62 {
					if pv, ok := c.prev[id]; ok && ns >= pv.ns {
						if dt := now.Sub(pv.t).Seconds(); dt > 0 {
							u.CPU = float64(ns-pv.ns) / 1e9 / dt * 100
						}
					}
					c.prev[id] = unitPrev{t: now, ns: ns}
				}
			} else {
				delete(c.prev, id)
			}
			snap.User = append(snap.User, u)
		}
	}
	// running first, failed last
	rank := func(u Unit) int {
		switch {
		case u.Active == "active":
			return 1
		case u.Active == "failed":
			return 3
		}
		return 2
	}
	sort.SliceStable(snap.User, func(i, j int) bool { return rank(snap.User[i]) < rank(snap.User[j]) })
	return snap, nil
}

var reUnit = regexp.MustCompile(`^[A-Za-z0-9:_.\\@-]+\.service$`)

func (c *systemdCollector) action(scope, unit, action string) error {
	if scope != "system" {
		return errors.New("unsupported scope")
	}
	if !reUnit.MatchString(unit) {
		return errors.New("invalid unit name")
	}
	c.mu.Lock()
	if c.owned == nil {
		c.mu.Unlock()
		if _, err := c.collect(); err != nil {
			return err
		}
		c.mu.Lock()
	}
	allowed := c.owned[unit] && !c.isSelf(unit)
	c.mu.Unlock()
	if !allowed {
		return errors.New("this service is not controllable from PiMon")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	// --no-block: long-running oneshot units (e.g. backups) would otherwise
	// hold the request open; progress shows up in the stream instead.
	_, err := systemctl(ctx, action, "--no-block", "--", unit)
	return err
}
