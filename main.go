package main

import (
	"bufio"
	"flag"
	"fmt"
	"log"
	"net"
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
  pimon update [-check] [-force]    install the latest release from GitHub

Flags:
`, version)
	flag.PrintDefaults()
}

func main() {
	if len(os.Args) > 1 && os.Args[1] == "passwd" {
		cmdPasswd(os.Args[2:])
		return
	}
	if len(os.Args) > 1 && os.Args[1] == "update" {
		cmdUpdate(os.Args[2:])
		return
	}
	listen := flag.String("listen", ":8420", "listen address")
	stateDir := flag.String("state", "/var/lib/pimon", "state directory (config.json, settings.json)")
	mock := flag.Bool("mock", false, "serve generated mock data (UI development)")
	filesRoot := flag.String("files", "/", `root folder of the Files page ("off" disables it)`)
	upload := flag.Bool("upload", true, "allow copying files into the Files root (never when it is /)")
	tlsMode := flag.String("tls", "auto", `"auto" serves HTTPS on the same port as HTTP; "off" disables it`)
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
	var tlsm *tlsManager
	if *tlsMode != "off" {
		if tlsm, err = newTLSManager(*stateDir); err != nil {
			log.Printf("tls: %v (serving HTTP only)", err)
		}
	}
	srv, err := newServer(cfg, *stateDir, prov, *mock, *filesRoot, *upload, tlsm)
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
	ln, err := net.Listen("tcp", *listen)
	if err != nil {
		log.Fatal(err)
	}
	if tlsm != nil {
		ln = newSniffListener(ln, tlsm.config())
	}
	log.Printf("PiMon %s listening on %s (https=%v, mock=%v)", version, *listen, tlsm != nil, *mock)
	log.Fatal(hs.Serve(ln))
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
