package main

import (
	"bufio"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"log"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"time"
)

const repo = "sjcsoftware/pimon"

// cmdUpdate replaces the running binary with the latest GitHub release
// (verified against its SHA256SUMS) and restarts the service.
func cmdUpdate(args []string) {
	fs := flag.NewFlagSet("update", flag.ExitOnError)
	check := fs.Bool("check", false, "only report whether an update is available")
	force := fs.Bool("force", false, "reinstall even if already on the latest release")
	fs.Parse(args)
	log.SetFlags(0)

	hc := &http.Client{Timeout: 5 * time.Minute}
	tag, err := latestRelease(hc)
	if err != nil {
		log.Fatalf("cannot check for updates: %v", err)
	}
	if tag == version && !*force {
		fmt.Printf("PiMon %s is up to date\n", version)
		return
	}
	if *check {
		fmt.Printf("PiMon %s is available (installed: %s)\n", tag, version)
		return
	}
	asset := "pimon-linux-" + runtime.GOARCH
	if runtime.GOARCH != "arm64" && runtime.GOARCH != "amd64" && runtime.GOARCH != "arm" {
		log.Fatalf("no release builds for %s", runtime.GOARCH)
	}
	exe, err := os.Executable()
	if err == nil {
		exe, err = filepath.EvalSymlinks(exe)
	}
	if err != nil {
		log.Fatalf("cannot locate the pimon binary: %v", err)
	}
	dir := filepath.Dir(exe)
	tmp, err := os.CreateTemp(dir, ".pimon-update-*")
	if err != nil {
		log.Fatalf("cannot write to %s: %v (run with sudo)", dir, err)
	}
	fail := func(format string, args ...any) {
		tmp.Close()
		os.Remove(tmp.Name())
		log.Fatalf(format, args...)
	}

	fmt.Printf("Updating PiMon %s → %s\n", version, tag)
	base := "https://github.com/" + repo + "/releases/download/" + tag + "/"
	sum, err := releaseSum(hc, base+"SHA256SUMS", asset)
	if err != nil {
		fail("checksums: %v", err)
	}
	resp, err := hc.Get(base + asset)
	if err != nil {
		fail("download: %v", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		fail("download %s: %s", asset, resp.Status)
	}
	h := sha256.New()
	n, err := io.Copy(io.MultiWriter(tmp, h), io.LimitReader(resp.Body, 200<<20))
	if cerr := tmp.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		fail("download: %v", err)
	}
	if got := hex.EncodeToString(h.Sum(nil)); got != sum {
		fail("checksum mismatch for %s (got %s, want %s)", asset, got, sum)
	}
	if err := os.Chmod(tmp.Name(), 0o755); err != nil {
		fail("%v", err)
	}
	if out, _ := exec.Command(tmp.Name(), "-h").CombinedOutput(); !strings.Contains(string(out), "PiMon") {
		fail("the downloaded binary does not run on this machine")
	}
	if err := os.Rename(tmp.Name(), exe); err != nil {
		fail("install: %v", err)
	}
	fmt.Printf("Installed %s (%.1f MB) to %s\n", tag, float64(n)/(1<<20), exe)
	if exec.Command("systemctl", "is-active", "--quiet", "pimon").Run() == nil {
		if out, err := exec.Command("systemctl", "restart", "pimon").CombinedOutput(); err != nil {
			log.Fatalf("restart pimon: %v %s", err, out)
		}
		fmt.Println("Restarted the pimon service")
	}
}

func latestRelease(hc *http.Client) (string, error) {
	req, _ := http.NewRequest("GET", "https://api.github.com/repos/"+repo+"/releases/latest", nil)
	req.Header.Set("Accept", "application/vnd.github+json")
	req.Header.Set("User-Agent", "pimon/"+version)
	resp, err := hc.Do(req)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		return "", fmt.Errorf("GitHub: %s", resp.Status)
	}
	var rel struct {
		TagName string `json:"tag_name"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&rel); err != nil {
		return "", err
	}
	if rel.TagName == "" {
		return "", fmt.Errorf("no releases found")
	}
	return rel.TagName, nil
}

func releaseSum(hc *http.Client, url, asset string) (string, error) {
	resp, err := hc.Get(url)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		return "", fmt.Errorf("%s", resp.Status)
	}
	sc := bufio.NewScanner(io.LimitReader(resp.Body, 64<<10))
	for sc.Scan() {
		f := strings.Fields(sc.Text())
		if len(f) == 2 && strings.TrimPrefix(f[1], "*") == asset {
			return strings.ToLower(f[0]), nil
		}
	}
	return "", fmt.Errorf("%s is not listed", asset)
}
