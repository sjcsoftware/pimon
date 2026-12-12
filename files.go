package main

import (
	"archive/tar"
	"archive/zip"
	"bufio"
	"bytes"
	"compress/bzip2"
	"compress/flate"
	"compress/gzip"
	"encoding/binary"
	"errors"
	"io"
	"io/fs"
	"mime"
	"net/http"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"
)

// File browser. Browsing is read-only; the only write is adding new files
// (upload.go). There are deliberately no endpoints that modify, move or
// delete anything.

const (
	maxDirEntries     = 10000
	maxArchiveEntries = 2000
	maxPseudoRead     = 1 << 20 // procfs/sysfs files report bogus sizes; read at most this much
)

// Kernel files whose reads block forever (or are pointless to read).
var blockedFiles = map[string]bool{"/proc/kmsg": true, "/proc/kcore": true, "/proc/sysrq-trigger": true}

// Pseudo filesystems: never descended into when zipping a folder.
var pseudoRoots = []string{"/proc", "/sys", "/dev", "/run"}

type fileBrowser struct {
	root     string // real path that "/" maps to
	secret   string // PiMon's own config.json (holds the session secret)
	stateDir string
	upload   bool
	ids      idNames
	pinMu    sync.Mutex
}

// newFileBrowser returns nil when root is "off". Uploads are never allowed
// when the root is the whole filesystem.
func newFileBrowser(root, stateDir string, upload bool) *fileBrowser {
	if root == "" || root == "off" {
		return nil
	}
	r, err := filepath.Abs(root)
	if err != nil {
		return nil
	}
	if rr, err := filepath.EvalSymlinks(r); err == nil {
		r = rr
	}
	sec, _ := filepath.Abs(filepath.Join(stateDir, "config.json"))
	if s, err := filepath.EvalSymlinks(sec); err == nil {
		sec = s
	}
	return &fileBrowser{root: r, secret: sec, stateDir: stateDir, upload: upload && r != "/"}
}

var errDenied = errors.New("access denied")

type rpath struct {
	link  string // joined path, may be a symlink
	real  string // fully resolved path
	clean string // browser path
}

// name is the file name as the user sees it.
func (p rpath) name() string {
	if p.clean == "/" {
		return "root"
	}
	return path.Base(p.clean)
}

// resolve maps a browser path ("/etc/hosts") to a real path inside root and
// refuses anything that resolves outside of it or to PiMon's own secrets.
func (b *fileBrowser) resolve(p string) (rpath, error) {
	clean := path.Clean("/" + p)
	link := filepath.Join(b.root, filepath.FromSlash(clean))
	ev, err := filepath.EvalSymlinks(link)
	if err != nil {
		return rpath{}, err
	}
	if b.root != "/" && ev != b.root && !strings.HasPrefix(ev, b.root+string(filepath.Separator)) {
		return rpath{}, errDenied
	}
	if ev == b.secret || blockedFiles[ev] || strings.Contains(filepath.Base(ev), "trace_pipe") {
		return rpath{}, errDenied
	}
	return rpath{link, ev, clean}, nil
}

var errSpecial = errors.New("not a regular file")

// openFile opens p only if it is a regular file or directory. Merely opening
// a device or FIFO can have side effects (opening /dev/watchdog arms the
// hardware watchdog, ttys may reset attached boards) or block forever, so
// those are refused before open(). O_NONBLOCK/O_NOCTTY plus the SameFile
// check guard against the path being swapped in between.
func openFile(p string) (*os.File, fs.FileInfo, error) {
	fi, err := os.Stat(p)
	if err != nil {
		return nil, nil, err
	}
	if !fi.Mode().IsRegular() && !fi.IsDir() {
		return nil, nil, errSpecial
	}
	f, err := os.OpenFile(p, os.O_RDONLY|syscall.O_NONBLOCK|syscall.O_NOCTTY, 0)
	if err != nil {
		return nil, nil, err
	}
	fi2, err := f.Stat()
	if err != nil || !os.SameFile(fi, fi2) {
		f.Close()
		return nil, nil, errSpecial
	}
	return f, fi2, nil
}

