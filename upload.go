package main

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"os"
	"path"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"
	"unicode/utf8"
)

// Uploads only ever add files: an existing name is never replaced (the new
// file gets a " (1)" suffix instead), and nothing is moved or deleted.
// Hidden (dot) paths are refused so a LAN client cannot plant things like
// ~/.ssh/authorized_keys or shell profiles.

const maxPins = 50

var errHidden = errors.New("hidden path")

func hiddenPath(p string) bool {
	for _, c := range strings.Split(filepath.ToSlash(p), "/") {
		if strings.HasPrefix(c, ".") && c != "." && c != ".." {
			return true
		}
	}
	return false
}

func validName(n string) bool {
	return n != "" && len(n) <= 255 && utf8.ValidString(n) && !strings.HasPrefix(n, ".") &&
		!strings.ContainsAny(n, "/\x00")
}

// uniqueName returns "name", "name (1)", "name (2)", ... keeping the extension.
func uniqueName(name string, i int) string {
	if i == 0 {
		return name
	}
	ext := filepath.Ext(name)
	if l := strings.ToLower(name); strings.HasSuffix(strings.TrimSuffix(l, ext), ".tar") {
		ext = name[len(name)-len(ext)-4:]
	}
	if ext == name {
		ext = ""
	}
	return strings.TrimSuffix(name, ext) + " (" + strconv.Itoa(i) + ")" + ext
}

// createUnique creates a new file in the directory dfd without following
// symlinks and without replacing anything that already exists.
func createUnique(dfd int, name string) (*os.File, string, error) {
	for i := 0; i < 1000; i++ {
		n := uniqueName(name, i)
		fd, err := syscall.Openat(dfd, n, syscall.O_WRONLY|syscall.O_CREAT|syscall.O_EXCL|syscall.O_NOFOLLOW|syscall.O_CLOEXEC, 0o644)
		if err == syscall.EEXIST {
			continue
		}
		if err != nil {
			return nil, "", err
		}
		return os.NewFile(uintptr(fd), n), n, nil
	}
	return nil, "", errors.New("too many files with this name")
}

// fdPath reports where an open descriptor really points, so checks are made
// against what was opened rather than against a path that may since have changed.
func fdPath(fd int) (string, error) {
	return os.Readlink("/proc/self/fd/" + strconv.Itoa(fd))
}

func uploadErr(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, errHidden):
		writeJSON(w, 403, map[string]string{"error": "Copying into hidden folders or files is not allowed"})
	case errors.Is(err, syscall.EROFS):
		writeJSON(w, 403, map[string]string{"error": "This folder is read-only for PiMon"})
	case errors.Is(err, syscall.ENOSPC):
		writeJSON(w, 507, map[string]string{"error": "Not enough free space"})
	default:
		fileErr(w, err)
	}
}

