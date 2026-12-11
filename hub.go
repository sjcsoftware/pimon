package main

import (
	"encoding/json"
	"log"
	"sync"
	"time"
)

// topic collects one kind of snapshot on an interval, but only while at least
// one client is subscribed. With no viewers PiMon does no collection work.
type topic struct {
	name     string
	interval time.Duration
	collect  func() (any, error)

	mu      sync.Mutex
	subs    map[chan []byte]struct{}
	last    []byte
	lastAt  time.Time
	running bool
	kick    chan struct{}
}

func newTopic(name string, interval time.Duration, collect func() (any, error)) *topic {
	return &topic{name: name, interval: interval, collect: collect, subs: map[chan []byte]struct{}{}, kick: make(chan struct{}, 1)}
}

func (t *topic) subscribe() chan []byte {
	ch := make(chan []byte, 1)
	t.mu.Lock()
	t.subs[ch] = struct{}{}
	if t.last != nil && time.Since(t.lastAt) < t.interval {
		ch <- t.last
	}
	if !t.running {
		t.running = true
		go t.loop()
	}
	t.mu.Unlock()
	return ch
}

func (t *topic) unsubscribe(ch chan []byte) {
	t.mu.Lock()
	delete(t.subs, ch)
	t.mu.Unlock()
}

// refresh asks the loop to collect immediately (e.g. after a start/stop action).
func (t *topic) refresh() {
	select {
	case t.kick <- struct{}{}:
	default:
	}
}

func (t *topic) loop() {
	tick := time.NewTicker(t.interval)
	defer tick.Stop()
	for {
		t.run()
		select {
		case <-tick.C:
		case <-t.kick:
		}
		t.mu.Lock()
		if len(t.subs) == 0 {
			t.running = false
			t.mu.Unlock()
			return
		}
		t.mu.Unlock()
	}
}

func (t *topic) run() {
	v, err := t.collect()
	if err != nil {
		log.Printf("%s: %v", t.name, err)
		v = map[string]string{"error": err.Error()}
	}
	b, err := json.Marshal(v)
	if err != nil {
		log.Printf("%s: marshal: %v", t.name, err)
		return
	}
	t.mu.Lock()
	t.last, t.lastAt = b, time.Now()
	for ch := range t.subs {
		select {
		case ch <- b:
		default: // slow client: drop the stale value and replace it
			select {
			case <-ch:
			default:
			}
			select {
			case ch <- b:
			default:
			}
		}
	}
	t.mu.Unlock()
}

// history keeps a short ring of compact system samples so charts are filled
// immediately when a page is opened.
type history struct {
	mu   sync.Mutex
	size int
	buf  [][8]float64 // t, cpu, mem%, rx, tx, read, write, temp
	pos  int
	full bool
}

func newHistory(n int) *history { return &history{size: n, buf: make([][8]float64, n)} }

func (h *history) add(s *SystemSnap) {
	var mem, temp, rd, wr float64
	if s.Mem.Total > 0 {
		mem = float64(s.Mem.Used) / float64(s.Mem.Total) * 100
	}
	if s.CPU.Temp != nil {
		temp = *s.CPU.Temp
	}
	for _, d := range s.Disks {
		rd += d.Read
		wr += d.Write
	}
	h.mu.Lock()
	h.buf[h.pos] = [8]float64{float64(s.T), s.CPU.Usage, mem, s.Net.RX, s.Net.TX, rd, wr, temp}
	h.pos = (h.pos + 1) % h.size
	if h.pos == 0 {
		h.full = true
	}
	h.mu.Unlock()
}

func (h *history) snapshot() [][8]float64 {
	h.mu.Lock()
	defer h.mu.Unlock()
	if !h.full {
		return append(make([][8]float64, 0, h.pos), h.buf[:h.pos]...)
	}
	out := make([][8]float64, 0, h.size)
	out = append(out, h.buf[h.pos:]...)
	return append(out, h.buf[:h.pos]...)
}

func (t *topic) active() bool {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.running
}
