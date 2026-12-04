package main

import (
	"sync"
	"time"
)

// ─────────────────────────────────────────────────────────────
//  ConnectionMonitor — live HTTP/WebSocket traffic feed for
//  the monitor user (no.python). Ported from chat_service.py.
// ─────────────────────────────────────────────────────────────

// MonitorEvent is one logged request or websocket action.
type MonitorEvent struct {
	ID       int     `json:"id"`
	Time     string  `json:"time"`
	TS       float64 `json:"ts"`
	IP       string  `json:"ip"`
	Method   string  `json:"method,omitempty"`
	Path     string  `json:"path,omitempty"`
	Status   int     `json:"status,omitempty"`
	UA       string  `json:"ua"`
	Ref      string  `json:"ref,omitempty"`
	Username string  `json:"username,omitempty"`
	Token    string  `json:"token,omitempty"`
	Action   string  `json:"action,omitempty"`
}

// IPStats aggregates all requests from one IP.
type IPStats struct {
	IP      string
	Count   int
	First   float64
	Last    float64
	Paths   map[string]int
	UAs     map[string]bool
	Blocked bool
}

// ActiveWS describes one live websocket connection.
type ActiveWS struct {
	Token    string  `json:"token"`
	IP       string  `json:"ip"`
	Username string  `json:"username"`
	TS       float64 `json:"ts"`
	UA       string  `json:"ua"`
}

// Monitor holds everything the live monitor shows.
type Monitor struct {
	mu          sync.Mutex
	httpEvents  []MonitorEvent
	wsEvents    []MonitorEvent
	active      map[string]*ActiveWS
	stats       map[string]*IPStats
	subscribers map[string]bool // session tokens watching the monitor
	blocked     map[string]bool
	nextID      int
	httpTotal   int
	wsTotal     int
	started     time.Time
}

// monitor is the single monitor instance.
var monitor = newMonitor()

func newMonitor() *Monitor {
	return &Monitor{
		active:      map[string]*ActiveWS{},
		stats:       map[string]*IPStats{},
		subscribers: map[string]bool{},
		blocked:     map[string]bool{},
		started:     time.Now(),
	}
}

// logHTTP records one HTTP request and pushes it to subscribers.
func (m *Monitor) logHTTP(ip, method, path string, status int, ua, ref string) {
	m.mu.Lock()
	m.httpTotal++
	m.nextID++
	evt := MonitorEvent{
		ID: m.nextID, Time: clock(), TS: now(),
		IP: ip, Method: method, Path: path, Status: status,
		UA: ua, Ref: truncate(ref, 120),
	}
	m.httpEvents = appendRing(m.httpEvents, evt)
	st, ok := m.stats[ip]
	if !ok {
		st = &IPStats{IP: ip, First: evt.TS, Paths: map[string]int{}, UAs: map[string]bool{}, Blocked: m.blocked[ip]}
		m.stats[ip] = st
	}
	st.Count++
	st.Last = evt.TS
	st.Paths[path]++
	if ua != "" {
		st.UAs[truncate(ua, 60)] = true
	}
	subs := m.subscriberTokensLocked()
	m.mu.Unlock()

	hub.sendToTokens(subs, map[string]any{"type": "monitor_http", "event": evt})
}

// logWS records a websocket connect/disconnect.
func (m *Monitor) logWS(ip, username, token, action, ua string) {
	m.mu.Lock()
	m.wsTotal++
	m.nextID++
	shortTok := ""
	if token != "" {
		shortTok = truncate(token, 10) + "…"
	}
	evt := MonitorEvent{
		ID: m.nextID, Time: clock(), TS: now(),
		IP: ip, Username: username, Token: shortTok, Action: action, UA: ua,
	}
	m.wsEvents = appendRing(m.wsEvents, evt)
	if action == "connect" {
		m.active[token] = &ActiveWS{Token: shortTok, IP: ip, Username: username, TS: evt.TS, UA: ua}
	} else {
		delete(m.active, token)
	}
	subs := m.subscriberTokensLocked()
	m.mu.Unlock()

	hub.sendToTokens(subs, map[string]any{"type": "monitor_ws", "event": evt})
}

