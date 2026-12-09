package sendlimit

import (
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

type clock struct{ t time.Time }

func (c *clock) now() time.Time       { return c.t }
func (c *clock) add(d time.Duration)  { c.t = c.t.Add(d) }
func newClock() *clock                { return &clock{t: time.Date(2026, 12, 9, 20, 0, 0, 0, time.UTC)} }
func lim(count int, dur string) Limit { return Limit{Count: count, Duration: dur} }
func ids(s ...string) []string        { return s }

type memStore struct {
	rows   map[string]map[time.Time]int
	pruned time.Time
}

func newMemStore() *memStore { return &memStore{rows: map[string]map[time.Time]int{}} }

func (m *memStore) GetUsage(server string, since time.Time) ([]Usage, error) {
	var out []Usage
	for min, n := range m.rows[server] {
		if !min.Before(since) {
			out = append(out, Usage{Channel: server, Minute: min, Count: n})
		}
	}
	// Ordered by minute, as the query does.
	for i := range out {
		for j := i + 1; j < len(out); j++ {
			if out[j].Minute.Before(out[i].Minute) {
				out[i], out[j] = out[j], out[i]
			}
		}
	}
	return out, nil
}

func (m *memStore) AddUsage(server string, minute time.Time, count int) error {
	if m.rows[server] == nil {
		m.rows[server] = map[time.Time]int{}
	}
	m.rows[server][minute] += count
	return nil
}

func (m *memStore) PruneUsage(before time.Time) error {
	m.pruned = before
	for _, rows := range m.rows {
		for min := range rows {
			if min.Before(before) {
				delete(rows, min)
			}
		}
	}
	return nil
}

func newReg(t *testing.T, store Store, c *clock, cfgs map[string]Config) *Registry {
	t.Helper()
	r := New(store, nil)
	r.now = c.now
	for id, cfg := range cfgs {
		if err := r.Register(id, cfg); err != nil {
			t.Fatal(err)
		}
	}
	return r
}

// send picks a server and records the send, failing the test if none is free.
func send(t *testing.T, r *Registry, kind Kind, servers ...string) string {
	t.Helper()
	h, wait := r.Pick(servers, kind, nil)
	if h == nil {
		t.Fatalf("no server free, wait %v", wait)
	}
	r.Sent(h)
	return h.Server()
}

func TestParseDuration(t *testing.T) {
	for in, want := range map[string]time.Duration{"1s": time.Second, "24h": 24 * time.Hour, "30d": 30 * 24 * time.Hour, " 2d ": 48 * time.Hour} {
		if got, err := ParseDuration(in); err != nil || got != want {
			t.Errorf("ParseDuration(%q) = %v, %v; want %v", in, got, err, want)
		}
	}
	for _, in := range []string{"", "d", "1.5d", "abc"} {
		if _, err := ParseDuration(in); err == nil {
			t.Errorf("ParseDuration(%q): want an error", in)
		}
	}
}

func TestValidateLimit(t *testing.T) {
	for _, l := range []Limit{lim(1, "1s"), lim(100, "24h"), lim(3000, "30d"), lim(5, "366d")} {
		if err := ValidateLimit(l); err != nil {
			t.Errorf("%v: %v", l, err)
		}
	}
	for _, l := range []Limit{lim(0, "1s"), lim(1, "500ms"), lim(1, "367d"), lim(1, "1.5s"), lim(1, "")} {
		if err := ValidateLimit(l); err == nil {
			t.Errorf("%v: want an error", l)
		}
	}
}

func TestLimitAndWait(t *testing.T) {
	c := newClock()
	r := newReg(t, nil, c, map[string]Config{"a": {Limits: []Limit{lim(3, "1m")}}})

	for range 3 {
		send(t, r, Campaign, "a")
		c.add(10 * time.Second)
	}
	// Sent at 0s, 10s, 20s; now 30s. The first leaves the window at 60s.
	h, wait := r.Pick(ids("a"), Campaign, nil)
	if h != nil || wait != 30*time.Second {
		t.Fatalf("got %v, wait %v; want none for 30s", h, wait)
	}

	c.add(30 * time.Second)
	send(t, r, Campaign, "a")
}

func TestPerSecondLimit(t *testing.T) {
	c := newClock()
	r := newReg(t, nil, c, map[string]Config{"a": {Limits: []Limit{lim(2, "1s")}}})
	send(t, r, System, "a")
	send(t, r, System, "a")
	if h, wait := r.Pick(ids("a"), System, nil); h != nil || wait != time.Second {
		t.Fatalf("got %v, wait %v; want none for 1s", h, wait)
	}
	c.add(time.Second)
	send(t, r, System, "a")
}

// No span of a limit's length has more than its count, even across the turn of
// a second.
func TestNoBurstAcrossSeconds(t *testing.T) {
	c := newClock()
	c.add(900 * time.Millisecond)
	r := newReg(t, nil, c, map[string]Config{"a": {Limits: []Limit{lim(10, "1s"), lim(1000, "24h")}}})

	// Ten sent over 50ms at the end of a second.
	for range 10 {
		send(t, r, System, "a")
		c.add(5 * time.Millisecond)
	}

	// At the start of the next second the window still holds them.
	c.add(100 * time.Millisecond)
	if h, wait := r.Pick(ids("a"), System, nil); h != nil {
		t.Fatal("sent more than 10 within a second")
	} else if wait != 895*time.Millisecond {
		// It is 1050ms; the last of the ten was sent at 945ms and leaves the window at 1945ms.
		t.Fatalf("wait %v, want 895ms", wait)
	}
	c.add(894 * time.Millisecond)
	if h, _ := r.Pick(ids("a"), System, nil); h != nil {
		t.Fatal("sent before the last of the ten left the window")
	}
	c.add(time.Millisecond)
	send(t, r, System, "a")
}

// Spread-out sends lose at most a tenth of a second-long limit to bucketing.
func TestSpreadSendsKeepTheRate(t *testing.T) {
	c := newClock()
	r := newReg(t, nil, c, map[string]Config{"a": {Limits: []Limit{lim(10, "1s")}}})
	sent := 0
	for range 10_000 {
		if h, _ := r.Pick(ids("a"), System, nil); h != nil {
			r.Sent(h)
			sent++
		}
		c.add(time.Millisecond)
	}
	// 10 seconds: at most 100, and at least 90.
	if sent > 100 || sent < 90 {
		t.Fatalf("sent %d in 10s, want 90 to 100", sent)
	}
}

func TestPriorityThenRoundRobin(t *testing.T) {
	c := newClock()
	r := newReg(t, nil, c, map[string]Config{
		"free1": {Limits: []Limit{lim(2, "24h")}, Priority: 1},
		"free2": {Limits: []Limit{lim(2, "24h")}, Priority: 1},
		"paid":  {Priority: 2},
	})

	var got []string
	for range 6 {
		got = append(got, send(t, r, Campaign, "paid", "free1", "free2"))
		c.add(time.Millisecond)
	}
	// The two free servers take turns until both are full, then the paid one is used.
	for i := 0; i < 4; i++ {
		if !strings.HasPrefix(got[i], "free") || (i > 0 && got[i] == got[i-1]) {
			t.Fatalf("got %v, want the free servers in turn first", got)
		}
	}
	if got[4] != "paid" || got[5] != "paid" {
		t.Fatalf("got %v, want the paid server last", got)
	}
}

func TestReserveForSystem(t *testing.T) {
	c := newClock()
	r := newReg(t, nil, c, map[string]Config{"a": {Limits: []Limit{lim(10, "1s"), lim(5, "24h")}, Reserve: 2}})

	for range 3 {
		send(t, r, Campaign, "a")
		c.add(time.Second)
	}
	if h, _ := r.Pick(ids("a"), Campaign, nil); h != nil {
		t.Fatal("a campaign took a slot kept for system messages")
	}
	send(t, r, System, "a")
	send(t, r, System, "a")
	if h, _ := r.Pick(ids("a"), System, nil); h != nil {
		t.Fatal("a system message went over the limit")
	}

	// The reserve does not apply to a server used for one kind only, nor to limits under a minute.
	r2 := newReg(t, nil, c, map[string]Config{"b": {Limits: []Limit{lim(2, "1s")}, Reserve: 2}})
	send(t, r2, Campaign, "b")
}

func TestReserveTakingAllNeverWaits(t *testing.T) {
	c := newClock()
	r := newReg(t, nil, c, map[string]Config{"a": {Limits: []Limit{lim(5, "24h")}, Reserve: 5}})
	if h, wait := r.Pick(ids("a"), Campaign, nil); h != nil || wait != 0 {
		t.Fatalf("got %v, wait %v; want none and no wait", h, wait)
	}
}

func TestReleaseAndSkip(t *testing.T) {
	c := newClock()
	r := newReg(t, nil, c, map[string]Config{"a": {Limits: []Limit{lim(1, "24h")}}, "b": {}})

	h, _ := r.Pick(ids("a"), Campaign, nil)
	r.Release(h)
	r.Release(h) // A second release changes nothing.
	send(t, r, Campaign, "a")

	if h, _ := r.Pick(ids("a", "b"), Campaign, map[string]bool{"b": true}); h != nil {
		t.Fatal("picked a full or skipped server")
	}
}

func TestFailedServerComesLast(t *testing.T) {
	c := newClock()
	r := newReg(t, nil, c, map[string]Config{"a": {Priority: 1}, "b": {Priority: 2}})

	r.Failed("a")
	if got := send(t, r, System, "a", "b"); got != "b" {
		t.Fatalf("got %s, want b while a cools down", got)
	}
	// Alone, a failed server is still used.
	if got := send(t, r, System, "a"); got != "a" {
		t.Fatalf("got %s, want a", got)
	}
	c.add(cooldown)
	if got := send(t, r, System, "a", "b"); got != "a" {
		t.Fatalf("got %s, want a after the cooldown", got)
	}
}

func TestCountsSurviveRestart(t *testing.T) {
	c := newClock()
	st := newMemStore()
	cfg := map[string]Config{"a": {Limits: []Limit{lim(3, "24h"), lim(10, "1s")}}}

	r := newReg(t, st, c, cfg)
	send(t, r, Campaign, "a")
	c.add(2 * time.Minute)
	send(t, r, Campaign, "a")
	send(t, r, Campaign, "a")

	// Shutting down writes the counts.
	r.Flush()
	c.add(time.Hour)
	r = newReg(t, st, c, cfg)
	if h, wait := r.Pick(ids("a"), Campaign, nil); h != nil {
		t.Fatal("the counts were lost on restart")
	} else if want := 24*time.Hour - time.Hour - 2*time.Minute + time.Minute - time.Millisecond; wait != want {
		// The first send's minute is counted at its last millisecond: it leaves
		// that much later than it was sent.
		t.Fatalf("wait %v, want %v", wait, want)
	}
	if u := r.Usage("a"); len(u) != 2 || u[0].Used != 3 || u[1].Used != 0 {
		t.Fatalf("usage %+v", u)
	}

	c.add(23 * time.Hour)
	send(t, r, Campaign, "a")
}

func TestRestartInTheSameMinute(t *testing.T) {
	c := newClock()
	c.add(10 * time.Second)
	st := newMemStore()
	cfg := map[string]Config{"a": {Limits: []Limit{lim(100, "24h"), lim(1, "1s")}}}

	r := newReg(t, st, c, cfg)
	send(t, r, System, "a")
	r.Flush()

	// The minute's count is not placed in the future, which would hold the 1s limit for the rest of the minute.
	c.add(time.Second)
	r = newReg(t, st, c, cfg)
	c.add(time.Second)
	send(t, r, System, "a")
}

func TestPrune(t *testing.T) {
	c := newClock()
	st := newMemStore()
	r := newReg(t, st, c, map[string]Config{"a": {Limits: []Limit{lim(3, "24h")}}, "b": {Limits: []Limit{lim(3, "1s")}}})
	r.Prune()
	if want := c.t.Add(-keepAtLeast - time.Minute); !st.pruned.Equal(want) {
		t.Fatalf("pruned before %v, want a month back: %v", st.pruned, want)
	}

	r = newReg(t, st, c, map[string]Config{"a": {Limits: []Limit{lim(3, "60d")}}})
	r.Prune()
	if want := c.t.Add(-60*24*time.Hour - time.Minute); !st.pruned.Equal(want) {
		t.Fatalf("pruned before %v, want %v", st.pruned, want)
	}
}

func TestNoLimitsNeverWaits(t *testing.T) {
	c := newClock()
	r := newReg(t, newMemStore(), c, map[string]Config{"a": {}})
	for range 1000 {
		send(t, r, Campaign, "a")
	}
	if h, wait := r.Pick(ids("unknown"), Campaign, nil); h != nil || wait != 0 {
		t.Fatalf("got %v, wait %v for an unknown server", h, wait)
	}
}

func TestOldBucketsAreForgotten(t *testing.T) {
	c := newClock()
	r := newReg(t, nil, c, map[string]Config{"a": {Limits: []Limit{lim(1000, "1m")}}})
	for range 5000 {
		send(t, r, Campaign, "a")
		c.add(time.Second)
	}
	if n := len(r.servers["a"].buckets); n > 130 {
		t.Fatalf("%d buckets kept for a one-minute limit", n)
	}
	// One a second, the last a second ago: 59 in the last minute.
	if u := r.Usage("a"); u[0].Used != 59 {
		t.Fatalf("used %d in the last minute, want 59", u[0].Used)
	}
}

func TestSentIsWrittenInBatches(t *testing.T) {
	c := newClock()
	st := newMemStore()
	r := newReg(t, st, c, map[string]Config{"a": {}, "b": {Limits: []Limit{lim(100, "1s")}}})
	for range 5 {
		send(t, r, Campaign, "a")
	}
	send(t, r, Campaign, "b")
	if len(st.rows) != 0 {
		t.Fatal("written before Flush")
	}
	r.Flush()
	min := c.now().Truncate(time.Minute)
	row := func(server string) int {
		for m, n := range st.rows[server] {
			if m.Equal(min) {
				return n
			}
		}
		return 0
	}
	// Servers without a limit of a minute or longer are counted too, for one added later.
	if row("a") != 5 || row("b") != 1 {
		t.Fatalf("rows %v", st.rows)
	}
	r.Flush()
	if row("a") != 5 {
		t.Fatal("written twice")
	}
}

func TestHeldCountsInLongLimitsOnly(t *testing.T) {
	c := newClock()
	r := newReg(t, nil, c, map[string]Config{"a": {Limits: []Limit{lim(3, "24h"), lim(1, "1s")}}})

	// Holds for queued messages ignore the 1s limit, but not the daily one.
	var holds []*Hold
	for range 3 {
		h, wait := r.HoldFor(ids("a"), Campaign)
		if h == nil {
			t.Fatalf("no hold, wait %v", wait)
		}
		holds = append(holds, h)
	}
	if h, wait := r.HoldFor(ids("a"), Campaign); h != nil || wait != time.Second {
		t.Fatalf("a 4th hold: %v, wait %v", h, wait)
	}
	if h, _ := r.Pick(ids("a"), System, nil); h != nil {
		t.Fatal("held slots are not counted for others")
	}

	// Sent one a second, when the 1s limit has room.
	if ok, _ := r.Start(holds[0], Campaign, true); !ok {
		t.Fatal("first not started")
	}
	if ok, wait := r.Start(holds[1], Campaign, true); ok || wait != time.Second {
		t.Fatalf("second started in the same second: %v, wait %v", ok, wait)
	}
	r.Sent(holds[0])
	c.add(time.Second)
	if ok, _ := r.Start(holds[1], Campaign, true); !ok {
		t.Fatal("second not started a second later")
	}
	r.Sent(holds[1])

	// A released hold frees its daily slot.
	r.Release(holds[2])
	c.add(time.Second)
	if h, _ := r.HoldFor(ids("a"), Campaign); h == nil {
		t.Fatal("the released slot was not freed")
	}
	if u := r.Usage("a"); u[0].Used != 2 {
		t.Fatalf("usage %+v", u)
	}
}

func TestStartOnAGoneServer(t *testing.T) {
	c := newClock()
	r := newReg(t, nil, c, map[string]Config{"a": {Limits: []Limit{lim(3, "24h")}}})
	h, _ := r.HoldFor(ids("a"), Campaign)
	r2 := newReg(t, nil, c, map[string]Config{"b": {}})
	if ok, wait := r2.Start(h, Campaign, true); ok || wait != 0 {
		t.Fatalf("started on a server that is gone: %v, %v", ok, wait)
	}
}

// Run with -race: Flush and Sent at the same time, with nothing to write at first.
func TestFlushWhileSending(t *testing.T) {
	st := &countingStore{}
	r := New(st, nil)
	if err := r.Register("a", Config{}); err != nil {
		t.Fatal(err)
	}
	stop := make(chan struct{})
	go func() {
		for {
			select {
			case <-stop:
				return
			default:
				r.Flush()
			}
		}
	}()
	for range 2000 {
		h, _ := r.Pick(ids("a"), Campaign, nil)
		r.Sent(h)
	}
	close(stop)
	r.Flush()
	if got := st.total.Load(); got != 2000 {
		t.Fatalf("stored %d, want 2000", got)
	}
}

type countingStore struct{ total atomic.Int64 }

func (c *countingStore) GetUsage(string, time.Time) ([]Usage, error) { return nil, nil }
func (c *countingStore) AddUsage(_ string, _ time.Time, n int) error {
	c.total.Add(int64(n))
	return nil
}
func (c *countingStore) PruneUsage(time.Time) error { return nil }

func TestHeldGiveWayToWaitingSystem(t *testing.T) {
	c := newClock()
	r := newReg(t, nil, c, map[string]Config{
		"a": {Limits: []Limit{lim(1, "1s")}},
		"b": {Limits: []Limit{lim(1, "1s")}},
		"c": {Limits: []Limit{lim(100, "24h")}},
	})
	ha, _ := r.HoldFor(ids("a"), Campaign)
	hb, _ := r.HoldFor(ids("b"), Campaign)
	hc, _ := r.HoldFor(ids("c"), Campaign)

	r.WaitingSystem(ids("a", "c"), 1)
	if h, _ := r.PickGivingWay(ids("b"), Campaign, nil); h == nil {
		t.Fatal("gave way on a server the system message does not use")
	} else {
		r.Release(h)
	}
	if ok, wait := r.Start(ha, Campaign, true); ok || wait != time.Second {
		t.Fatalf("started while a system message waits: %v, %v", ok, wait)
	}
	if ok, _ := r.Start(hb, Campaign, true); !ok {
		t.Fatal("held back on a server the system message does not use")
	}
	if ok, _ := r.Start(hc, Campaign, true); !ok {
		t.Fatal("held back on a server without limits shorter than a minute")
	}
	if h, _ := r.PickGivingWay(ids("a"), Campaign, nil); h != nil {
		t.Fatal("a campaign message took the slot a system message waits for")
	}
	if s, _ := r.Pick(ids("a"), System, nil); s == nil {
		t.Fatal("the system message got no slot")
	}
	r.WaitingSystem(ids("a", "c"), -1)

	c.add(time.Second)
	if ok, _ := r.Start(ha, Campaign, true); !ok {
		t.Fatal("not started once the system message was sent")
	}
}

func TestHeldStopGivingWay(t *testing.T) {
	c := newClock()
	r := newReg(t, nil, c, map[string]Config{"a": {Limits: []Limit{lim(1, "1s")}}})
	h, _ := r.HoldFor(ids("a"), Campaign)
	r.WaitingSystem(ids("a"), 1)
	if ok, _ := r.Start(h, Campaign, false); !ok {
		t.Fatal("waited although told not to give way")
	}
}

// A Flush called while another one writes returns once those counts are written.
func TestFlushWaitsForFlush(t *testing.T) {
	st := &slowStore{started: make(chan struct{}, 1), release: make(chan struct{})}
	r := New(st, nil)
	if err := r.Register("a", Config{}); err != nil {
		t.Fatal(err)
	}
	h, _ := r.Pick(ids("a"), Campaign, nil)
	r.Sent(h)
	go r.Flush()
	<-st.started
	done := make(chan struct{})
	go func() { r.Stop(); close(done) }()
	select {
	case <-done:
		t.Fatal("Stop returned while the counts were still being written")
	case <-time.After(50 * time.Millisecond):
	}
	close(st.release)
	<-done
	if st.total.Load() != 1 {
		t.Fatalf("stored %d, want 1", st.total.Load())
	}
}

type slowStore struct {
	countingStore
	started chan struct{}
	release chan struct{}
}

func (s *slowStore) AddUsage(id string, t time.Time, n int) error {
	s.started <- struct{}{}
	<-s.release
	return s.countingStore.AddUsage(id, t, n)
}

// Run returns at once here, so this checks that it ends and that Stop may be
// called twice; TestFlushWaitsForFlush checks the waiting.
func TestStopWaitsForRun(t *testing.T) {
	r := New(&countingStore{}, nil)
	started := make(chan struct{})
	ended := make(chan struct{})
	go func() { close(started); r.Run(); close(ended) }()
	<-started
	for !r.running.Load() {
		time.Sleep(time.Millisecond)
	}
	r.Stop()
	select {
	case <-ended:
	case <-time.After(time.Second):
		t.Fatal("Run still running after Stop")
	}
	r.Stop() // twice is fine
}
