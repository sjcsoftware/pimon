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

To update to the latest release later, run:

```sh
sudo pimon update          # or: pimon update -check
```

Run the install command again to **change the port, Files folder or login**, or to **uninstall**. To uninstall directly:

```sh
curl -fsSL https://raw.githubusercontent.com/sjcsoftware/pimon/main/install.sh | sudo bash -s -- --uninstall
```

<details>
<summary>Unattended install</summary>

```sh
curl -fsSL https://raw.githubusercontent.com/sjcsoftware/pimon/main/install.sh \
  | sudo PIMON_YES=1 PIMON_PORT=8420 PIMON_FILES=/home/pi PIMON_USER=admin PIMON_PASS='change-me' bash
```
</details>

## Features

- **Docker**: every container with state, health, ports, CPU, memory and network I/O. You can start, stop and restart containers.
- **Systemd**: PiMon separates *your* services from the ones the OS ships.
  - Your services are unit files you created in `/etc/systemd/system` (not owned by a package and not snaps), plus the ones in your own `~/.config/systemd/user` that run under `systemctl --user` (listed while that user's service manager is running, e.g. with lingering on). They get memory, CPU and uptime, plus start, stop and restart buttons. Services started by a timer show `timer` in the Boot column.
  - Everything else is listed read-only.
  - PiMon never offers to stop itself.
- **System**:
  - CPU: usage per core, temperature, clock and fan.
  - Memory and swap.
  - Network up/down per interface.
  - Disks: usage, temperature and read/write.
  - A discrete GPU (NVIDIA or AMD) appears only when one is present.
- **Tailscale**: every machine in your tailnet, including online status, IPs, OS, direct vs. relayed connection and traffic.
- **Files**: a browser for the Pi's filesystem. Each entry has a menu to **view**, **download** (folders download as a `.zip`), **copy**, **share** or **pin** it. Previews open beside the list on wide screens. On narrower windows (under 1200px, such as half a desktop screen) the list takes the full width and a file opens in a scrollable popup that you close with its × button, the backdrop or Esc; on phones the popup is a bottom sheet:
  - images, video, audio, PDF and fonts, using the browser's own decoders
  - Markdown (rendered), CSV/TSV tables, pretty-printed JSON and any text file with line numbers
  - the contents of zip and tar(.gz/.bz2) archives
  - a hex dump for other binary files

  - **Copy files to the Pi** by dragging files or whole folders from your computer onto the list (or onto a folder row), or with the Upload button. A progress panel shows the speed, percentage and time left while copying. Existing files are never overwritten: a copy is saved as `name (1).ext` instead.
  - **Pinned** files and folders sit in a box above the list. Click a pinned folder to open it, or a pinned file to preview it. Pins are saved on the Pi, so every device sees them.

  There is no rename or delete. Copying puts text or images on the clipboard; for other files it copies the path. Copying images and the system share sheet need HTTPS (see [HTTPS](#https)).
- **Themes**: pick your own accent and background colors under Settings. The UI is flat with no gradients and works on phones.
- **Tables fit any window**: when a table is wider than its card, its least important columns are hidden one at a time (and long second lines are shortened) until it fits, so nothing spills past the right edge at any window width.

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

The Files page shows only one folder. The installer asks which one, and defaults to the home folder of the user who ran it. Anyone who can open PiMon can read everything inside that folder as root, except PiMon's own `config.json`. To change the folder, or to turn Files off, re-run the installer, or edit `-files /path` (or `-files off`) in `ExecStart` in `/etc/systemd/system/pimon.service`. Without the flag, PiMon shows the whole filesystem.

Files can be copied *into* that folder, but never into hidden (dot) folders such as `~/.ssh` or as hidden files. Uploads are off when the folder is `/`, and you can turn them off entirely with `-upload=false`.

On the LAN, Files only answers when PiMon is opened by IP address or a local name (`localhost`, `pi`, `*.local`, `*.lan`, `*.ts.net`, …). Through any other domain, Files is hidden unless the visitor is logged in. This blocks DNS-rebinding attacks.

Sessions use signed HttpOnly cookies (Secure over HTTPS). Logins are rate-limited per IP, and every state-changing request needs a custom header (CSRF protection).

## HTTPS

PiMon serves HTTP and HTTPS on the same port; it detects which one each connection speaks.

- **Over Tailscale**, open `https://<machine>.<tailnet>.ts.net:8420`. PiMon fetches a real certificate from tailscaled, so browsers trust it. This needs [HTTPS enabled](https://tailscale.com/kb/1153/enabling-https) for your tailnet. Plain-HTTP requests to that name are redirected to HTTPS.
- **On the LAN**, open `https://<pi-ip>:8420`. This uses a self-signed certificate stored in `/var/lib/pimon`, so the browser warns once until you accept it. Plain `http://` keeps working.

Pass `-tls off` to serve plain HTTP only.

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
| Files | read on demand; previews are decoded by the browser, text previews fetch only the first 256 KB |

- **Vanilla JS front end**, about 40 KB gzipped, including the real logos. Charts are drawn on `<canvas>`, and the DOM is patched in place rather than re-rendered.
- **Hardened service**: a read-only filesystem except `/var/lib/pimon` and the Files folder, lowered CPU weight, and a 128 MB memory cap. It typically uses about 15 MB of RAM.

## Development

```sh
make mock      # serve the UI with generated data on :8420 (no root needed)
make build     # ./pimon
make release   # cross-compile linux arm64 / amd64 / armv7 into dist/
```

Run `./pimon -h` for the flags (`-listen`, `-state`, `-files`, `-upload`, `-tls`, `-mock`). Pushing a `v*` tag builds release binaries with GitHub Actions, and those are the binaries the installer downloads.

The logos come from [Simple Icons](https://simpleicons.org) (CC0) and the [systemd brand assets](https://brand.systemd.io). All trademarks belong to their respective owners.
