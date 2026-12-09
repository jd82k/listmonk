package email

import (
	"bufio"
	"errors"
	"net"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/knadh/listmonk/internal/sendlimit"
	"github.com/knadh/listmonk/models"
)

// fakeSMTP is an SMTP server that accepts every message, or rejects every one.
type fakeSMTP struct {
	ln     net.Listener
	reject atomic.Bool
	got    atomic.Int64
	wg     sync.WaitGroup
}

func newFakeSMTP(t *testing.T) *fakeSMTP {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	f := &fakeSMTP{ln: ln}
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			f.wg.Add(1)
			go f.serve(c)
		}
	}()
	t.Cleanup(func() { ln.Close() })
	return f
}

func (f *fakeSMTP) serve(c net.Conn) {
	defer f.wg.Done()
	defer c.Close()
	r := bufio.NewReader(c)
	w := func(s string) { _, _ = c.Write([]byte(s + "\r\n")) }
	w("220 fake ESMTP")
	for {
		line, err := r.ReadString('\n')
		if err != nil {
			return
		}
		cmd := strings.ToUpper(strings.TrimSpace(line))
		switch {
		case strings.HasPrefix(cmd, "EHLO"), strings.HasPrefix(cmd, "HELO"):
			w("250 fake")
		case strings.HasPrefix(cmd, "MAIL FROM"):
			if f.reject.Load() {
				w("550 Too many requests")
				continue
			}
			w("250 OK")
		case strings.HasPrefix(cmd, "RCPT TO"):
			w("250 OK")
		case cmd == "DATA":
			w("354 go on")
			for {
				l, err := r.ReadString('\n')
				if err != nil {
					return
				}
				if l == ".\r\n" {
					break
				}
			}
			f.got.Add(1)
			w("250 queued")
		case cmd == "QUIT":
			w("221 bye")
			return
		default:
			w("250 OK")
		}
	}
}

func (f *fakeSMTP) server(id string) Server {
	host, port, _ := net.SplitHostPort(f.ln.Addr().String())
	s := Server{UUID: id, AuthProtocol: "none", TLSType: "none"}
	s.Host = host
	s.Port, _ = strconv.Atoi(port)
	s.MaxConns = 1
	s.IdleTimeout = 50 * time.Millisecond
	s.PoolWaitTimeout = time.Second
	return s
}

func msg(from string, campaign bool) models.Message {
	m := models.Message{From: from, To: []string{"to@example.com"}, Subject: "Hi", Body: []byte("Hi")}
	if campaign {
		m.Campaign = &models.Campaign{}
	}
	return m
}

func newEmailer(t *testing.T, servers ...Server) *Emailer {
	t.Helper()
	e, err := NewWithLimits(MessengerName, sendlimit.New(nil, nil), servers...)
	if err != nil {
		t.Fatal(err)
	}
	// Not closed: smtppool's Close waits a second per server. The fake servers'
	// listeners close at the end of the test.
	return e
}

func TestUseFor(t *testing.T) {
	camp, sys := newFakeSMTP(t), newFakeSMTP(t)
	cs, ss := camp.server("camp"), sys.server("sys")
	cs.UseFor = []string{sendlimit.UseCampaigns}
	ss.UseFor = []string{sendlimit.UseSystem}
	e := newEmailer(t, cs, ss)

	for range 3 {
		if err := e.Push(msg("news@example.com", true)); err != nil {
			t.Fatal(err)
		}
	}
	if err := e.Push(msg("news@example.com", false)); err != nil {
		t.Fatal(err)
	}
	if camp.got.Load() != 3 || sys.got.Load() != 1 {
		t.Fatalf("campaign server got %d, system server %d; want 3 and 1", camp.got.Load(), sys.got.Load())
	}
}

func TestNoServerForAKindUsesAll(t *testing.T) {
	a := newFakeSMTP(t)
	s := a.server("a")
	s.UseFor = []string{sendlimit.UseCampaigns}
	e := newEmailer(t, s)
	if err := e.Push(msg("news@example.com", false)); err != nil {
		t.Fatal(err)
	}
}

