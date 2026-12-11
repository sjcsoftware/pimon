package main

import (
	"bufio"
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

type cpuTimes struct{ busy, total uint64 }

type ioCount struct{ a, b uint64 }

// sysCollector samples /proc and /sys. Rates are computed against the
// previous call, so it works at any interval.
type sysCollector struct {
	mu       sync.Mutex
	last     time.Time
	cpu      []cpuTimes // [0] = aggregate
	net      map[string]ioCount
	disk     map[string]ioCount
	host     HostInfo // static parts
	cpuModel string
	cpuTemp  string
	fan      string
	freqMax  float64
	gpu      func() *GPUInfo
}

func newSysCollector() *sysCollector {
	c := &sysCollector{net: map[string]ioCount{}, disk: map[string]ioCount{}}
	c.host.Model = boardModel()
	c.host.OS = osName()
	var u syscall.Utsname
	if syscall.Uname(&u) == nil {
		c.host.Kernel = utsStr(u.Release[:])
		c.host.Arch = utsStr(u.Machine[:])
	}
	c.cpuModel = cpuModel()
	c.cpuTemp, c.fan = findSensors()
	if v, ok := readUint("/sys/devices/system/cpu/cpu0/cpufreq/cpuinfo_max_freq"); ok {
		c.freqMax = float64(v) / 1000
	}
	c.gpu = detectGPU()
	c.collect() // prime counters so the first real sample has rates
	return c
}

// utsStr converts a NUL-terminated utsname field ([]int8 or []uint8 by arch).
func utsStr[T int8 | uint8](b []T) string {
	s := make([]byte, 0, len(b))
	for _, v := range b {
		if v == 0 {
			break
		}
		s = append(s, byte(v))
	}
	return string(s)
}

var (
	reRev   = regexp.MustCompile(`\s+Rev\s+[\d.]+$`)
	reModel = regexp.MustCompile(`\s+Model\s+([AB])(\s*Plus|\+)?$`)
)

// boardModel returns a short board name, e.g. "Raspberry Pi 5".
func boardModel() string {
	m := readStr("/proc/device-tree/model")
	if m == "" {
		m = readStr("/sys/class/dmi/id/product_name")
		if v := readStr("/sys/class/dmi/id/sys_vendor"); v != "" && m != "" && !strings.Contains(m, v) {
			m = v + " " + m
		}
	}
	m = reRev.ReplaceAllString(m, "")
	m = reModel.ReplaceAllStringFunc(m, func(s string) string {
		sub := reModel.FindStringSubmatch(s)
		if sub[2] != "" {
			return " " + sub[1] + "+"
		}
		return ""
	})
	if m == "" {
		m = "Linux"
	}
	return m
}

func osName() string {
	f, err := os.Open("/etc/os-release")
	if err != nil {
		return "Linux"
	}
	defer f.Close()
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		if v, ok := strings.CutPrefix(sc.Text(), "PRETTY_NAME="); ok {
			return strings.Trim(v, `"`)
		}
	}
	return "Linux"
}

var armParts = map[string]string{
	"0xd03": "Cortex-A53", "0xd04": "Cortex-A35", "0xd05": "Cortex-A55", "0xd07": "Cortex-A57",
	"0xd08": "Cortex-A72", "0xd09": "Cortex-A73", "0xd0a": "Cortex-A75", "0xd0b": "Cortex-A76",
	"0xd0c": "Neoverse-N1", "0xd0d": "Cortex-A77", "0xd41": "Cortex-A78", "0xd44": "Cortex-X1",
	"0xd46": "Cortex-A510", "0xd47": "Cortex-A710", "0xd48": "Cortex-X2", "0xd4d": "Cortex-A715",
}

func cpuModel() string {
	n := 0
	name := ""
	f, err := os.Open("/proc/cpuinfo")
	if err == nil {
		sc := bufio.NewScanner(f)
		for sc.Scan() {
			k, v, ok := strings.Cut(sc.Text(), ":")
			if !ok {
				continue
			}
			k, v = strings.TrimSpace(k), strings.TrimSpace(v)
			switch k {
			case "processor":
				n++
			case "model name":
				if name == "" {
					name = v
				}
			case "CPU part":
				if name == "" {
					name = armParts[v]
				}
			}
		}
		f.Close()
	}
	if name == "" {
		name = "CPU"
	}
	name = strings.Join(strings.Fields(name), " ")
	if n > 1 {
		return name + " × " + strconv.Itoa(n)
	}
	return name
}

