package main

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"syscall"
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
	userErr map[string]string // last error logged per user, so a broken manager logs once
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
	return runCtl(exec.CommandContext(ctx, "systemctl", append([]string{"--no-pager"}, args...)...), os.Environ())
}

func runCtl(cmd *exec.Cmd, env []string) ([]byte, error) {
	cmd.Env = append(env, "SYSTEMD_COLORS=0", "LC_ALL=C")
	out, err := cmd.Output()
	if ee, ok := err.(*exec.ExitError); ok && len(ee.Stderr) > 0 {
		return out, errors.New(strings.TrimSpace(string(ee.Stderr)))
	}
	return out, err
}

// loginUser is an account whose own service manager (systemd --user) may run
// units it wrote itself in ~/.config/systemd/user.
type loginUser struct {
	name, home string
	uid, gid   int
}

// userctl runs `systemctl --user` against u's service manager. PiMon runs as
// root, so it drops to u's uid for the call: the user bus only talks to its owner.
func userctl(ctx context.Context, u loginUser, args ...string) ([]byte, error) {
	cmd := exec.CommandContext(ctx, "systemctl", append([]string{"--user", "--no-pager"}, args...)...)
	if os.Getuid() != u.uid {
		cmd.SysProcAttr = &syscall.SysProcAttr{Credential: &syscall.Credential{Uid: uint32(u.uid), Gid: uint32(u.gid)}}
	}
	rt := "/run/user/" + strconv.Itoa(u.uid)
	return runCtl(cmd, []string{"PATH=" + os.Getenv("PATH"), "HOME=" + u.home, "USER=" + u.name, "LOGNAME=" + u.name,
		"XDG_RUNTIME_DIR=" + rt, "DBUS_SESSION_BUS_ADDRESS=unix:path=" + rt + "/bus"})
}

// loginUsers lists regular accounts (uid 1000-59999) from /etc/passwd whose
// service manager is running right now (logged in, or lingering).
func loginUsers() []loginUser {
	var out []loginUser
	for _, l := range strings.Split(readStr("/etc/passwd"), "\n") {
		f := strings.Split(l, ":")
		if len(f) < 7 {
			continue
		}
		uid, err1 := strconv.Atoi(f[2])
		gid, err2 := strconv.Atoi(f[3])
		if err1 != nil || err2 != nil || uid < 1000 || uid >= 60000 || f[5] == "" {
			continue
		}
		if _, err := os.Stat("/run/user/" + f[2] + "/systemd/private"); err != nil {
			continue
		}
		out = append(out, loginUser{name: f[0], home: f[5], uid: uid, gid: gid})
	}
	return out
}

// userOwnedUnits returns the services u wrote in ~/.config/systemd/user
// (regular files only: links into packaged units are not "theirs").
func userOwnedUnits(u loginUser) map[string]string {
	d := filepath.Join(u.home, ".config/systemd/user")
	out := map[string]string{}
	ents, _ := os.ReadDir(d)
	for _, e := range ents {
		n := e.Name()
		if e.Type().IsRegular() && strings.HasSuffix(n, ".service") && !strings.HasSuffix(n, "@.service") && !strings.HasPrefix(n, "snap.") {
			out[n] = d + "/" + n
		}
	}
	return out
}

const showProps = "Id,Description,LoadState,ActiveState,SubState,UnitFileState,FragmentPath,ActiveEnterTimestamp,MemoryCurrent,CPUUsageNSec,TriggeredBy"

