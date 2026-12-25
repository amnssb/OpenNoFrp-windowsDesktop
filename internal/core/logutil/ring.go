package logutil

import (
	"context"
	"fmt"
	"log/slog"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"
)

// DefaultRingCapacity is the default number of recent log records retained in memory.
const DefaultRingCapacity = 1000

const (
	ringTimestampLayout   = "2006-01-02T15:04:05.000Z07:00"
	subscriberChannelSize = 256
)

// LogRecord represents one structured log entry stored in a RingBuffer and streamed to the GUI.
type LogRecord struct {
	Seq       uint64 `json:"seq"`
	Timestamp string `json:"timestamp"`
	Level     string `json:"level"`
	Module    string `json:"module"`
	Message   string `json:"message"`
}

// RingBuffer stores the most recent log records in memory and fans out new records
// to live subscribers without blocking writers.
type RingBuffer struct {
	mu      sync.Mutex
	entries []LogRecord
	cap     int
	head    int // next write position
	count   int
	nextSeq uint64

	nextSubID uint64
	subs      map[uint64]chan LogRecord
}

// NewRingBuffer creates a thread-safe RingBuffer with the given capacity.
// If capacity <= 0, DefaultRingCapacity (1000) is used.
func NewRingBuffer(capacity int) *RingBuffer {
	if capacity <= 0 {
		capacity = DefaultRingCapacity
	}
	return &RingBuffer{
		entries: make([]LogRecord, capacity),
		cap:     capacity,
		subs:    make(map[uint64]chan LogRecord),
	}
}

// Add appends a new log record with the current timestamp and broadcasts it to subscribers.
func (r *RingBuffer) Add(level, module, message string) LogRecord {
	return r.AddRecord(LogRecord{
		Timestamp: time.Now().Format(ringTimestampLayout),
		Level:     level,
		Module:    module,
		Message:   message,
	})
}

// AddRecord appends a prepared LogRecord (assigning a monotonic Seq and defaulting
// empty Timestamp/Level fields) and broadcasts it to all active subscribers.
func (r *RingBuffer) AddRecord(rec LogRecord) LogRecord {
	r.mu.Lock()
	defer r.mu.Unlock()

	r.ensureInitLocked()

	r.nextSeq++
	rec.Seq = r.nextSeq
	if rec.Timestamp == "" {
		rec.Timestamp = time.Now().Format(ringTimestampLayout)
	}
	if rec.Level == "" {
		rec.Level = "INFO"
	}

	r.entries[r.head] = rec
	r.head = (r.head + 1) % r.cap
	if r.count < r.cap {
		r.count++
	}

	for _, ch := range r.subs {
		select {
		case ch <- rec:
		default:
			// Drop for slow subscriber so logging never blocks the dataplane.
		}
	}
	return rec
}

// Snapshot returns stored log records in chronological order (oldest to newest).
// If limit > 0 and smaller than the stored count, only the most recent limit records are returned.
func (r *RingBuffer) Snapshot(limit int) []LogRecord {
	r.mu.Lock()
	defer r.mu.Unlock()

	if r.count == 0 {
		return []LogRecord{}
	}

	n := r.count
	if limit > 0 && limit < n {
		n = limit
	}

	out := make([]LogRecord, n)
	// Index of the oldest record currently retained in the ring.
	oldest := (r.head - r.count + r.cap) % r.cap
	start := (oldest + (r.count - n)) % r.cap
	for i := 0; i < n; i++ {
		out[i] = r.entries[(start+i)%r.cap]
	}
	return out
}

// Subscribe registers a live subscriber channel for newly added LogRecords.
// Call the returned unsubscribe function when done to close the channel and release resources.
func (r *RingBuffer) Subscribe() (<-chan LogRecord, func()) {
	r.mu.Lock()
	r.ensureInitLocked()
	r.nextSubID++
	id := r.nextSubID
	ch := make(chan LogRecord, subscriberChannelSize)
	r.subs[id] = ch
	r.mu.Unlock()

	var once sync.Once
	unsubscribe := func() {
		once.Do(func() {
			r.mu.Lock()
			if existing, ok := r.subs[id]; ok {
				delete(r.subs, id)
				close(existing)
			}
			r.mu.Unlock()
		})
	}
	return ch, unsubscribe
}

// Clear empties all retained records from the ring buffer while keeping Seq monotonic.
func (r *RingBuffer) Clear() {
	r.mu.Lock()
	defer r.mu.Unlock()

	for i := range r.entries {
		r.entries[i] = LogRecord{}
	}
	r.head = 0
	r.count = 0
}

func (r *RingBuffer) ensureInitLocked() {
	if r.cap <= 0 {
		r.cap = DefaultRingCapacity
		r.entries = make([]LogRecord, r.cap)
	}
	if r.subs == nil {
		r.subs = make(map[uint64]chan LogRecord)
	}
}

type prefixedAttr struct {
	prefix string
	attr   slog.Attr
}