// findSensors locates the CPU temperature and fan RPM inputs in hwmon.
func findSensors() (temp, fan string) {
	prio := map[string]int{"cpu_thermal": 1, "coretemp": 2, "k10temp": 3, "zenpower": 4, "soc_thermal": 5, "cpu-thermal": 6, "x86_pkg_temp": 7}
	best := 99
	dirs, _ := filepath.Glob("/sys/class/hwmon/hwmon*")
	for _, d := range dirs {
		name := readStr(d + "/name")
		if p, ok := prio[name]; ok && p < best {
			if _, err := os.Stat(d + "/temp1_input"); err == nil {
				best, temp = p, d+"/temp1_input"
			}
		}
		if fan == "" {
			if _, err := os.Stat(d + "/fan1_input"); err == nil {
				fan = d + "/fan1_input"
			}
		}
	}
	if temp == "" {
		if _, err := os.Stat("/sys/class/thermal/thermal_zone0/temp"); err == nil {
			temp = "/sys/class/thermal/thermal_zone0/temp"
		}
	}
	return
}

// detectGPU returns a sampler for a discrete GPU, or nil if there is none.
// Integrated SoC GPUs (like the Pi's VideoCore) are deliberately ignored.
func detectGPU() func() *GPUInfo {
	if p, err := exec.LookPath("nvidia-smi"); err == nil {
		return func() *GPUInfo { return nvidiaGPU(p) }
	}
	cards, _ := filepath.Glob("/sys/class/drm/card[0-9]*/device")
	for _, d := range cards {
		if readStr(d+"/vendor") != "0x1002" {
			continue
		}
		if _, ok := readUint(d + "/mem_info_vram_total"); !ok {
			continue
		}
		dev := d
		return func() *GPUInfo { return amdGPU(dev) }
	}
	return nil
}

func nvidiaGPU(bin string) *GPUInfo {
	out, err := exec.Command(bin, "--query-gpu=name,utilization.gpu,temperature.gpu,power.draw,memory.used,memory.total", "--format=csv,noheader,nounits").Output()
	if err != nil {
		return nil
	}
	f := strings.Split(strings.SplitN(string(out), "\n", 2)[0], ",")
	if len(f) < 6 {
		return nil
	}
	num := func(s string, mul float64) *float64 {
		v, err := strconv.ParseFloat(strings.TrimSpace(s), 64)
		if err != nil {
			return nil
		}
		v *= mul
		return &v
	}
	return &GPUInfo{Name: strings.TrimSpace(f[0]), Usage: num(f[1], 1), Temp: num(f[2], 1), Power: num(f[3], 1),
		VRAMUsed: num(f[4], 1<<20), VRAMTotal: num(f[5], 1<<20)}
}

func amdGPU(dev string) *GPUInfo {
	g := &GPUInfo{Name: "AMD Radeon"}
	if v, ok := readUint(dev + "/gpu_busy_percent"); ok {
		f := float64(v)
		g.Usage = &f
	}
	if v, ok := readUint(dev + "/mem_info_vram_used"); ok {
		f := float64(v)
		g.VRAMUsed = &f
	}
	if v, ok := readUint(dev + "/mem_info_vram_total"); ok {
		f := float64(v)
		g.VRAMTotal = &f
	}
	if hw, _ := filepath.Glob(dev + "/hwmon/hwmon*"); len(hw) > 0 {
		g.Temp = readMilli(hw[0] + "/temp1_input")
		if v, ok := readUint(hw[0] + "/power1_average"); ok {
			f := float64(v) / 1e6
			g.Power = &f
		}
	}
	return g
}

func (c *sysCollector) collect() (*SystemSnap, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	now := time.Now()
	dt := now.Sub(c.last).Seconds()
	first := c.last.IsZero() || dt <= 0
	c.last = now

	s := &SystemSnap{T: now.UnixMilli(), Host: c.host}
	s.Host.Hostname, _ = os.Hostname()
	if f := strings.Fields(readStr("/proc/uptime")); len(f) > 0 {
		s.Host.Uptime, _ = strconv.ParseFloat(f[0], 64)
	}
	if f := strings.Fields(readStr("/proc/loadavg")); len(f) >= 3 {
		for i := 0; i < 3; i++ {
			s.Host.Load[i], _ = strconv.ParseFloat(f[i], 64)
		}
	}

	c.readCPU(&s.CPU, first)
	c.readMem(&s.Mem)
	c.readNet(&s.Net, dt, first)
	s.Disks = c.readDisks(dt, first)
	s.FS = readFS()
	if c.gpu != nil {
		s.GPU = c.gpu()
	}
	return s, nil
}