// parseShow turns `systemctl show` output for owned units into Units, with CPU
// usage computed against the previous sample (keyed by prefix+unit).
func (c *systemdCollector) parseShow(out []byte, owned map[string]string, scope, user string, now time.Time) []Unit {
	var us []Unit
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
		key := scope + ":" + user + ":" + id
		c.owned[key] = true
		u := Unit{Unit: id, Desc: p["Description"], Load: p["LoadState"], Active: p["ActiveState"], Sub: p["SubState"],
			Enabled: p["UnitFileState"], Scope: scope, User: user, Owned: true, Path: p["FragmentPath"]}
		if u.Path == "" {
			u.Path = owned[id]
		}
		// A unit started by a timer has no [Install] section, so it reads "static";
		// say what actually starts it.
		if (u.Enabled == "static" || u.Enabled == "") && strings.Contains(p["TriggeredBy"], ".timer") {
			u.Enabled = "timer"
		}
		if u.Active == "active" || u.Active == "reloading" || u.Active == "deactivating" {
			if ts, ok := strings.CutPrefix(p["ActiveEnterTimestamp"], "@"); ok {
				u.Since, _ = strconv.ParseInt(ts, 10, 64)
			}
			if m, err := strconv.ParseUint(p["MemoryCurrent"], 10, 64); err == nil && m < 1<<62 {
				u.Mem = &m
			}
			if ns, err := strconv.ParseUint(p["CPUUsageNSec"], 10, 64); err == nil && ns < 1<<62 {
				if pv, ok := c.prev[key]; ok && ns >= pv.ns {
					if dt := now.Sub(pv.t).Seconds(); dt > 0 {
						u.CPU = float64(ns-pv.ns) / 1e9 / dt * 100
					}
				}
				c.prev[key] = unitPrev{t: now, ns: ns}
			}
		} else {
			delete(c.prev, key)
		}
		us = append(us, u)
	}
	return us
}

func sortedKeys(m map[string]string) []string {
	ks := make([]string, 0, len(m))
	for k := range m {
		ks = append(ks, k)
	}
	sort.Strings(ks)
	return ks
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

	c.owned = map[string]bool{}
	now := time.Now()
	if names := sortedKeys(owned); len(names) > 0 {
		out, err := systemctl(ctx, append([]string{"show", "--timestamp=unix", "-p", showProps, "--"}, names...)...)
		if err != nil {
			return nil, fmt.Errorf("show: %w", err)
		}
		snap.User = append(snap.User, c.parseShow(out, owned, "system", "", now)...)
	}
	// Units people run under their own service manager (systemd --user), e.g.
	// a backup timer set up without sudo. One user's failure doesn't hide the rest.
	for _, lu := range loginUsers() {
		uo := userOwnedUnits(lu)
		if len(uo) == 0 {
			continue
		}
		out, err := userctl(ctx, lu, append([]string{"show", "--timestamp=unix", "-p", showProps, "--"}, sortedKeys(uo)...)...)
		if err != nil {
			if c.userErr == nil {
				c.userErr = map[string]string{}
			}
			if c.userErr[lu.name] != err.Error() {
				c.userErr[lu.name] = err.Error()
				log.Printf("systemd: user services of %s: %v", lu.name, err)
			}
			continue
		}
		delete(c.userErr, lu.name)
		snap.User = append(snap.User, c.parseShow(out, uo, "user", lu.name, now)...)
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

func (c *systemdCollector) action(scope, user, unit, action string) error {
	if scope != "system" && scope != "user" {
		return errors.New("unsupported scope")
	}
	if !reUnit.MatchString(unit) {
		return errors.New("invalid unit name")
	}
	if scope == "system" {
		user = ""
	}
	c.mu.Lock()
	if c.owned == nil {
		c.mu.Unlock()
		if _, err := c.collect(); err != nil {
			return err
		}
		c.mu.Lock()
	}
	allowed := c.owned[scope+":"+user+":"+unit] && !(scope == "system" && c.isSelf(unit))
	c.mu.Unlock()
	if !allowed {
		return errors.New("this service is not controllable from PiMon")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	// --no-block: long-running oneshot units (e.g. backups) would otherwise
	// hold the request open; progress shows up in the stream instead.
	if scope == "user" {
		for _, lu := range loginUsers() {
			if lu.name == user {
				_, err := userctl(ctx, lu, action, "--no-block", "--", unit)
				return err
			}
		}
		return fmt.Errorf("the service manager of %s is not running", user)
	}
	_, err := systemctl(ctx, action, "--no-block", "--", unit)
	return err
}