// ringHandler forwards slog records simultaneously to a RingBuffer and an optional next slog.Handler.
type ringHandler struct {
	ring   *RingBuffer
	module string
	next   slog.Handler
	groups []string
	attrs  []prefixedAttr
}

// NewRingHandler returns an slog.Handler that mirrors emitted log records into ring
// (tagged with module) while forwarding all calls to next (if non-nil).
func NewRingHandler(ring *RingBuffer, module string, next slog.Handler) slog.Handler {
	return &ringHandler{
		ring:   ring,
		module: strings.TrimSpace(module),
		next:   next,
	}
}

func (h *ringHandler) Enabled(ctx context.Context, level slog.Level) bool {
	if h.next != nil {
		return h.next.Enabled(ctx, level)
	}
	return true
}

func (h *ringHandler) Handle(ctx context.Context, r slog.Record) error {
	var err error
	if h.next != nil {
		err = h.next.Handle(ctx, r)
	}
	if h.ring != nil {
		ts := r.Time
		if ts.IsZero() {
			ts = time.Now()
		}
		module := h.module
		if module == "" {
			module = "core"
		}
		h.ring.AddRecord(LogRecord{
			Timestamp: ts.Format(ringTimestampLayout),
			Level:     r.Level.String(),
			Module:    module,
			Message:   h.formatMessage(r),
		})
	}
	return err
}

func (h *ringHandler) WithAttrs(attrs []slog.Attr) slog.Handler {
	prefix := strings.Join(h.groups, ".")
	combined := append([]prefixedAttr(nil), h.attrs...)
	for _, a := range attrs {
		combined = append(combined, prefixedAttr{prefix: prefix, attr: a})
	}
	cloned := &ringHandler{
		ring:   h.ring,
		module: h.module,
		groups: append([]string(nil), h.groups...),
		attrs:  combined,
	}
	if h.next != nil {
		cloned.next = h.next.WithAttrs(attrs)
	}
	return cloned
}

func (h *ringHandler) WithGroup(name string) slog.Handler {
	if name == "" {
		return h
	}
	cloned := &ringHandler{
		ring:   h.ring,
		module: h.module,
		groups: append(append([]string(nil), h.groups...), name),
		attrs:  append([]prefixedAttr(nil), h.attrs...),
	}
	if h.next != nil {
		cloned.next = h.next.WithGroup(name)
	}
	return cloned
}

func (h *ringHandler) formatMessage(r slog.Record) string {
	var sb strings.Builder
	sb.WriteString(r.Message)

	prefix := strings.Join(h.groups, ".")
	for _, pa := range h.attrs {
		appendFormattedAttr(&sb, pa.prefix, pa.attr)
	}
	r.Attrs(func(a slog.Attr) bool {
		appendFormattedAttr(&sb, prefix, a)
		return true
	})
	return sb.String()
}

func appendFormattedAttr(sb *strings.Builder, prefix string, a slog.Attr) {
	a.Value = a.Value.Resolve()
	if a.Equal(slog.Attr{}) {
		return
	}
	key := a.Key
	if prefix != "" {
		if key != "" {
			key = prefix + "." + key
		} else {
			key = prefix
		}
	}
	if a.Value.Kind() == slog.KindGroup {
		for _, sub := range a.Value.Group() {
			appendFormattedAttr(sb, key, sub)
		}
		return
	}
	if sb.Len() > 0 {
		sb.WriteByte(' ')
	}
	sb.WriteString(key)
	sb.WriteByte('=')
	val := formatAttrValue(a.Value)
	if needsQuoting(val) {
		sb.WriteString(strconv.Quote(val))
	} else {
		sb.WriteString(val)
	}
}

func formatAttrValue(v slog.Value) string {
	switch v.Kind() {
	case slog.KindString:
		return v.String()
	case slog.KindTime:
		return v.Time().Format(time.RFC3339)
	default:
		return fmt.Sprint(v.Any())
	}
}

func needsQuoting(s string) bool {
	if s == "" {
		return true
	}
	for _, r := range s {
		if r <= ' ' || r == '"' || r == '=' {
			return true
		}
	}
	return false
}

var (
	reClientSecretKV = regexp.MustCompile(`(client_secret\s*=\s*")[^"]+(")`)
	reTokenKV        = regexp.MustCompile(`(token\s*=\s*")[^"]+(")`)
	rePrefixedToken  = regexp.MustCompile(`onfr_vpn_[A-Za-z0-9_-]+|onfr_[A-Za-z0-9_-]+`)
)

// RedactSensitive masks OpenNoFrp tokens, temporary VPN tokens, and TOML credential
// secrets in text for safe diagnostic log export.
func RedactSensitive(text string) string {
	if text == "" {
		return ""
	}
	out := reClientSecretKV.ReplaceAllString(text, `${1}***${2}`)
	out = reTokenKV.ReplaceAllString(out, `${1}***${2}`)
	out = rePrefixedToken.ReplaceAllStringFunc(out, func(match string) string {
		if strings.HasPrefix(match, "onfr_vpn_") {
			return "onfr_vpn_***"
		}
		return "onfr_***"
	})
	return out
}
