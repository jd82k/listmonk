// Package sendlimit counts the messages each channel (SMTP server or messenger,
// called a server here) sends and picks a server that is still within its
// sending limits (eg: 10 a second, 100 a day).
//
// Counts are kept in memory by the millisecond, in buckets of at most a tenth of
// a server's shortest limit, and no span of a limit's length ever has more than
// its count. Counts are also written to the database per minute, so that a
// restart does not reset the limits of a minute or longer.
package sendlimit

import (
	"errors"
	"fmt"
	"log"
	"math"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

const (
	// Campaign is a campaign message, including a campaign's test message.
	Campaign Kind = iota

	// System is any other message: opt-in confirmations, login codes,
	// notifications and transactional messages.
	System
)

const (
	// MaxDuration is the longest window a limit may have.
	MaxDuration = 366 * 24 * time.Hour

	// persistFrom is the shortest window whose counts are written to the database.
	persistFrom = time.Minute

	// minWait is the shortest wait, in milliseconds, waitFor returns.
	minWait = 10

	// cooldown is how long a server that failed to send is used only after the others.
	cooldown = time.Minute

	// FlushEvery is how often the counts of sent messages are written to the
	// database (Run), in one row per server and minute: a write per server a
	// second at most, and at most a second of counts lost if listmonk is killed.
	FlushEvery = time.Second

	// pruneEvery is how often old counts are deleted from the database.
	pruneEvery = time.Hour

	// keepAtLeast is how long counts are kept even if no limit needs them, so that
	// a server turned off for a while still has them when turned on again.
	keepAtLeast = 31 * 24 * time.Hour
)

// ErrLimited is returned when every server that may send a message is at its limits.
var ErrLimited = errors.New("every channel this message may go through has reached its sending limits")

// windows says which of a server's limits waitFor looks at.
type windows int

const (
	allWindows windows = iota
	longWindows
	shortWindows
)

// Kind is the kind of a message.
type Kind int

// Limit is one sending limit of a server: at most Count messages in any Duration.
type Limit struct {
	Count    int    `json:"count"`
	Duration string `json:"duration"`
}

// Config is the sending configuration of one server.
type Config struct {
	Limits []Limit

	// Reserve is the number of messages in every limit of a minute or longer that
	// campaigns leave for other messages (system and transactional).
	Reserve int

	// Priority orders the servers: lower ones are used first.
	Priority int
}

// Usage is the count of a server's messages in one minute, as stored.
type Usage struct {
	Channel string    `db:"channel"`
	Minute  time.Time `db:"minute"`
	Count   int       `db:"count"`
}

// Store keeps the per-minute counts.
type Store interface {
	GetUsage(server string, since time.Time) ([]Usage, error)
	AddUsage(server string, minute time.Time, count int) error
	PruneUsage(before time.Time) error
}

// WindowUsage is how much of one limit a server has used.
type WindowUsage struct {
	Count    int    `json:"count"`
	Duration string `json:"duration"`
	Used     int    `json:"used"`
}

// Hold is a sending slot taken on a server. It is counted as sent until it is
// released.
type Hold struct {
	server string
	at     int64 // the first millisecond of the bucket it is counted in
	kept   bool

	// held is true while the slot is only taken in the limits of a minute or
	// longer, before Start counts the message when it is sent.
	held bool
}

// Server returns the ID of the server the slot is on.
func (h *Hold) Server() string {
	return h.server
}

type usageKey struct {
	server string
	minute int64 // unix seconds
}

// bucket counts the messages sent from its first to its last millisecond (unix).
// Its messages leave a window only once the last of them is older than the
// window, so that no span of the window's length has more than its count.
type bucket struct {
	first, last int64
	n           int
}

type window struct {
	limit Limit
	dur   int64 // milliseconds
	max   int

	// head is the index of the first bucket in the window and count the
	// number of messages in it.
	head  int
	count int
}

type server struct {
	id       string
	priority int
	reserve  int
	windows  []*window
	persist  bool
	buckets  []bucket

	// span is how long after its first message a bucket takes more: a tenth of
	// the server's shortest limit, at most a second.
	span int64

	// held is the number of campaign messages queued with a Hold that are not
	// sent yet: they count in the limits of a minute or longer only.
	held int

	// systemWaiting is the number of system messages waiting for room that may
	// use this server: campaign messages give way to them in its limits shorter
	// than a minute (Start, pick).
	systemWaiting int

	lastUsed  int64 // unix nanoseconds, for round robin
	coolUntil time.Time
}

// Registry keeps the counts of all servers. It is safe for concurrent use.
type Registry struct {
	mu      sync.Mutex
	servers map[string]*server
	pending map[usageKey]int // sent, not written to the store yet

	flushMu  sync.Mutex // one Flush at a time
	stop     chan struct{}
	stopOnce sync.Once
	running  atomic.Bool   // Run has started
	done     chan struct{} // closed when Run returns

	store     Store
	log       *log.Logger
	now       func() time.Time
	lastPrune time.Time
}

// New returns a Registry. store may be nil, to keep counts in memory only.
func New(store Store, lo *log.Logger) *Registry {
	return &Registry{
		servers: make(map[string]*server),
		pending: make(map[usageKey]int),
		stop:    make(chan struct{}),
		done:    make(chan struct{}),
		store:   store,
		log:     lo,
		now:     time.Now,
	}
}

// ParseDuration parses a limit's window: a Go duration (1s, 30m, 24h) or a
// number of days (30d).
func ParseDuration(s string) (time.Duration, error) {
	s = strings.TrimSpace(s)
	if n, ok := strings.CutSuffix(s, "d"); ok {
		days, err := strconv.Atoi(n)
		if err != nil {
			return 0, fmt.Errorf("invalid duration %q", s)
		}
		return time.Duration(days) * 24 * time.Hour, nil
	}
	return time.ParseDuration(s)
}

// ValidateLimit returns an error if a limit cannot be used.
func ValidateLimit(l Limit) error {
	if l.Count < 1 || l.Count > 1_000_000_000 {
		return errors.New("count must be between 1 and 1000000000")
	}
	d, err := ParseDuration(l.Duration)
	if err != nil {
		return errors.New("duration must be like 1s, 30m, 24h or 30d")
	}
	if d < time.Second || d > MaxDuration || d%time.Second != 0 {
		return errors.New("duration must be whole seconds, from 1s to 366d")
	}
	return nil
}

// Register adds a server, or updates it if it was added before. A server with
// limits of a minute or longer loads its counts from the store.
func (r *Registry) Register(id string, cfg Config) error {
	s := &server{id: id, priority: cfg.Priority, reserve: max(cfg.Reserve, 0), span: 1000}

	var longest int64
	for _, l := range cfg.Limits {
		if err := ValidateLimit(l); err != nil {
			return fmt.Errorf("channel %s: limit %d/%s: %v", id, l.Count, l.Duration, err)
		}
		d, _ := ParseDuration(l.Duration)
		w := &window{limit: l, dur: d.Milliseconds(), max: l.Count}
		s.windows = append(s.windows, w)
		s.span = min(s.span, w.dur/10)
		if d >= persistFrom {
			s.persist = true
		}
		longest = max(longest, w.dur)
	}

	r.mu.Lock()
	defer r.mu.Unlock()

	// Registered before (the same server in another messenger): keep its counts.
	if old, ok := r.servers[id]; ok {
		s.buckets, s.lastUsed, s.coolUntil, s.held = old.buckets, old.lastUsed, old.coolUntil, old.held
		s.systemWaiting = old.systemWaiting
		r.servers[id] = s
		s.recount()
		return nil
	}

	if s.persist && r.store != nil {
		now := r.now()
		// A minute before the window too: a row counts at the end of its minute.
		rows, err := r.store.GetUsage(id, now.Add(-time.Duration(longest)*time.Millisecond-time.Minute))
		if err != nil {
			r.logf("error loading the sending counts of %s, starting from 0: %v", id, err)
		}

		// A minute's count is placed at the end of its minute so that it leaves
		// the window no earlier than it should, but never in the future.
		nowMs := now.UnixMilli()
		for _, u := range rows {
			if u.Count < 1 {
				continue
			}
			at := min(u.Minute.UnixMilli()+time.Minute.Milliseconds()-1, nowMs)
			if n := len(s.buckets); n > 0 && s.buckets[n-1].last >= at {
				s.buckets[n-1].n += u.Count
			} else {
				s.buckets = append(s.buckets, bucket{first: at, last: at, n: u.Count})
			}
		}
	}

	r.servers[id] = s
	s.recount()
	return nil
}

// Prune deletes counts older than every server's longest limit, and at least a
// month old, from the store.
func (r *Registry) Prune() {
	r.mu.Lock()
	longest := keepAtLeast.Milliseconds()
	for _, s := range r.servers {
		if !s.persist {
			continue
		}
		for _, w := range s.windows {
			longest = max(longest, w.dur)
		}
	}
	now := r.now()
	r.lastPrune = now
	r.mu.Unlock()

	if r.store == nil {
		return
	}
	if err := r.store.PruneUsage(now.Add(-time.Duration(longest)*time.Millisecond - time.Minute)); err != nil {
		r.logf("error deleting old sending counts: %v", err)
	}
}

// Pick takes a slot on the first server in ids, by priority, that is within its
// limits for the kind of message, skipping the servers in skip. Servers that failed
// in the last minute come last. If none is within its limits, it returns how long
// until the first one is, or 0 if none of them ever will be.
func (r *Registry) Pick(ids []string, kind Kind, skip map[string]bool) (*Hold, time.Duration) {
	return r.pick(ids, kind, skip, false, false)
}

// PickGivingWay is Pick for a campaign message that gives way to system messages
// waiting for room: a server with one waiting and a limit shorter than a minute
// counts as full for a second.
func (r *Registry) PickGivingWay(ids []string, kind Kind, skip map[string]bool) (*Hold, time.Duration) {
	return r.pick(ids, kind, skip, false, kind == Campaign)
}

// HoldFor takes a slot for a campaign message that is queued to be sent later,
// on the first server, in Pick's order, with room in its limits of a minute or
// longer. Its shorter limits are checked when it is sent: Start.
func (r *Registry) HoldFor(ids []string, kind Kind) (*Hold, time.Duration) {
	return r.pick(ids, kind, nil, true, false)
}

func (r *Registry) pick(ids []string, kind Kind, skip map[string]bool, hold, giveWay bool) (*Hold, time.Duration) {
	r.mu.Lock()
	defer r.mu.Unlock()

	now := r.now()
	nowMs := now.UnixMilli()

	var (
		best *server
		wait = time.Duration(math.MaxInt64)
	)
	for _, id := range ids {
		s, ok := r.servers[id]
		if !ok || skip[id] {
			continue
		}
		s.advance(nowMs)

		which := allWindows
		if hold {
			which = longWindows
		}
		w, never := s.waitFor(kind, nowMs, which)
		if never {
			continue
		}
		if w == 0 && giveWay && s.systemWaiting > 0 && s.hasShort() {
			w = time.Second
		}
		if w > 0 {
			wait = min(wait, w)
			continue
		}

		if best == nil || s.before(best, now) {
			best = s
		}
	}

	if best == nil {
		if wait == time.Duration(math.MaxInt64) {
			wait = 0
		}
		return nil, wait
	}

	best.lastUsed = now.UnixNano()
	if hold {
		best.held++
		return &Hold{server: best.id, held: true}, 0
	}
	return &Hold{server: best.id, at: best.add(nowMs, 1)}, 0
}

// Start counts a message held by HoldFor when it is about to be sent,
// if the server's limits shorter than a minute have room; if not, it returns how
// long until they do. With giveWay, it also waits while a system message that
// may use the server waits for room. ok is false with no wait if the server is
// gone: release the hold and pick another.
func (r *Registry) Start(h *Hold, kind Kind, giveWay bool) (ok bool, wait time.Duration) {
	if h == nil || h.kept || !h.held {
		return h != nil && !h.kept, 0
	}

	r.mu.Lock()
	defer r.mu.Unlock()
	s, found := r.servers[h.server]
	if !found {
		return false, 0
	}
	nowMs := r.now().UnixMilli()
	s.advance(nowMs)
	if w, _ := s.waitFor(kind, nowMs, shortWindows); w > 0 {
		return false, w
	}
	if giveWay && s.systemWaiting > 0 && s.hasShort() {
		return false, time.Second
	}
	s.held = max(s.held-1, 0)
	h.held = false
	h.at = s.add(nowMs, 1)
	return true, 0
}

// WaitingSystem marks a system message that may use the servers ids as waiting
// for room (+1) or done waiting (-1). Campaign messages give way to it there.
func (r *Registry) WaitingSystem(ids []string, delta int) {
	r.mu.Lock()
	for _, id := range ids {
		if s, ok := r.servers[id]; ok {
			s.systemWaiting = max(s.systemWaiting+delta, 0)
		}
	}
	r.mu.Unlock()
}

// Release gives back a slot that was not used to send.
func (r *Registry) Release(h *Hold) {
	if h == nil || h.kept {
		return
	}
	h.kept = true

	r.mu.Lock()
	defer r.mu.Unlock()
	if s, ok := r.servers[h.server]; ok {
		if h.held {
			s.held = max(s.held-1, 0)
		} else {
			s.remove(h.at)
		}
	}
}

// Sent records that a slot was used to send; Flush writes the count to the store.
func (r *Registry) Sent(h *Hold) {
	if h == nil || h.kept {
		return
	}
	h.kept = true

	r.mu.Lock()
	defer r.mu.Unlock()
	s, ok := r.servers[h.server]
	if !ok {
		return
	}
	now := r.now()
	if h.held {
		s.held = max(s.held-1, 0)
		h.held = false
		h.at = s.add(now.UnixMilli(), 1)
	}
	// Saved even without a limit of a minute or longer, for one added later.
	if r.store != nil {
		r.pending[usageKey{server: h.server, minute: now.Truncate(time.Minute).Unix()}]++
	}
}

// Run writes the counts of sent messages to the store every FlushEvery, and
// deletes old ones every hour. It blocks until Stop.
func (r *Registry) Run() {
	if !r.running.CompareAndSwap(false, true) {
		return
	}
	defer close(r.done)
	t := time.NewTicker(FlushEvery)
	defer t.Stop()
	for {
		select {
		case <-t.C:
			r.Flush()
		case <-r.stop:
			return
		}
	}
}

// Stop ends Run, waiting for it, and writes the counts not written yet.
func (r *Registry) Stop() {
	r.stopOnce.Do(func() { close(r.stop) })
	if r.running.CompareAndSwap(false, true) {
		close(r.done) // Run never started; now it never will
	} else {
		<-r.done
	}
	r.Flush()
}

// Flush writes the counts of sent messages not written yet to the store, as
// listmonk does with campaign counts; call it once more before closing the
// database.
func (r *Registry) Flush() {
	if r.store == nil {
		return
	}
	// A Flush called while another one writes waits for it, so that its counts
	// are written once it returns.
	r.flushMu.Lock()
	defer r.flushMu.Unlock()

	r.mu.Lock()
	var pending map[usageKey]int
	if len(r.pending) > 0 {
		pending, r.pending = r.pending, make(map[usageKey]int, len(r.pending))
	}
	prune := r.now().Sub(r.lastPrune) > pruneEvery
	r.mu.Unlock()

	for k, n := range pending {
		if err := r.store.AddUsage(k.server, time.Unix(k.minute, 0), n); err != nil {
			r.logf("error saving the sending count of %s: %v", k.server, err)
			// Tried again at the next flush. If the write did go through, the count
			// is written twice: limits err on the strict side.
			r.mu.Lock()
			r.pending[k] += n
			r.mu.Unlock()
		}
	}
	if prune {
		r.Prune()
	}
}

// Failed marks a server as having just failed to send: for a minute, it is used
// only when no other server can send.
func (r *Registry) Failed(id string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if s, ok := r.servers[id]; ok {
		s.coolUntil = r.now().Add(cooldown)
	}
}

// Usage returns how much of each limit a server has used.
func (r *Registry) Usage(id string) []WindowUsage {
	r.mu.Lock()
	defer r.mu.Unlock()

	s, ok := r.servers[id]
	if !ok {
		return nil
	}
	s.advance(r.now().UnixMilli())

	out := make([]WindowUsage, 0, len(s.windows))
	for _, w := range s.windows {
		out = append(out, WindowUsage{Count: w.limit.Count, Duration: w.limit.Duration, Used: w.count})
	}
	return out
}

func (r *Registry) logf(format string, v ...any) {
	if r.log != nil {
		r.log.Printf(format, v...)
	}
}

// before reports whether s is to be used before o.
func (s *server) before(o *server, now time.Time) bool {
	if a, b := now.Before(s.coolUntil), now.Before(o.coolUntil); a != b {
		return b
	}
	if s.priority != o.priority {
		return s.priority < o.priority
	}
	return s.lastUsed < o.lastUsed
}

// hasShort reports whether the server has a limit shorter than a minute.
func (s *server) hasShort() bool {
	for _, w := range s.windows {
		if !w.long() {
			return true
		}
	}
	return false
}

// long reports whether a window is a minute or longer: held campaign messages
// count in it, and so does the reserve.
func (w *window) long() bool {
	return w.dur >= persistFrom.Milliseconds()
}

// allowed is how many messages of a kind a window lets through.
func (s *server) allowed(w *window, kind Kind) int {
	if kind == Campaign && w.long() {
		return w.max - s.reserve
	}
	return w.max
}

// waitFor returns how long until the server may send a message of the kind: 0 if
// it may now. never is true if it never may (its reserve takes the whole limit).
func (s *server) waitFor(kind Kind, nowMs int64, which windows) (wait time.Duration, never bool) {
	var (
		ms      int64
		blocked bool
	)
	for _, w := range s.windows {
		if (which == longWindows && !w.long()) || (which == shortWindows && w.long()) {
			continue
		}
		allowed := s.allowed(w, kind)
		if allowed <= 0 {
			return 0, true
		}
		count := w.count
		if w.long() {
			count += s.held
		}
		if count < allowed {
			continue
		}
		blocked = true

		// The window has room again once enough of its oldest messages leave it.
		// Held messages are sent soon: look again in a second.
		need, i := count-allowed+1, w.head
		if i >= len(s.buckets) {
			ms = max(ms, 1000)
			continue
		}
		for ; i < len(s.buckets)-1; i++ {
			need -= s.buckets[i].n
			if need <= 0 {
				break
			}
		}
		ms = max(ms, s.buckets[i].last+w.dur-nowMs)
	}
	if !blocked {
		return 0, false
	}
	return time.Duration(max(ms, minWait)) * time.Millisecond, false
}

// advance drops the messages that have left each window.
func (s *server) advance(nowMs int64) {
	minHead := len(s.buckets)
	for _, w := range s.windows {
		for w.head < len(s.buckets) && s.buckets[w.head].last <= nowMs-w.dur {
			w.count -= s.buckets[w.head].n
			w.head++
		}
		minHead = min(minHead, w.head)
	}

	// Forget the buckets that have left every window.
	if minHead > 0 && minHead >= len(s.buckets)/2 {
		s.buckets = append(s.buckets[:0], s.buckets[minHead:]...)
		for _, w := range s.windows {
			w.head -= minHead
		}
	}
}

// add counts n messages at a millisecond, and returns the first millisecond of
// the bucket they went into (the last bucket if the clock went back).
func (s *server) add(ms int64, n int) int64 {
	if len(s.windows) == 0 {
		return ms
	}
	if l := len(s.buckets); l > 0 && ms < s.buckets[l-1].first+s.span {
		b := &s.buckets[l-1]
		b.n += n
		b.last = max(b.last, ms)
		ms = b.first
	} else {
		s.buckets = append(s.buckets, bucket{first: ms, last: ms, n: n})
	}
	for _, w := range s.windows {
		w.count += n
	}
	return ms
}

// remove takes one message off the count of the bucket that starts at a
// millisecond.
func (s *server) remove(at int64) {
	for i := len(s.buckets) - 1; i >= 0; i-- {
		b := &s.buckets[i]
		if b.first > at {
			continue
		}
		if b.first == at && b.n > 0 {
			b.n--
			for _, w := range s.windows {
				if i >= w.head {
					w.count--
				}
			}
		}
		return
	}
}

// recount sets every window's head and count from the buckets.
func (s *server) recount() {
	for _, w := range s.windows {
		w.head, w.count = 0, 0
		for _, b := range s.buckets {
			w.count += b.n
		}
	}
}
