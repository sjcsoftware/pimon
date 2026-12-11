package main

import (
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"
)

const dockerSock = "/var/run/docker.sock"

type ctrPrev struct {
	t       time.Time
	cpuUsec uint64
	net     ioCount
}

type ctrInspect struct {
	key     string
	started int64
	pid     int
}

type dockerCollector struct {
	mu      sync.Mutex
	c       *http.Client
	act     *http.Client
	version string
	prev    map[string]ctrPrev
	insp    map[string]ctrInspect
	memTot  uint64
}

func newDockerCollector() *dockerCollector {
	d := &dockerCollector{c: unixClient(dockerSock, 5*time.Second), act: unixClient(dockerSock, 90*time.Second),
		prev: map[string]ctrPrev{}, insp: map[string]ctrInspect{}}
	var m MemInfo
	(&sysCollector{}).readMem(&m)
	d.memTot = m.Total
	return d
}

type apiContainer struct {
	ID      string            `json:"Id"`
	Names   []string          `json:"Names"`
	Image   string            `json:"Image"`
	State   string            `json:"State"`
	Status  string            `json:"Status"`
	Created int64             `json:"Created"`
	Labels  map[string]string `json:"Labels"`
	Ports   []struct {
		IP          string `json:"IP"`
		PrivatePort int    `json:"PrivatePort"`
		PublicPort  int    `json:"PublicPort"`
		Type        string `json:"Type"`
	} `json:"Ports"`
}

func cgroupDir(id string) string {
	for _, p := range []string{"/sys/fs/cgroup/system.slice/docker-" + id + ".scope", "/sys/fs/cgroup/docker/" + id} {
		if _, err := os.Stat(p); err == nil {
			return p
		}
	}
	return ""
}

func cgroupCPU(dir string) uint64 {
	b, _ := os.ReadFile(dir + "/cpu.stat")
	for _, l := range strings.Split(string(b), "\n") {
		if v, ok := strings.CutPrefix(l, "usage_usec "); ok {
			n, _ := strconv.ParseUint(v, 10, 64)
			return n
		}
	}
	return 0
}

// cgroupMem mirrors `docker stats`: current usage minus inactive page cache.
func cgroupMem(dir string) uint64 {
	cur, _ := readUint(dir + "/memory.current")
	b, _ := os.ReadFile(dir + "/memory.stat")
	for _, l := range strings.Split(string(b), "\n") {
		if v, ok := strings.CutPrefix(l, "inactive_file "); ok {
			n, _ := strconv.ParseUint(v, 10, 64)
			if n < cur {
				cur -= n
			}
			break
		}
	}
	return cur
}

func (d *dockerCollector) inspect(id, key string) ctrInspect {
	if ci, ok := d.insp[id]; ok && ci.key == key {
		return ci
	}
	var r struct {
		State struct {
			Pid       int    `json:"Pid"`
			StartedAt string `json:"StartedAt"`
		} `json:"State"`
	}
	ci := ctrInspect{key: key}
	if getJSON(d.c, "http://docker/containers/"+id+"/json", &r) == nil {
		ci.pid = r.State.Pid
		if t, err := time.Parse(time.RFC3339Nano, r.State.StartedAt); err == nil && t.Year() > 1 {
			ci.started = t.Unix()
		}
		d.insp[id] = ci
	}
	return ci
}

func (d *dockerCollector) collect() (*DockerSnap, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	snap := &DockerSnap{Containers: []Container{}}
	if _, err := os.Stat(dockerSock); err != nil {
		snap.Error = "Docker is not installed or not running"
		return snap, nil
	}
	if d.version == "" {
		var v struct{ Version string }
		if err := getJSON(d.c, "http://docker/version", &v); err == nil {
			d.version = v.Version
		}
	}
	var list []apiContainer
	if err := getJSON(d.c, "http://docker/containers/json?all=1", &list); err != nil {
		snap.Error = "cannot reach Docker: " + err.Error()
		return snap, nil
	}
	snap.Available, snap.Version = true, d.version
	now := time.Now()
	seen := map[string]bool{}
	for _, a := range list {
		seen[a.ID] = true
		c := Container{ID: a.ID[:12], Image: a.Image, State: a.State, Status: a.Status, Created: a.Created,
			Project: a.Labels["com.docker.compose.project"], Ports: []string{}}
		if len(a.Names) > 0 {
			c.Name = strings.TrimPrefix(a.Names[0], "/")
		}
		switch {
		case strings.Contains(a.Status, "(unhealthy)"):
			c.Health = "unhealthy"
		case strings.Contains(a.Status, "(healthy)"):
			c.Health = "healthy"
		case strings.Contains(a.Status, "health: starting"):
			c.Health = "starting"
		}
		pset := map[string]bool{}
		for _, p := range a.Ports {
			if p.PublicPort == 0 {
				continue
			}
			s := fmt.Sprintf("%d:%d/%s", p.PublicPort, p.PrivatePort, p.Type)
			if p.IP != "" && p.IP != "0.0.0.0" && p.IP != "::" {
				s = p.IP + ":" + s
			}
			if !pset[s] {
				pset[s] = true
				c.Ports = append(c.Ports, s)
			}
		}
		sort.Strings(c.Ports)
		c.MemLimit = d.memTot
		if a.State == "running" {
			if dir := cgroupDir(a.ID); dir != "" {
				var st syscall.Stat_t
				syscall.Stat(dir, &st)
				ci := d.inspect(a.ID, a.State+strconv.FormatUint(st.Ino, 10))
				c.Started = ci.started
				usec := cgroupCPU(dir)
				c.Mem = cgroupMem(dir)
				if v, ok := readUint(dir + "/memory.max"); ok && v < c.MemLimit {
					c.MemLimit = v
				}
				var nc ioCount
				if ci.pid > 0 {
					for n, v := range readNetDev(fmt.Sprintf("/proc/%d/net/dev", ci.pid)) {
						if n != "lo" {
							nc.a += v.a
							nc.b += v.b
						}
					}
				}
				if p, ok := d.prev[a.ID]; ok {
					dt := now.Sub(p.t).Seconds()
					if dt > 0 && usec >= p.cpuUsec {
						c.CPU = float64(usec-p.cpuUsec) / 1e6 / dt * 100
					}
					c.NetRX, c.NetTX = rate(nc.a, p.net.a, dt), rate(nc.b, p.net.b, dt)
				}
				d.prev[a.ID] = ctrPrev{t: now, cpuUsec: usec, net: nc}
			}
		} else {
			delete(d.prev, a.ID)
		}
		snap.Containers = append(snap.Containers, c)
	}
	for id := range d.prev {
		if !seen[id] {
			delete(d.prev, id)
		}
	}
	for id := range d.insp {
		if !seen[id] {
			delete(d.insp, id)
		}
	}
	sort.SliceStable(snap.Containers, func(i, j int) bool {
		a, b := snap.Containers[i], snap.Containers[j]
		if (a.State == "running") != (b.State == "running") {
			return a.State == "running"
		}
		return a.Name < b.Name
	})
	return snap, nil
}

var reCtrID = regexp.MustCompile(`^[a-f0-9]{12,64}$`)

func (d *dockerCollector) action(id, action string) error {
	if !reCtrID.MatchString(id) {
		return errors.New("invalid container id")
	}
	req, _ := http.NewRequest("POST", "http://docker/containers/"+id+"/"+action, nil)
	resp, err := d.act.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode >= 300 && resp.StatusCode != 304 {
		b, _ := io.ReadAll(io.LimitReader(resp.Body, 512))
		return fmt.Errorf("docker: %s", strings.TrimSpace(string(b)))
	}
	return nil
}
