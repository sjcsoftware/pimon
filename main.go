package main

import (
	"bufio"
	"flag"
	"fmt"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"
)

var version = "dev"

func usage() {
	fmt.Fprintf(os.Stderr, `PiMon %s - lightweight home-server monitor

Usage:
  pimon [flags]                     run the server
  pimon passwd [-state DIR] USER    set the admin login (password read from stdin)

Flags:
`, version)
	flag.PrintDefaults()
}

func main() {
	if len(os.Args) > 1 && os.Args[1] == "passwd" {
		cmdPasswd(os.Args[2:])
		return
	}
	listen := flag.String("listen", ":8420", "listen address")
	stateDir := flag.String("state", "/var/lib/pimon", "state directory (config.json, settings.json)")
	mock := flag.Bool("mock", false, "serve generated mock data (UI development)")
	filesRoot := flag.String("files", "/", `root of the read-only file browser ("off" disables it)`)
	flag.Usage = usage
	flag.Parse()
	log.SetFlags(0)

	cfgPath := filepath.Join(*stateDir, "config.json")
	cfg, err := loadConfig(cfgPath)
	if os.IsNotExist(err) {
		cfg = &Config{}
		if err = saveConfig(cfgPath, cfg); err == nil {
			log.Printf("created %s - set a login with: pimon passwd USER", cfgPath)
		}
	}
	if err != nil {
		log.Fatalf("config: %v", err)
	}
	if cfg.AdminHash == "" {
		log.Printf("warning: no admin login configured; tailnet access is impossible until `pimon passwd USER` is run")
	}

	var prov Provider
	if *mock {
		prov = newMockProvider()
	} else {
		prov = newRealProvider()
	}
	srv, err := newServer(cfg, *stateDir, prov, *mock, *filesRoot)
	if err != nil {
		log.Fatal(err)
	}
	if *mock {
		srv.prefillHistory(180)
	} else {
		go srv.sampleIdle(2 * time.Second)
	}
	hs := &http.Server{
		Addr:              *listen,
		Handler:           logRequests(srv.routes()),
		ReadHeaderTimeout: 10 * time.Second,
		IdleTimeout:       120 * time.Second,
	}
	log.Printf("PiMon %s listening on %s (mock=%v)", version, *listen, *mock)
	log.Fatal(hs.ListenAndServe())
}

func cmdPasswd(args []string) {
	fs := flag.NewFlagSet("passwd", flag.ExitOnError)
	stateDir := fs.String("state", "/var/lib/pimon", "state directory")
	fs.Parse(args)
	if fs.NArg() != 1 {
		fmt.Fprintln(os.Stderr, "usage: pimon passwd [-state DIR] USER   (password on stdin)")
		os.Exit(2)
	}
	fmt.Fprint(os.Stderr, "Password: ")
	pw, err := bufio.NewReader(os.Stdin).ReadString('\n')
	if err != nil && pw == "" {
		log.Fatal("no password given")
	}
	pw = strings.TrimRight(pw, "\r\n")
	if len(pw) < 4 {
		log.Fatal("password too short")
	}
	path := filepath.Join(*stateDir, "config.json")
	cfg, err := loadConfig(path)
	if err != nil {
		cfg = &Config{}
	}
	cfg.AdminUser = fs.Arg(0)
	cfg.AdminHash = hashPassword(pw)
	if err := saveConfig(path, cfg); err != nil {
		log.Fatal(err)
	}
	fmt.Fprintf(os.Stderr, "\nlogin for %q saved to %s (restart pimon to apply)\n", cfg.AdminUser, path)
}
