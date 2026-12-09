package route

import (
	"errors"
	"sync/atomic"
	"testing"
	"time"

	"github.com/knadh/listmonk/internal/sendlimit"
	"github.com/knadh/listmonk/models"
)

// fakeSender counts the messages it sends, or fails every one.
type fakeSender struct {
	got    atomic.Int64
	reject atomic.Bool
}

func (f *fakeSender) Push(models.Message) error {
	if f.reject.Load() {
		return errors.New("550 Too many requests")
	}
	f.got.Add(1)
	return nil
}

func (f *fakeSender) Close() error { return nil }

type fakeChannel struct {
	*Channel
	s *fakeSender
}

// channel registers a channel in limits.
func channel(t *testing.T, limits *sendlimit.Registry, id string, cfg sendlimit.Config, from ...string) fakeChannel {
	t.Helper()
	if err := limits.Register(id, cfg); err != nil {
		t.Fatal(err)
	}
	s := &fakeSender{}
	return fakeChannel{Channel: &Channel{ID: id, Name: id, Type: TypeSMTP, FromAddresses: from, Sender: s}, s: s}
}

func chans(cs ...fakeChannel) []*Channel {
	out := make([]*Channel, len(cs))
	for i, c := range cs {
		out[i] = c.Channel
	}
	return out
}

func msg(from string, campaign bool) models.Message {
	m := models.Message{From: from, To: []string{"to@example.com"}, Subject: "Hi", Body: []byte("Hi")}
	if campaign {
		m.Campaign = &models.Campaign{}
	}
	return m
}

func limit(n int, d string) []sendlimit.Limit {
	return []sendlimit.Limit{{Count: n, Duration: d}}
}

func push(t *testing.T, r *Route, m models.Message, n int) {
	t.Helper()
	for range n {
		if err := r.Push(m); err != nil {
			t.Fatal(err)
		}
	}
}

func TestLimitsThenNextPriority(t *testing.T) {
	l := sendlimit.New(nil, nil)
	free := channel(t, l, "free", sendlimit.Config{Priority: 1, Limits: limit(2, "24h")})
	paid := channel(t, l, "paid", sendlimit.Config{Priority: 2})
	r := New("news", l, chans(free, paid))

	push(t, r, msg("news@example.com", true), 3)
	if free.s.got.Load() != 2 || paid.s.got.Load() != 1 {
		t.Fatalf("free got %d, paid %d; want 2 and 1", free.s.got.Load(), paid.s.got.Load())
	}
}

// A messenger and an SMTP server in one group take over from each other.
func TestMixedGroup(t *testing.T) {
	l := sendlimit.New(nil, nil)
	smtp := channel(t, l, "smtp", sendlimit.Config{Priority: 1, Limits: limit(1, "24h")})
	api := channel(t, l, "api", sendlimit.Config{Priority: 2})
	api.Type = TypeMessenger
	r := New("news", l, chans(smtp, api))

	push(t, r, msg("news@example.com", true), 2)
	if smtp.s.got.Load() != 1 || api.s.got.Load() != 1 {
		t.Fatalf("smtp got %d, api %d; want 1 each", smtp.s.got.Load(), api.s.got.Load())
	}
}

// A channel in two groups has one count, whichever group sends through it.
func TestChannelInTwoGroupsSharesItsLimits(t *testing.T) {
	l := sendlimit.New(nil, nil)
	shared := channel(t, l, "shared", sendlimit.Config{Limits: limit(3, "24h")})
	news := New("news", l, chans(shared))
	system := New("system", l, chans(shared))

	push(t, news, msg("news@example.com", true), 2)
	push(t, system, msg("news@example.com", false), 1)
	if err := news.Push(msg("news@example.com", true)); !errors.Is(err, sendlimit.ErrLimited) {
		t.Fatalf("got %v, want ErrLimited", err)
	}
	if shared.s.got.Load() != 3 {
		t.Fatalf("got %d, want 3", shared.s.got.Load())
	}
}

func TestAllAtLimits(t *testing.T) {
	l := sendlimit.New(nil, nil)
	a := channel(t, l, "a", sendlimit.Config{Limits: limit(1, "24h")})
	r := New("news", l, chans(a))

	push(t, r, msg("news@example.com", false), 1)
	if err := r.Push(msg("news@example.com", false)); !errors.Is(err, sendlimit.ErrLimited) {
		t.Fatalf("got %v, want ErrLimited", err)
	}
	if h, wait := r.HoldCampaign("news@example.com"); h != nil || wait < 23*time.Hour {
		t.Fatalf("got hold %v, wait %v; want a wait of about a day", h, wait)
	}
}

func TestNoChannels(t *testing.T) {
	r := New("empty", nil, nil)
	if err := r.Push(msg("news@example.com", false)); !errors.Is(err, ErrNoChannels) {
		t.Fatalf("got %v, want ErrNoChannels", err)
	}
	if h, wait := r.HoldCampaign("news@example.com"); h != nil || wait != 0 {
		t.Fatalf("got hold %v, wait %v; want neither", h, wait)
	}
}

func TestShortLimitWaitsInPush(t *testing.T) {
	l := sendlimit.New(nil, nil)
	a := channel(t, l, "a", sendlimit.Config{Limits: limit(1, "1s")})
	r := New("news", l, chans(a))

	start := time.Now()
	push(t, r, msg("news@example.com", false), 2)
	if a.s.got.Load() != 2 || time.Since(start) > 3*time.Second {
		t.Fatalf("got %d in %v", a.s.got.Load(), time.Since(start))
	}
}