func fileErr(w http.ResponseWriter, err error) {
	code, msg := 500, err.Error()
	switch {
	case errors.Is(err, errSpecial):
		code, msg = 400, "Not a regular file"
	case errors.Is(err, errDenied), errors.Is(err, fs.ErrPermission):
		code, msg = 403, "Permission denied"
	case errors.Is(err, fs.ErrNotExist):
		code, msg = 404, "Not found"
	}
	var pe *fs.PathError
	if code == 500 && errors.As(err, &pe) {
		msg = pe.Err.Error()
	}
	writeJSON(w, code, map[string]string{"error": msg})
}

type FileEntry struct {
	Name   string `json:"name"`
	Kind   string `json:"kind"` // d dir, f file, o other (device, socket, fifo)
	Link   string `json:"link,omitempty"`
	Broken bool   `json:"broken,omitempty"`
	Size   int64  `json:"size"`
	MTime  int64  `json:"mtime"`
	Mode   string `json:"mode"`
}

func kindOf(m fs.FileMode) string {
	switch {
	case m.IsDir():
		return "d"
	case m.IsRegular():
		return "f"
	}
	return "o"
}

func entryOf(dir, name string) FileEntry {
	full := filepath.Join(dir, name)
	e := FileEntry{Name: name, Kind: "o"}
	li, err := os.Lstat(full)
	if err != nil {
		return e
	}
	fi := li
	if li.Mode()&fs.ModeSymlink != 0 {
		e.Link, _ = os.Readlink(full)
		if si, err := os.Stat(full); err == nil {
			fi = si
		} else {
			e.Broken = true
		}
	}
	e.Kind, e.Size, e.MTime, e.Mode = kindOf(fi.Mode()), fi.Size(), fi.ModTime().Unix(), li.Mode().String()
	if e.Kind != "f" {
		e.Size = 0
	}
	return e
}

func (b *fileBrowser) handleList(w http.ResponseWriter, r *http.Request) {
	rp, err := b.resolve(r.URL.Query().Get("path"))
	if err != nil {
		fileErr(w, err)
		return
	}
	f, fi, err := openFile(rp.real)
	if err != nil {
		fileErr(w, err)
		return
	}
	defer f.Close()
	if !fi.IsDir() {
		writeJSON(w, 400, map[string]string{"error": "Not a folder"})
		return
	}
	names, err := f.Readdirnames(maxDirEntries + 1)
	if err != nil && err != io.EOF {
		fileErr(w, err)
		return
	}
	truncated := len(names) > maxDirEntries
	if truncated {
		names = names[:maxDirEntries]
	}
	ents := make([]FileEntry, 0, len(names))
	for _, n := range names {
		ents = append(ents, entryOf(rp.real, n))
	}
	sort.Slice(ents, func(i, j int) bool {
		if (ents[i].Kind == "d") != (ents[j].Kind == "d") {
			return ents[i].Kind == "d"
		}
		return strings.ToLower(ents[i].Name) < strings.ToLower(ents[j].Name)
	})
	writeJSON(w, 200, map[string]any{"path": rp.clean, "entries": ents, "truncated": truncated})
}

// idNames caches uid/gid -> name lookups from /etc/passwd and /etc/group.
type idNames struct {
	mu     sync.Mutex
	at     time.Time
	users  map[uint32]string
	groups map[uint32]string
}

func parseIDs(file string) map[uint32]string {
	m := map[uint32]string{}
	f, err := os.Open(file)
	if err != nil {
		return m
	}
	defer f.Close()
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		p := strings.Split(sc.Text(), ":")
		if len(p) >= 3 {
			if id, err := strconv.ParseUint(p[2], 10, 32); err == nil {
				m[uint32(id)] = p[0]
			}
		}
	}
	return m
}

func (n *idNames) lookup(uid, gid uint32) (string, string) {
	n.mu.Lock()
	defer n.mu.Unlock()
	if n.users == nil || time.Since(n.at) > time.Minute {
		n.users, n.groups, n.at = parseIDs("/etc/passwd"), parseIDs("/etc/group"), time.Now()
	}
	u, g := n.users[uid], n.groups[gid]
	if u == "" {
		u = strconv.FormatUint(uint64(uid), 10)
	}
	if g == "" {
		g = strconv.FormatUint(uint64(gid), 10)
	}
	return u, g
}