func (c *sysCollector) readCPU(out *CPUInfo, first bool) {
	out.Model = c.cpuModel
	out.FreqMax = c.freqMax
	f, err := os.Open("/proc/stat")
	if err != nil {
		return
	}
	var cur []cpuTimes
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		line := sc.Text()
		if !strings.HasPrefix(line, "cpu") {
			break
		}
		fs := strings.Fields(line)
		var t cpuTimes
		for i := 1; i < len(fs) && i <= 8; i++ {
			v, _ := strconv.ParseUint(fs[i], 10, 64)
			t.total += v
			if i != 4 && i != 5 { // idle, iowait
				t.busy += v
			}
		}
		cur = append(cur, t)
	}
	f.Close()
	pct := func(i int) float64 {
		if first || i >= len(c.cpu) {
			return 0
		}
		dt := float64(cur[i].total - c.cpu[i].total)
		if dt <= 0 {
			return 0
		}
		return float64(cur[i].busy-c.cpu[i].busy) / dt * 100
	}
	if len(cur) > 0 {
		out.Usage = pct(0)
		out.Cores = make([]float64, 0, len(cur)-1)
		for i := 1; i < len(cur); i++ {
			out.Cores = append(out.Cores, pct(i))
		}
	}
	c.cpu = cur

	var sum float64
	var n int
	cpus, _ := filepath.Glob("/sys/devices/system/cpu/cpu[0-9]*/cpufreq/scaling_cur_freq")
	for _, p := range cpus {
		if v, ok := readUint(p); ok {
			sum += float64(v)
			n++
		}
	}
	if n > 0 {
		out.Freq = sum / float64(n) / 1000
	}
	if c.cpuTemp != "" {
		out.Temp = readMilli(c.cpuTemp)
	}
	if c.fan != "" {
		if v, ok := readUint(c.fan); ok {
			f := float64(v)
			out.Fan = &f
		}
	}
}

func (c *sysCollector) readMem(m *MemInfo) {
	f, err := os.Open("/proc/meminfo")
	if err != nil {
		return
	}
	defer f.Close()
	v := map[string]uint64{}
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		fs := strings.Fields(sc.Text())
		if len(fs) >= 2 {
			n, _ := strconv.ParseUint(fs[1], 10, 64)
			v[strings.TrimSuffix(fs[0], ":")] = n * 1024
		}
	}
	m.Total = v["MemTotal"]
	m.Available = v["MemAvailable"]
	m.Used = m.Total - m.Available
	m.Cached = v["Cached"] + v["Buffers"] + v["SReclaimable"]
	m.SwapTotal = v["SwapTotal"]
	m.SwapUsed = v["SwapTotal"] - v["SwapFree"]
}

// readNetDev parses a /proc/<pid>/net/dev style file.
func readNetDev(path string) map[string]ioCount {
	f, err := os.Open(path)
	if err != nil {
		return nil
	}
	defer f.Close()
	out := map[string]ioCount{}
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		name, rest, ok := strings.Cut(sc.Text(), ":")
		if !ok {
			continue
		}
		fs := strings.Fields(rest)
		if len(fs) < 9 {
			continue
		}
		rx, _ := strconv.ParseUint(fs[0], 10, 64)
		tx, _ := strconv.ParseUint(fs[8], 10, 64)
		out[strings.TrimSpace(name)] = ioCount{rx, tx}
	}
	return out
}

func rate(cur, prev uint64, dt float64) float64 {
	if cur < prev || dt <= 0 {
		return 0
	}
	return float64(cur-prev) / dt
}