// handleUpload: PUT /api/files/upload?dir=/target&path=sub/dir/name.ext[&mtime=ms][&mkdir=1]
// The request body is the raw file content, streamed straight to disk.
func (b *fileBrowser) handleUpload(w http.ResponseWriter, r *http.Request) {
	if !b.upload {
		writeJSON(w, 403, map[string]string{"error": "Copying files to this machine is disabled"})
		return
	}
	q := r.URL.Query()
	if hiddenPath(q.Get("dir")) {
		uploadErr(w, errHidden)
		return
	}
	rp, err := b.resolve(q.Get("dir"))
	if err != nil {
		fileErr(w, err)
		return
	}
	parts := strings.Split(strings.Trim(q.Get("path"), "/"), "/")
	for _, p := range parts {
		if strings.HasPrefix(p, ".") && p != "." && p != ".." {
			uploadErr(w, errHidden)
			return
		}
		if !validName(p) {
			writeJSON(w, 400, map[string]string{"error": "Invalid file name"})
			return
		}
	}

	// Everything below works on directory descriptors (openat/mkdirat with
	// O_NOFOLLOW), so swapping a folder for a symlink mid-request cannot
	// redirect PiMon's root privileges outside the target folder.
	dfd, err := syscall.Open(rp.real, syscall.O_RDONLY|syscall.O_DIRECTORY|syscall.O_NOFOLLOW|syscall.O_CLOEXEC, 0)
	if err != nil {
		if err == syscall.ENOTDIR || err == syscall.ELOOP {
			writeJSON(w, 400, map[string]string{"error": "Not a folder"})
			return
		}
		fileErr(w, err)
		return
	}
	defer func() { syscall.Close(dfd) }()
	real, err := fdPath(dfd)
	if err != nil || (real != b.root && !strings.HasPrefix(real, b.root+"/")) {
		fileErr(w, errDenied)
		return
	}
	if hiddenPath(strings.TrimPrefix(real, b.root)) {
		uploadErr(w, errHidden)
		return
	}
	if sd, err := filepath.Abs(b.stateDir); err == nil {
		if sd, err = filepath.EvalSymlinks(sd); err == nil && (real == sd || strings.HasPrefix(real, sd+"/")) {
			fileErr(w, errDenied)
			return
		}
	}
	var st syscall.Stat_t
	if err := syscall.Fstat(dfd, &st); err != nil {
		fileErr(w, err)
		return
	}
	uid, gid := int(st.Uid), int(st.Gid)
	euid := uint32(os.Geteuid())

	mkdir := q.Get("mkdir") == "1"
	dirs := parts[:len(parts)-1]
	if mkdir {
		dirs = parts
	}
	for _, d := range dirs {
		made := false
		if err := syscall.Mkdirat(dfd, d, 0o755); err == nil {
			made = true
		} else if err != syscall.EEXIST {
			uploadErr(w, err)
			return
		}
		nfd, err := syscall.Openat(dfd, d, syscall.O_RDONLY|syscall.O_DIRECTORY|syscall.O_NOFOLLOW|syscall.O_CLOEXEC, 0)
		if err != nil {
			if err == syscall.ENOTDIR || err == syscall.ELOOP {
				writeJSON(w, 409, map[string]string{"error": "A file named " + d + " already exists"})
			} else {
				uploadErr(w, err)
			}
			return
		}
		// Only hand over folders PiMon itself just created.
		var ds syscall.Stat_t
		if made && syscall.Fstat(nfd, &ds) == nil && ds.Uid == euid && euid != uint32(uid) {
			syscall.Fchown(nfd, uid, gid)
		}
		syscall.Close(dfd)
		dfd = nfd
	}
	if mkdir {
		writeJSON(w, 200, map[string]string{"path": path.Join(rp.clean, strings.Join(parts, "/"))})
		return
	}
	if r.ContentLength > 0 {
		var sfs syscall.Statfs_t
		if syscall.Fstatfs(dfd, &sfs) == nil && uint64(r.ContentLength) > sfs.Bavail*uint64(sfs.Bsize) {
			uploadErr(w, syscall.ENOSPC)
			return
		}
	}
	f, name, err := createUnique(dfd, parts[len(parts)-1])
	if err != nil {
		uploadErr(w, err)
		return
	}
	if euid != uint32(uid) {
		f.Chown(uid, gid)
	}
	n, err := io.CopyBuffer(f, r.Body, make([]byte, 256<<10))
	if err == nil && r.ContentLength >= 0 && n != r.ContentLength {
		err = io.ErrUnexpectedEOF
	}
	if err == nil {
		if ms, perr := strconv.ParseInt(q.Get("mtime"), 10, 64); perr == nil && ms > 0 {
			t := syscall.NsecToTimeval(time.UnixMilli(ms).UnixNano())
			syscall.Futimes(int(f.Fd()), []syscall.Timeval{t, t})
		}
	}
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		syscall.Unlinkat(dfd, name) // our own partial file
		uploadErr(w, err)
		return
	}
	writeJSON(w, 200, map[string]any{"path": path.Join(rp.clean, path.Join(dirs...), name), "name": name, "size": n})
}

// ---- pins ----

type Pin struct {
	Path    string     `json:"path"`
	Entry   *FileEntry `json:"entry,omitempty"`
	Missing bool       `json:"missing,omitempty"`
}

func (b *fileBrowser) pinsPath() string { return filepath.Join(b.stateDir, "pins.json") }

func (b *fileBrowser) loadPins() []string {
	var ps []string
	if raw, err := os.ReadFile(b.pinsPath()); err == nil {
		json.Unmarshal(raw, &ps)
	}
	return ps
}

func (b *fileBrowser) pinInfo(ps []string) []Pin {
	out := make([]Pin, 0, len(ps))
	for _, p := range ps {
		pin := Pin{Path: p}
		if rp, err := b.resolve(p); err != nil {
			pin.Missing = true
		} else {
			e := entryOf(filepath.Dir(rp.link), filepath.Base(rp.link))
			if rp.clean == "/" {
				e.Name = "/"
			}
			pin.Entry = &e
		}
		out = append(out, pin)
	}
	return out
}

func (b *fileBrowser) handleGetPins(w http.ResponseWriter, r *http.Request) {
	b.pinMu.Lock()
	ps := b.loadPins()
	b.pinMu.Unlock()
	writeJSON(w, 200, map[string]any{"pins": b.pinInfo(ps)})
}

func (b *fileBrowser) handlePutPins(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Pins []string `json:"pins"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 64<<10)).Decode(&req); err != nil {
		writeJSON(w, 400, map[string]string{"error": "bad request"})
		return
	}
	seen := map[string]bool{}
	ps := []string{}
	for _, p := range req.Pins {
		if !utf8.ValidString(p) || strings.ContainsRune(p, 0) {
			continue
		}
		p = path.Clean("/" + p)
		if !seen[p] {
			seen[p] = true
			ps = append(ps, p)
		}
	}
	if len(ps) > maxPins {
		writeJSON(w, 400, map[string]string{"error": "Too many pins (max " + strconv.Itoa(maxPins) + ")"})
		return
	}
	raw, _ := json.Marshal(ps)
	b.pinMu.Lock()
	err := writeFileAtomic(b.pinsPath(), raw, 0o644)
	b.pinMu.Unlock()
	if err != nil {
		writeJSON(w, 500, map[string]string{"error": err.Error()})
		return
	}
	writeJSON(w, 200, map[string]any{"pins": b.pinInfo(ps)})
}

func writeFileAtomic(p string, data []byte, mode os.FileMode) error {
	tmp := p + ".tmp"
	if err := os.WriteFile(tmp, data, mode); err != nil {
		return err
	}
	return os.Rename(tmp, p)
}