func (b *fileBrowser) handleStat(w http.ResponseWriter, r *http.Request) {
	rp, err := b.resolve(r.URL.Query().Get("path"))
	if err != nil {
		fileErr(w, err)
		return
	}
	fi, err := os.Stat(rp.real)
	if err != nil {
		fileErr(w, err)
		return
	}
	e := entryOf(filepath.Dir(rp.link), filepath.Base(rp.link))
	if rp.clean == "/" {
		e.Name = "/"
	}
	out := map[string]any{"path": rp.clean, "entry": e, "mime": mimeOf(rp.link)}
	if st, ok := fi.Sys().(*syscall.Stat_t); ok {
		out["owner"], out["group"] = b.ids.lookup(st.Uid, st.Gid)
	}
	if fi.IsDir() {
		if f, _, err := openFile(rp.real); err == nil {
			names, _ := f.Readdirnames(maxDirEntries + 1)
			f.Close()
			out["items"] = len(names)
		}
	}
	writeJSON(w, 200, out)
}

func mimeOf(p string) string {
	ct := mime.TypeByExtension(strings.ToLower(filepath.Ext(p)))
	if ct == "" {
		ct = "application/octet-stream"
	}
	return ct
}

func isPseudo(real string) bool {
	for _, p := range []string{"/proc", "/sys"} {
		if real == p || strings.HasPrefix(real, p+"/") {
			return true
		}
	}
	return false
}

func attachment(w http.ResponseWriter, name string) {
	w.Header().Set("Content-Disposition", "attachment; filename*=UTF-8''"+url.PathEscape(name))
}

// handleRaw streams a file. Range requests are supported so media can seek and
// previews can fetch only the head of large files.
func (b *fileBrowser) handleRaw(w http.ResponseWriter, r *http.Request) {
	rp, err := b.resolve(r.URL.Query().Get("path"))
	if err != nil {
		fileErr(w, err)
		return
	}
	dl := r.URL.Query().Get("dl") == "1"
	if dl {
		if fi, err := os.Stat(rp.real); err == nil && fi.IsDir() {
			b.zipDir(w, rp.real, rp.name())
			return
		}
	}
	f, fi, err := openFile(rp.real)
	if err != nil {
		fileErr(w, err)
		return
	}
	defer f.Close()
	if !fi.Mode().IsRegular() {
		writeJSON(w, 400, map[string]string{"error": "Not a regular file"})
		return
	}
	h := w.Header()
	ct := mimeOf(rp.link)
	h.Set("Content-Type", ct)
	h.Set("Cache-Control", "private, no-cache")
	h.Set("X-Frame-Options", "SAMEORIGIN")
	// Files are untrusted content on our origin: a sandboxed CSP stops any
	// HTML/SVG from running script. PDFs need the browser's built-in viewer,
	// which does not work in a sandboxed document.
	if ct == "application/pdf" {
		h.Set("Content-Security-Policy", "frame-ancestors 'self'")
	} else {
		h.Set("Content-Security-Policy", "sandbox; default-src 'none'; img-src 'self' data:; media-src 'self'; style-src 'unsafe-inline'; frame-ancestors 'self'")
	}
	if dl {
		attachment(w, rp.name())
	}
	var rs io.ReadSeeker = f
	if isPseudo(rp.real) || fi.Size() == 0 {
		buf, err := readTimeout(f, maxPseudoRead, 3*time.Second)
		if err != nil {
			fileErr(w, err)
			return
		}
		rs = bytes.NewReader(buf)
	}
	http.ServeContent(w, r, "", fi.ModTime(), rs)
}

// readTimeout reads up to n bytes, giving up on files that block (some
// kernel interfaces never return EOF).
func readTimeout(f *os.File, n int64, d time.Duration) ([]byte, error) {
	type res struct {
		b   []byte
		err error
	}
	ch := make(chan res, 1)
	go func() {
		b, err := io.ReadAll(io.LimitReader(f, n))
		ch <- res{b, err}
	}()
	select {
	case r := <-ch:
		return r.b, r.err
	case <-time.After(d):
		return nil, errors.New("read timed out")
	}
}

var storedExt = map[string]bool{".zip": true, ".gz": true, ".tgz": true, ".xz": true, ".bz2": true, ".zst": true, ".7z": true, ".rar": true,
	".jpg": true, ".jpeg": true, ".png": true, ".gif": true, ".webp": true, ".avif": true, ".mp4": true, ".mkv": true, ".webm": true,
	".mov": true, ".mp3": true, ".m4a": true, ".ogg": true, ".opus": true, ".flac": true, ".jar": true, ".apk": true, ".deb": true}