func (c *sysCollector) readNet(out *NetInfo, dt float64, first bool) {
	cur := readNetDev("/proc/net/dev")
	names := make([]string, 0, len(cur))
	for n := range cur {
		names = append(names, n)
	}
	sort.Strings(names)
	out.Ifaces = []NetIface{}
	for _, n := range names {
		phys := false
		if _, err := os.Stat("/sys/class/net/" + n + "/device"); err == nil {
			phys = true
		}
		tunnel := strings.HasPrefix(n, "tailscale") || strings.HasPrefix(n, "wg")
		if !phys && !tunnel {
			continue
		}
		if readStr("/sys/class/net/"+n+"/operstate") == "down" {
			continue
		}
		v, p := cur[n], c.net[n]
		ni := NetIface{Name: n, RXTotal: v.a, TXTotal: v.b}
		if !first {
			ni.RX, ni.TX = rate(v.a, p.a, dt), rate(v.b, p.b, dt)
		}
		if phys {
			out.RX += ni.RX
			out.TX += ni.TX
		}
		out.Ifaces = append(out.Ifaces, ni)
	}
	// physical interfaces first
	sort.SliceStable(out.Ifaces, func(i, j int) bool {
		ti := strings.HasPrefix(out.Ifaces[i].Name, "tailscale") || strings.HasPrefix(out.Ifaces[i].Name, "wg")
		tj := strings.HasPrefix(out.Ifaces[j].Name, "tailscale") || strings.HasPrefix(out.Ifaces[j].Name, "wg")
		return !ti && tj
	})
	c.net = cur
}

func (c *sysCollector) readDisks(dt float64, first bool) []DiskInfo {
	disks := []DiskInfo{}
	ents, _ := os.ReadDir("/sys/block")
	want := map[string]bool{}
	for _, e := range ents {
		n := e.Name()
		if strings.HasPrefix(n, "loop") || strings.HasPrefix(n, "ram") || strings.HasPrefix(n, "zram") ||
			strings.HasPrefix(n, "sr") || strings.HasPrefix(n, "dm-") || strings.HasPrefix(n, "mmcblk") && strings.Contains(n, "boot") {
			continue
		}
		if sz, _ := readUint("/sys/block/" + n + "/size"); sz == 0 {
			continue
		}
		want[n] = true
	}
	cur := map[string]ioCount{}
	f, err := os.Open("/proc/diskstats")
	if err == nil {
		sc := bufio.NewScanner(f)
		for sc.Scan() {
			fs := strings.Fields(sc.Text())
			if len(fs) < 10 || !want[fs[2]] {
				continue
			}
			rd, _ := strconv.ParseUint(fs[5], 10, 64)
			wr, _ := strconv.ParseUint(fs[9], 10, 64)
			cur[fs[2]] = ioCount{rd * 512, wr * 512}
		}
		f.Close()
	}
	names := make([]string, 0, len(want))
	for n := range want {
		names = append(names, n)
	}
	sort.Strings(names)
	for _, n := range names {
		base := "/sys/block/" + n
		sz, _ := readUint(base + "/size")
		d := DiskInfo{Name: n, Model: readStr(base + "/device/model"), Size: sz * 512}
		for _, g := range []string{base + "/device/hwmon*/temp1_input", base + "/device/hwmon/hwmon*/temp1_input", base + "/device/device/hwmon*/temp1_input"} {
			if m, _ := filepath.Glob(g); len(m) > 0 {
				d.Temp = readMilli(m[0])
				break
			}
		}
		if p, ok := c.disk[n]; ok && !first {
			d.Read, d.Write = rate(cur[n].a, p.a, dt), rate(cur[n].b, p.b, dt)
		}
		disks = append(disks, d)
	}
	c.disk = cur
	return disks
}

var fsTypes = map[string]bool{"ext2": true, "ext3": true, "ext4": true, "xfs": true, "btrfs": true, "vfat": true,
	"exfat": true, "f2fs": true, "zfs": true, "ntfs": true, "ntfs3": true, "fuseblk": true, "jfs": true, "reiserfs": true}

func readFS() []FSInfo {
	out := []FSInfo{}
	f, err := os.Open("/proc/mounts")
	if err != nil {
		return out
	}
	defer f.Close()
	seen := map[string]bool{}
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		fs := strings.Fields(sc.Text())
		if len(fs) < 3 || !fsTypes[fs[2]] {
			continue
		}
		dev, mnt := fs[0], strings.ReplaceAll(fs[1], `\040`, " ")
		if !strings.HasPrefix(dev, "/dev/") || strings.HasPrefix(dev, "/dev/loop") || seen[dev] {
			continue
		}
		var st syscall.Statfs_t
		if syscall.Statfs(mnt, &st) != nil || st.Blocks == 0 {
			continue
		}
		seen[dev] = true
		bs := uint64(st.Bsize)
		out = append(out, FSInfo{Mount: mnt, Dev: filepath.Base(dev), Type: fs[2], Total: st.Blocks * bs, Used: (st.Blocks - st.Bfree) * bs})
	}
	sort.SliceStable(out, func(i, j int) bool { return len(out[i].Mount) < len(out[j].Mount) })
	return out
}