func TestLimitsThenNextPriority(t *testing.T) {
	free, paid := newFakeSMTP(t), newFakeSMTP(t)
	fs, ps := free.server("free"), paid.server("paid")
	fs.Priority, ps.Priority = 1, 2
	fs.Limits = []sendlimit.Limit{{Count: 2, Duration: "24h"}}
	e := newEmailer(t, fs, ps)

	for range 3 {
		if err := e.Push(msg("news@example.com", true)); err != nil {
			t.Fatal(err)
		}
	}
	if free.got.Load() != 2 || paid.got.Load() != 1 {
		t.Fatalf("free got %d, paid %d; want 2 and 1", free.got.Load(), paid.got.Load())
	}
}

func TestAllAtLimits(t *testing.T) {
	a := newFakeSMTP(t)
	s := a.server("a")
	s.Limits = []sendlimit.Limit{{Count: 1, Duration: "24h"}}
	e := newEmailer(t, s)

	if err := e.Push(msg("news@example.com", false)); err != nil {
		t.Fatal(err)
	}
	if err := e.Push(msg("news@example.com", false)); !errors.Is(err, sendlimit.ErrLimited) {
		t.Fatalf("got %v, want ErrLimited", err)
	}
	if h, wait := e.HoldCampaign("news@example.com"); h != nil || wait < 23*time.Hour {
		t.Fatalf("got hold %v, wait %v; want a wait of about a day", h, wait)
	}
}

func TestShortLimitWaitsInPush(t *testing.T) {
	a := newFakeSMTP(t)
	s := a.server("a")
	s.Limits = []sendlimit.Limit{{Count: 1, Duration: "1s"}}
	e := newEmailer(t, s)

	start := time.Now()
	for range 2 {
		if err := e.Push(msg("news@example.com", false)); err != nil {
			t.Fatal(err)
		}
	}
	if a.got.Load() != 2 || time.Since(start) > 3*time.Second {
		t.Fatalf("got %d in %v", a.got.Load(), time.Since(start))
	}
}

func TestFailover(t *testing.T) {
	bad, good := newFakeSMTP(t), newFakeSMTP(t)
	bad.reject.Store(true)
	bs, gs := bad.server("bad"), good.server("good")
	bs.Priority, gs.Priority = 1, 2
	bs.MaxMessageRetries, gs.MaxMessageRetries = 1, 1
	e := newEmailer(t, bs, gs)

	if err := e.Push(msg("news@example.com", true)); err != nil {
		t.Fatalf("not sent through the other server: %v", err)
	}
	// The failed server now comes last, despite its priority.
	if err := e.Push(msg("news@example.com", true)); err != nil {
		t.Fatal(err)
	}
	if good.got.Load() != 2 {
		t.Fatalf("good got %d, want 2", good.got.Load())
	}
	// A failed send does not count against the failed server's limits.
	if u := e.limits.Usage("bad"); len(u) != 0 {
		t.Fatalf("usage %v", u)
	}

	good.reject.Store(true)
	if err := e.Push(msg("news@example.com", true)); err == nil || errors.Is(err, sendlimit.ErrLimited) {
		t.Fatalf("got %v, want the servers' error", err)
	}
}

func TestHoldIsUsed(t *testing.T) {
	a, b := newFakeSMTP(t), newFakeSMTP(t)
	as, bs := a.server("a"), b.server("b")
	as.Limits = []sendlimit.Limit{{Count: 1, Duration: "24h"}}
	as.Priority, bs.Priority = 1, 2
	e := newEmailer(t, as, bs)

	h, _ := e.HoldCampaign("news@example.com")
	if h == nil {
		t.Fatal("nothing held")
	}
	// The slot on a is taken by the hold: the next message goes to b.
	if err := e.Push(msg("news@example.com", true)); err != nil {
		t.Fatal(err)
	}
	m := msg("news@example.com", true)
	m.SendHold = h
	if err := e.Push(m); err != nil {
		t.Fatal(err)
	}
	if a.got.Load() != 1 || b.got.Load() != 1 {
		t.Fatalf("a got %d, b %d; want 1 each", a.got.Load(), b.got.Load())
	}

	// A released hold gives the slot back.
	as2 := a.server("a3")
	as2.Limits = []sendlimit.Limit{{Count: 1, Duration: "24h"}}
	e3 := newEmailer(t, as2)
	h, _ = e3.HoldCampaign("news@example.com")
	e3.ReleaseHold(h)
	if h, _ := e3.HoldCampaign("news@example.com"); h == nil {
		t.Fatal("the released slot was not given back")
	}
}