// snapshot builds the full current state for the monitor UI.
func (m *Monitor) snapshot() map[string]any {
	m.mu.Lock()
	defer m.mu.Unlock()

	httpCopy := make([]MonitorEvent, len(m.httpEvents))
	copy(httpCopy, m.httpEvents)
	wsCopy := make([]MonitorEvent, len(m.wsEvents))
	copy(wsCopy, m.wsEvents)

	active := make([]ActiveWS, 0, len(m.active))
	for _, a := range m.active {
		active = append(active, *a)
	}

	type ipOut struct {
		IP       string     `json:"ip"`
		Count    int        `json:"count"`
		First    float64    `json:"first"`
		Last     float64    `json:"last"`
		Blocked  bool       `json:"blocked"`
		TopPaths [][2]any   `json:"top_paths"`
		UAs      []string   `json:"uas"`
	}
	ips := make([]ipOut, 0, len(m.stats))
	for _, st := range m.stats {
		entry := ipOut{IP: st.IP, Count: st.Count, First: st.First, Last: st.Last, Blocked: m.blocked[st.IP]}
		for path, count := range st.Paths {
			entry.TopPaths = append(entry.TopPaths, [2]any{path, count})
		}
		// sort by count, keep top 5 (like collections.Counter.most_common)
		for i := 0; i < len(entry.TopPaths); i++ {
			for j := i + 1; j < len(entry.TopPaths); j++ {
				if entry.TopPaths[j][1].(int) > entry.TopPaths[i][1].(int) {
					entry.TopPaths[i], entry.TopPaths[j] = entry.TopPaths[j], entry.TopPaths[i]
				}
			}
		}
		if len(entry.TopPaths) > 5 {
			entry.TopPaths = entry.TopPaths[:5]
		}
		for ua := range st.UAs {
			entry.UAs = append(entry.UAs, ua)
			if len(entry.UAs) >= 3 {
				break
			}
		}
		ips = append(ips, entry)
	}
	// sort IPs by request count, busiest first
	for i := 0; i < len(ips); i++ {
		for j := i + 1; j < len(ips); j++ {
			if ips[j].Count > ips[i].Count {
				ips[i], ips[j] = ips[j], ips[i]
			}
		}
	}

	return map[string]any{
		"type":    "monitor_snapshot",
		"http":    httpCopy,
		"ws":      wsCopy,
		"active":  active,
		"ips":     ips,
		"counters": map[string]any{
			"http_total": m.httpTotal, "ws_total": m.wsTotal,
			"unique_ips": len(m.stats), "active_ws": len(m.active),
			"uptime": int(time.Since(m.started).Seconds()),
		},
	}
}

// clear empties the event buffers (counters restart too).
func (m *Monitor) clear() {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.httpEvents = nil
	m.wsEvents = nil
	m.httpTotal = 0
	m.wsTotal = 0
}

func (m *Monitor) blockIP(ip string)   { m.mu.Lock(); m.blocked[ip] = true; m.mu.Unlock() }
func (m *Monitor) unblockIP(ip string) { m.mu.Lock(); delete(m.blocked, ip); m.mu.Unlock() }
func (m *Monitor) isBlocked(ip string) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.blocked[ip]
}

// subscriberTokensLocked copies the subscriber list (caller holds the lock).
func (m *Monitor) subscriberTokensLocked() []string {
	tokens := make([]string, 0, len(m.subscribers))
	for t := range m.subscribers {
		tokens = append(tokens, t)
	}
	return tokens
}

// appendRing appends to a slice and keeps at most maxEntries items.
func appendRing(list []MonitorEvent, evt MonitorEvent) []MonitorEvent {
	list = append(list, evt)
	if len(list) > 800 {
		list = list[len(list)-800:]
	}
	return list
}