func TestFailover(t *testing.T) {
	l := sendlimit.New(nil, nil)
	bad := channel(t, l, "bad", sendlimit.Config{Priority: 1})
	good := channel(t, l, "good", sendlimit.Config{Priority: 2})
	bad.s.reject.Store(true)
	r := New("news", l, chans(bad, good))

	if err := r.Push(msg("news@example.com", true)); err != nil {
		t.Fatalf("not sent through the other channel: %v", err)
	}
	// The failed channel now comes last, despite its priority.
	push(t, r, msg("news@example.com", true), 1)
	if good.s.got.Load() != 2 {
		t.Fatalf("good got %d, want 2", good.s.got.Load())
	}

	good.s.reject.Store(true)
	err := r.Push(msg("news@example.com", true))
	if err == nil || errors.Is(err, sendlimit.ErrLimited) {
		t.Fatalf("got %v, want the channels' error", err)
	}
}

func TestHoldIsUsed(t *testing.T) {
	l := sendlimit.New(nil, nil)
	a := channel(t, l, "a", sendlimit.Config{Priority: 1, Limits: limit(1, "24h")})
	b := channel(t, l, "b", sendlimit.Config{Priority: 2})
	r := New("news", l, chans(a, b))

	h, _ := r.HoldCampaign("news@example.com")
	if h == nil {
		t.Fatal("nothing held")
	}
	// The slot on a is taken by the hold: the next message goes to b.
	push(t, r, msg("news@example.com", true), 1)
	m := msg("news@example.com", true)
	m.SendHold = h
	push(t, r, m, 1)
	if a.s.got.Load() != 1 || b.s.got.Load() != 1 {
		t.Fatalf("a got %d, b %d; want 1 each", a.s.got.Load(), b.s.got.Load())
	}

	// A released hold gives the slot back.
	c := channel(t, l, "c", sendlimit.Config{Limits: limit(1, "24h")})
	rc := New("c", l, chans(c))
	h, _ = rc.HoldCampaign("news@example.com")
	rc.ReleaseHold(h)
	if h, _ := rc.HoldCampaign("news@example.com"); h == nil {
		t.Fatal("the released slot was not given back")
	}
}

// pushHeld pushes campaign messages with holds at once and waits for them.
func pushHeld(t *testing.T, r *Route, holds []any) {
	t.Helper()
	errs := make(chan error, len(holds))
	for _, h := range holds {
		go func() {
			m := msg("news@example.com", true)
			m.SendHold = h
			errs <- r.Push(m)
		}()
	}
	for range holds {
		if err := <-errs; err != nil {
			t.Fatal(err)
		}
	}
}

// Messages held while queued are sent within the per-second limit, however many
// were queued at once (as when the channel was slow for a while).
func TestHeldMessagesKeepShortLimits(t *testing.T) {
	l := sendlimit.New(nil, nil)
	a := channel(t, l, "a", sendlimit.Config{Limits: limit(1, "1s")})
	r := New("news", l, chans(a))

	var holds []any
	for range 3 {
		h, wait := r.HoldCampaign("news@example.com")
		if h == nil {
			t.Fatalf("not held, wait %v", wait)
		}
		holds = append(holds, h)
	}

	start := time.Now()
	pushHeld(t, r, holds)
	if took := time.Since(start); took < time.Second {
		t.Fatalf("3 messages at 1 a second took %v", took)
	}
	if a.s.got.Load() != 3 {
		t.Fatalf("got %d", a.s.got.Load())
	}
}

// A held message that the top channel's per-second limit holds back goes to
// another channel that may send it now.
func TestHeldMovesToAFreeChannel(t *testing.T) {
	l := sendlimit.New(nil, nil)
	a := channel(t, l, "a", sendlimit.Config{Priority: 1, Limits: limit(1, "1s")})
	b := channel(t, l, "b", sendlimit.Config{Priority: 2})
	r := New("news", l, chans(a, b))

	var holds []any
	for range 3 {
		h, _ := r.HoldCampaign("news@example.com")
		holds = append(holds, h)
	}
	start := time.Now()
	pushHeld(t, r, holds)

	// a sends a second one if the clock turns a second meanwhile.
	if a.s.got.Load()+b.s.got.Load() != 3 || b.s.got.Load() < 1 {
		t.Fatalf("a got %d, b %d; want b to send", a.s.got.Load(), b.s.got.Load())
	}
	if took := time.Since(start); took >= time.Second {
		t.Fatalf("took %v: waited instead of using b", took)
	}
}

func TestFromRouting(t *testing.T) {
	l := sendlimit.New(nil, nil)
	club := channel(t, l, "club", sendlimit.Config{}, "Club.org ")
	addr := channel(t, l, "addr", sendlimit.Config{}, "news@other.org")
	rest := channel(t, l, "rest", sendlimit.Config{})
	r := New("news", l, chans(club, addr, rest))

	push(t, r, msg("Club <hello@club.org>", true), 2)  // the domain
	push(t, r, msg("NEWS@other.org", false), 1)        // the address
	push(t, r, msg("someone@elsewhere.org", false), 3) // none: all of them
	if club.s.got.Load() < 3 || addr.s.got.Load() < 2 || club.s.got.Load()+addr.s.got.Load()+rest.s.got.Load() != 6 {
		t.Fatalf("club got %d, addr %d, rest %d", club.s.got.Load(), addr.s.got.Load(), rest.s.got.Load())
	}

	// A channel at its limits is not replaced by one not routed to the address.
	l2 := sendlimit.New(nil, nil)
	only := channel(t, l2, "only", sendlimit.Config{Limits: limit(1, "24h")}, "club.org")
	other := channel(t, l2, "other", sendlimit.Config{})
	r2 := New("news", l2, chans(only, other))
	push(t, r2, msg("hello@club.org", false), 1)
	if err := r2.Push(msg("hello@club.org", false)); !errors.Is(err, sendlimit.ErrLimited) {
		t.Fatalf("got %v, want ErrLimited", err)
	}
}