// zipDir streams a folder as a zip without buffering it. Already-compressed
// files are stored, the rest use the fastest deflate level.
func (b *fileBrowser) zipDir(w http.ResponseWriter, dir, name string) {
	h := w.Header()
	h.Set("Content-Type", "application/zip")
	h.Set("Cache-Control", "no-store")
	attachment(w, name+".zip")
	zw := zip.NewWriter(w)
	zw.RegisterCompressor(zip.Deflate, func(out io.Writer) (io.WriteCloser, error) { return flate.NewWriter(out, flate.BestSpeed) })
	defer zw.Close()
	filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			if d != nil && d.IsDir() {
				return fs.SkipDir
			}
			return nil
		}
		for _, ps := range pseudoRoots {
			if p == ps && p != dir {
				return fs.SkipDir
			}
		}
		if p == b.secret || isPseudo(p) {
			return nil
		}
		rel, _ := filepath.Rel(dir, p)
		rel = filepath.ToSlash(filepath.Join(name, rel))
		if d.IsDir() {
			zw.CreateHeader(&zip.FileHeader{Name: rel + "/", Method: zip.Store})
			return nil
		}
		if !d.Type().IsRegular() {
			return nil
		}
		fi, err := d.Info()
		if err != nil {
			return nil
		}
		src, _, err := openFile(p)
		if err != nil {
			return nil
		}
		defer src.Close()
		fh, _ := zip.FileInfoHeader(fi)
		fh.Name, fh.Method = rel, zip.Deflate
		if storedExt[strings.ToLower(filepath.Ext(p))] {
			fh.Method = zip.Store
		}
		dst, err := zw.CreateHeader(fh)
		if err != nil {
			return err
		}
		_, err = io.Copy(dst, src)
		return err // a write error means the client went away
	})
}

type ArchiveEntry struct {
	Name  string `json:"name"`
	Size  int64  `json:"size"`
	Dir   bool   `json:"dir"`
	MTime int64  `json:"mtime"`
}

// handleArchive lists the contents of zip and tar(.gz/.bz2) archives.
func (b *fileBrowser) handleArchive(w http.ResponseWriter, r *http.Request) {
	rp, err := b.resolve(r.URL.Query().Get("path"))
	if err != nil {
		fileErr(w, err)
		return
	}
	f, fi, err := openFile(rp.real)
	if err != nil {
		fileErr(w, err)
		return
	}
	defer f.Close()
	if !fi.Mode().IsRegular() {
		writeJSON(w, 400, map[string]string{"error": "Not a regular file"})
		return
	}
	var ents []ArchiveEntry
	truncated := false
	low := strings.ToLower(rp.link)
	add := func(e ArchiveEntry) bool {
		if len(ents) >= maxArchiveEntries {
			truncated = true
			return false
		}
		ents = append(ents, e)
		return true
	}
	// archive/zip parses every central directory entry up front, which for
	// huge archives costs more memory than PiMon is allowed. Walk only as
	// many headers as we will show.
	var zents []ArchiveEntry
	total, cdOff, isZip := zipDirectory(f, fi.Size())
	if isZip {
		var err error
		if zents, err = listZip(f, fi.Size(), cdOff, maxArchiveEntries); err != nil {
			isZip = false
			if total <= 20000 {
				if zr, zerr := zip.NewReader(f, fi.Size()); zerr == nil {
					isZip = true
					for _, zf := range zr.File {
						zents = append(zents, ArchiveEntry{zf.Name, int64(zf.UncompressedSize64), strings.HasSuffix(zf.Name, "/"), zf.Modified.Unix()})
					}
				}
			}
		}
	}
	if isZip {
		for _, e := range zents {
			if !add(e) {
				break
			}
		}
		if uint64(len(ents)) < total {
			truncated = true
		}
	} else {
		var rd io.Reader = bufio.NewReader(f)
		switch {
		case strings.HasSuffix(low, ".gz"), strings.HasSuffix(low, ".tgz"):
			gz, err := gzip.NewReader(rd)
			if err != nil {
				writeJSON(w, 400, map[string]string{"error": "Unreadable archive: " + err.Error()})
				return
			}
			defer gz.Close()
			rd = gz
		case strings.HasSuffix(low, ".bz2"), strings.HasSuffix(low, ".tbz2"), strings.HasSuffix(low, ".tbz"):
			rd = bzip2.NewReader(rd)
		}
		tr := tar.NewReader(rd)
		deadline := time.Now().Add(5 * time.Second)
		for time.Now().Before(deadline) {
			h, err := tr.Next()
			if err == io.EOF {
				break
			}
			if err != nil {
				if len(ents) == 0 {
					writeJSON(w, 400, map[string]string{"error": "Unsupported or corrupt archive"})
					return
				}
				truncated = true
				break
			}
			if !add(ArchiveEntry{h.Name, h.Size, h.Typeflag == tar.TypeDir, h.ModTime.Unix()}) {
				break
			}
		}
		if !time.Now().Before(deadline) {
			truncated = true
		}
	}
	writeJSON(w, 200, map[string]any{"entries": ents, "truncated": truncated})
}

