# PiMon

A lightweight monitor for Raspberry Pi home servers: Docker containers, systemd services, system stats and your Tailscale tailnet, all on one page.

![PiMon overview](docs/overview.png)

## Install

Run this on the Pi (or any 64-bit / ARMv7 Linux machine with systemd):

```sh
curl -fsSL https://raw.githubusercontent.com/sjcsoftware/pimon/main/install.sh | sudo bash
```

The installer is interactive. It asks for:

1. **Port**: the default is `8420`.
2. **Admin username and password**: needed only when you open PiMon over Tailscale.

It then downloads the latest release binary for your CPU and sets up a `pimon` systemd service that starts on boot. When it finishes, it prints the LAN and Tailscale URLs. If no release binary is available, the installer builds PiMon from source; if Go isn't installed, it downloads a temporary Go toolchain for the build.

Run the same command again to **update**, **change the port or login**, or **uninstall**. To uninstall directly:

```sh
curl -fsSL https://raw.githubusercontent.com/sjcsoftware/pimon/main/install.sh | sudo bash -s -- --uninstall
```

<details>
<summary>Unattended install</summary>

```sh
curl -fsSL https://raw.githubusercontent.com/sjcsoftware/pimon/main/install.sh \
  | sudo PIMON_YES=1 PIMON_PORT=8420 PIMON_USER=admin PIMON_PASS='change-me' bash
```
</details>

## Features

- **Docker**: every container with state, health, ports, CPU, memory and network I/O. You can start, stop and restart containers.
- **Systemd**: PiMon separates *your* services from the ones the OS ships.
  - Your services are unit files you created in `/etc/systemd/system` (not owned by a package and not snaps). They get memory, CPU and uptime, plus start, stop and restart buttons.
  - Everything else is listed read-only.
  - PiMon never offers to stop itself.
- **System**:
  - CPU: usage per core, temperature, clock and fan.
  - Memory and swap.
  - Network up/down per interface.
  - Disks: usage, temperature and read/write.
  - A discrete GPU (NVIDIA or AMD) appears only when one is present.
- **Tailscale**: every machine in your tailnet, including online status, IPs, OS, direct vs. relayed connection and traffic.
- **Themes**: pick your own accent and background colors under Settings. The UI is flat with no gradients and works on phones.

| System | Docker | Mobile |
|---|---|---|
| ![System](docs/system.png) | ![Docker](docs/docker.png) | ![Mobile](docs/mobile.png) |

## Access

PiMon listens on one port on all interfaces:

| From | Access |
|---|---|
| Your LAN (any subnet of a physical interface) or localhost | Open, no login |
| Your tailnet (`100.64.0.0/10`, `fd7a:115c:a1e0::/48`) | Login required |
| Anything else | Refused (403) |

The login is stored as a salted PBKDF2 hash in `/var/lib/pimon/config.json`. To change it, either re-run the installer, or set it directly and restart:

```sh
sudo pimon passwd admin    # then type the new password
sudo systemctl restart pimon
```

Sessions use signed HttpOnly cookies. Logins are rate-limited per IP, and every state-changing request needs a custom header (CSRF protection).

## Low overhead by design

- **Single static Go binary**, standard library only, with the web UI embedded and served pre-gzipped.
- **No polling while nobody's watching.** Each section (system, docker, systemd, tailscale) is collected only while a browser is subscribed to it. Updates stream over a single Server-Sent Events connection, and the page disconnects when the tab is hidden. A cheap 2-second background sample keeps about three minutes of chart history ready.
- **Native data sources only:**

  | Data | Source |
  |---|---|
  | System stats | `/proc` and `/sys` |
  | Per-container CPU and memory | cgroup v2 files |
  | Docker | Engine API over its unix socket |
  | Tailscale | tailscaled's local API |
  | Systemd | one `systemctl` call per refresh |

- **Vanilla JS front end**, about 30 KB gzipped, including the real logos. Charts are drawn on `<canvas>`, and the DOM is patched in place rather than re-rendered.
- **Hardened service**: a read-only filesystem except `/var/lib/pimon`, lowered CPU weight, and a 128 MB memory cap. It typically uses about 15 MB of RAM.

## Development

```sh
make mock      # serve the UI with generated data on :8420 (no root needed)
make build     # ./pimon
make release   # cross-compile linux arm64 / amd64 / armv7 into dist/
```

Run `./pimon -h` for the flags (`-listen`, `-state`, `-mock`). Pushing a `v*` tag builds release binaries with GitHub Actions, and those are the binaries the installer downloads.

The logos come from [Simple Icons](https://simpleicons.org) (CC0) and the [systemd brand assets](https://brand.systemd.io). All trademarks belong to their respective owners.