// Messages held while queued are sent within the per-second limit, however many
// were queued at once (as when the server was slow for a while).
func TestHeldMessagesKeepShortLimits(t *testing.T) {
	a := newFakeSMTP(t)
	as := a.server("a")
	as.Limits = []sendlimit.Limit{{Count: 1, Duration: "1s"}}
	e := newEmailer(t, as)

	var holds []any
	for range 3 {
		h, wait := e.HoldCampaign("news@example.com")
		if h == nil {
			t.Fatalf("not held, wait %v", wait)
		}
		holds = append(holds, h)
	}

	start := time.Now()
	errs := make(chan error, len(holds))
	for _, h := range holds {
		go func() {
			m := msg("news@example.com", true)
			m.SendHold = h
			errs <- e.Push(m)
		}()
	}
	for range holds {
		if err := <-errs; err != nil {
			t.Fatal(err)
		}
	}
	if took := time.Since(start); took < time.Second {
		t.Fatalf("3 messages at 1 a second took %v", took)
	}
	if a.got.Load() != 3 {
		t.Fatalf("got %d", a.got.Load())
	}
}

// A held message that the top server's per-second limit holds back goes to
// another server that may send it now.
func TestHeldMovesToAFreeServer(t *testing.T) {
	a, b := newFakeSMTP(t), newFakeSMTP(t)
	as, bs := a.server("a"), b.server("b")
	as.Limits = []sendlimit.Limit{{Count: 1, Duration: "1s"}}
	as.Priority, bs.Priority = 1, 2
	bs.MaxConns = 3 // b may get two at once: a pool of one makes the second wait
	e := newEmailer(t, as, bs)

	var holds []any
	for range 3 {
		h, _ := e.HoldCampaign("news@example.com")
		holds = append(holds, h)
	}
	start := time.Now()
	errs := make(chan error, len(holds))
	for _, h := range holds {
		go func() {
			m := msg("news@example.com", true)
			m.SendHold = h
			errs <- e.Push(m)
		}()
	}
	for range holds {
		if err := <-errs; err != nil {
			t.Fatal(err)
		}
	}
	// a sends a second one if the clock turns a second meanwhile.
	if a.got.Load()+b.got.Load() != 3 || b.got.Load() < 1 {
		t.Fatalf("a got %d, b %d; want b to send", a.got.Load(), b.got.Load())
	}
	if took := time.Since(start); took >= time.Second {
		t.Fatalf("took %v: waited instead of using b", took)
	}
}

func TestFromRoutingWithinUseFor(t *testing.T) {
	tx, camp := newFakeSMTP(t), newFakeSMTP(t)
	ts, cs := tx.server("tx"), camp.server("camp")
	ts.UseFor, ts.FromAddresses = []string{sendlimit.UseSystem}, []string{"example.com"}
	cs.UseFor = []string{sendlimit.UseCampaigns}
	e := newEmailer(t, ts, cs)

	// A campaign from the address routed to the system server still goes to a campaign server.
	if err := e.Push(msg("news@example.com", true)); err != nil {
		t.Fatal(err)
	}
	if err := e.Push(msg("news@example.com", false)); err != nil {
		t.Fatal(err)
	}
	if tx.got.Load() != 1 || camp.got.Load() != 1 {
		t.Fatalf("tx got %d, camp %d; want 1 each", tx.got.Load(), camp.got.Load())
	}
}

func TestNamedMessengerIgnoresUseFor(t *testing.T) {
	a := newFakeSMTP(t)
	s := a.server("a")
	s.Name = "email-a"
	s.UseFor = []string{sendlimit.UseSystem}
	e, err := NewWithLimits(s.Name, nil, s)
	if err != nil {
		t.Fatal(err)
	}
	if err := e.Push(msg("news@example.com", true)); err != nil || a.got.Load() != 1 {
		t.Fatalf("got %v, %d sent", err, a.got.Load())
	}
}

func TestInvalidLimit(t *testing.T) {
	s := newFakeSMTP(t).server("a")
	s.Limits = []sendlimit.Limit{{Count: 1, Duration: "soon"}}
	if _, err := New(MessengerName, s); err == nil {
		t.Fatal("want an error for an invalid limit")
	}
}