// zipDirectory finds the end-of-central-directory record and returns the
// entry count and central directory offset.
func zipDirectory(f io.ReaderAt, size int64) (total, off uint64, ok bool) {
	n := int64(22 + 65535)
	if n > size {
		n = size
	}
	if n < 22 {
		return
	}
	buf := make([]byte, n)
	if _, err := f.ReadAt(buf, size-n); err != nil && err != io.EOF {
		return
	}
	i := bytes.LastIndex(buf, []byte("PK\x05\x06"))
	if i < 0 || len(buf)-i < 22 {
		return
	}
	le := binary.LittleEndian
	total, off = uint64(le.Uint16(buf[i+10:])), uint64(le.Uint32(buf[i+16:]))
	if total == 0xffff || off == 0xffffffff {
		// zip64: locator sits just before the EOCD record
		loc := make([]byte, 20)
		at := size - n + int64(i) - 20
		if at < 0 {
			return
		}
		if _, err := f.ReadAt(loc, at); err != nil || string(loc[:4]) != "PK\x06\x07" {
			return
		}
		rec := make([]byte, 56)
		if _, err := f.ReadAt(rec, int64(le.Uint64(loc[8:]))); err != nil || string(rec[:4]) != "PK\x06\x06" {
			return
		}
		total, off = le.Uint64(rec[32:]), le.Uint64(rec[48:])
	}
	return total, off, off < uint64(size)
}

// listZip reads at most max central directory headers starting at off.
func listZip(f io.ReaderAt, size int64, off uint64, max int) ([]ArchiveEntry, error) {
	br := bufio.NewReader(io.NewSectionReader(f, int64(off), size-int64(off)))
	le := binary.LittleEndian
	var out []ArchiveEntry
	hdr := make([]byte, 46)
	for len(out) < max {
		if _, err := io.ReadFull(br, hdr[:4]); err != nil {
			break
		}
		if string(hdr[:4]) != "PK\x01\x02" {
			if len(out) == 0 {
				return nil, errors.New("bad central directory")
			}
			break
		}
		if _, err := io.ReadFull(br, hdr[4:]); err != nil {
			return out, nil
		}
		nl, xl, cl := int(le.Uint16(hdr[28:])), int(le.Uint16(hdr[30:])), int(le.Uint16(hdr[32:]))
		rest := make([]byte, nl+xl+cl)
		if _, err := io.ReadFull(br, rest); err != nil {
			return out, nil
		}
		name := string(rest[:nl])
		usize := uint64(le.Uint32(hdr[24:]))
		if usize == 0xffffffff {
			for x := rest[nl : nl+xl]; len(x) >= 4; {
				id, l := le.Uint16(x), int(le.Uint16(x[2:]))
				if len(x) < 4+l {
					break
				}
				if id == 1 && l >= 8 {
					usize = le.Uint64(x[4:])
					break
				}
				x = x[4+l:]
			}
		}
		dt, dd := le.Uint16(hdr[12:]), le.Uint16(hdr[14:])
		mt := time.Date(int(dd>>9)+1980, time.Month(dd>>5&0xf), int(dd&0x1f), int(dt>>11), int(dt>>5&0x3f), int(dt&0x1f)*2, 0, time.Local)
		out = append(out, ArchiveEntry{name, int64(usize), strings.HasSuffix(name, "/"), mt.Unix()})
	}
	return out, nil
}
