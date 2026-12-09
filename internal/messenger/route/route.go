// Package route sends messages through channels (SMTP servers and HTTP messengers)
// within each channel's sending limits. A Route is what a campaign, a
// transactional message or a system e-mail is sent through: a sending group of
// channels, or a single channel chosen by its name.
package route

import (
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/knadh/listmonk/internal/sendlimit"
	"github.com/knadh/listmonk/internal/utils"
	"github.com/knadh/listmonk/models"
)

const (
	// TypeSMTP and TypeMessenger are the types of channels.
	TypeSMTP      = "smtp"
	TypeMessenger = "messenger"

	// maxPushWait is the longest a message without a held slot waits in Push
	// for a channel's short limit (eg: 10 a second) to let it through, and how
	// long campaign messages give way to waiting non-campaign messages. A held one
	// waits until its channel's short limits let it through (under a minute).
	maxPushWait = 5 * time.Second
)

// ErrNoChannels is returned when a route has no channel to send a message through.
var ErrNoChannels = errors.New("no enabled channels to send through")

// Sender sends a message through one channel, with no regard to sending limits.
type Sender interface {
	Push(models.Message) error
	Close() error
}

// Channel is an SMTP server or a messenger that messages are sent through.
type Channel struct {
	// ID is the key of the channel's sending counts in the limits: its UUID.
	// The channel is to be registered there before a route uses it.
	ID string

	// Name is the unique name a campaign or a transactional message chooses
	// the channel by.
	Name string

	// Type is TypeSMTP or TypeMessenger.
	Type string

	// FromAddresses are the e-mail addresses and domains the channel sends for.
	// In a route, a message from one of them is sent only through the channels
	// that list it.
	FromAddresses []string

	Sender Sender
}

// candidates are the channels that may send a message, with their IDs for the limits.
type candidates struct {
	chans []*Channel
	ids   []string
}

func newCandidates(chans []*Channel) candidates {
	c := candidates{chans: chans, ids: make([]string, len(chans))}
	for i, ch := range chans {
		c.ids[i] = ch.ID
	}
	return c
}

func (c candidates) find(id string) *Channel {
	for _, ch := range c.chans {
		if ch.ID == id {
			return ch
		}
	}
	return nil
}

// Route sends messages through its channels: the first one by priority that is
// within its sending limits, taking turns, and the next one if it fails.
// It is a manager.Messenger and a manager.Limiter.
type Route struct {
	name   string
	limits *sendlimit.Registry
	all    candidates

	// byFrom holds, for each From address or domain that some channels list,
	// those channels. Worked out once: the channels never change.
	byFrom map[string]candidates
}

// New returns a route through the given channels, whose sending counts are in
// limits (nil keeps them in memory, for this route only).
func New(name string, limits *sendlimit.Registry, chans []*Channel) *Route {
	if limits == nil {
		limits = sendlimit.New(nil, nil)
	}
	r := &Route{name: name, limits: limits, all: newCandidates(chans)}

	routed := map[string][]*Channel{}
	for _, ch := range chans {
		for _, a := range ch.FromAddresses {
			if k := NormalizeAddr(a); k != "" && !slices.Contains(routed[k], ch) {
				routed[k] = append(routed[k], ch)
			}
		}
	}
	if len(routed) > 0 {
		r.byFrom = make(map[string]candidates, len(routed))
		for k, chans := range routed {
			r.byFrom[k] = newCandidates(chans)
		}
	}
	return r
}

// NormalizeAddr normalizes an e-mail address or domain (strip spaces, lowercase).
func NormalizeAddr(s string) string {
	return strings.ToLower(strings.TrimSpace(s))
}

// Name returns the route's name.
func (r *Route) Name() string {
	return r.name
}

// Channels returns the route's channels.
func (r *Route) Channels() []*Channel {
	return r.all.chans
}

// Push sends a message through one of the route's channels that is within its
// sending limits: the one held for it (see HoldCampaign) or else the first by
// priority, taking turns. If that channel fails, the next one is tried.
func (r *Route) Push(m models.Message) error {
	kind := sendlimit.System
	if m.Campaign != nil {
		kind = sendlimit.Campaign
	}

	g := r.candidates(m.From)
	if len(g.chans) == 0 {
		if h, ok := m.SendHold.(*sendlimit.Hold); ok {
			r.limits.Release(h)
		}
		return fmt.Errorf("%q: %w", r.name, ErrNoChannels)
	}

	// A slot held for the message, on a channel that may send it.
	hold, _ := m.SendHold.(*sendlimit.Hold)
	if hold != nil && g.find(hold.Server()) == nil {
		r.limits.Release(hold)
		hold = nil
	}

	var (
		tried   map[string]bool
		lastErr error
		waited  time.Duration
		waiting bool
	)
	// A held message counts in the channel's limits shorter than a minute only
	// now that it is sent: wait for them (they free within a minute). It gives
	// way to waiting non-campaign messages while it has waited less than
	// maxPushWait. Meanwhile, another channel that may send it now takes it, as
	// Pick would.
	for hold != nil {
		giveWay := waited < maxPushWait
		ok, wait := r.limits.Start(hold, kind, giveWay)
		if ok {
			break
		}
		if wait == 0 {
			r.limits.Release(hold)
			hold = nil
			break
		}
		if len(g.ids) > 1 {
			if other, _ := r.pick(g.ids, kind, map[string]bool{hold.Server(): true}, giveWay); other != nil {
				r.limits.Release(hold)
				hold = other
				break
			}
		}
		wait = min(wait, time.Second)
		time.Sleep(wait)
		waited += wait
	}
	waited = 0

	if kind == sendlimit.System {
		defer func() {
			if waiting {
				r.limits.WaitingSystem(g.ids, -1)
			}
		}()
	}
	for {
		if hold == nil {
			// A campaign message gives way to waiting non-campaign messages, but not
			// on its last try, nor when another channel failed to send it.
			h, wait := r.pick(g.ids, kind, tried, lastErr == nil && waited+time.Second < maxPushWait)
			if h == nil {
				if lastErr != nil {
					return lastErr
				}
				if wait > 0 && waited+wait <= maxPushWait {
					if kind == sendlimit.System && !waiting {
						waiting = true
						r.limits.WaitingSystem(g.ids, 1)
					}
					time.Sleep(wait)
					waited += wait
					continue
				}
				return sendlimit.ErrLimited
			}
			hold = h
			if waiting {
				waiting = false
				r.limits.WaitingSystem(g.ids, -1)
			}
		}

		ch := g.find(hold.Server())
		err := ch.Sender.Push(m)
		if err == nil {
			r.limits.Sent(hold)
			return nil
		}

		// Try the next channel; this one comes last for a while.
		r.limits.Release(hold)
		r.limits.Failed(ch.ID)
		if tried == nil {
			tried = make(map[string]bool)
		}
		tried[ch.ID] = true
		lastErr = fmt.Errorf("%s: %w", ch.Name, err)
		hold = nil
	}
}

// pick is Registry.Pick, or PickGivingWay with giveWay.
func (r *Route) pick(ids []string, kind sendlimit.Kind, skip map[string]bool, giveWay bool) (*sendlimit.Hold, time.Duration) {
	if giveWay {
		return r.limits.PickGivingWay(ids, kind, skip)
	}
	return r.limits.Pick(ids, kind, skip)
}

// HoldCampaign takes a sending slot for a campaign message from a From address
// on one of the channels that may send it, to be given to Push in the message's
// SendHold. If every channel is at its limits, it returns how long until one has
// room. It returns neither if the message cannot be held (no channel may ever
// send it): Push then reports the error.
func (r *Route) HoldCampaign(from string) (any, time.Duration) {
	g := r.candidates(from)
	if len(g.chans) == 0 {
		return nil, 0
	}
	h, wait := r.limits.HoldFor(g.ids, sendlimit.Campaign)
	if h == nil {
		return nil, wait
	}
	return h, 0
}

// ReleaseHold gives back a slot from HoldCampaign whose message is not sent.
func (r *Route) ReleaseHold(hold any) {
	if h, ok := hold.(*sendlimit.Hold); ok {
		r.limits.Release(h)
	}
}

// candidates returns the channels that may send a message from an address: the
// ones that list the address, or else its domain, or else all of them.
func (r *Route) candidates(from string) candidates {
	if r.byFrom == nil {
		return r.all
	}
	addr := utils.ParseEmailAddress(from)
	if addr == "" {
		return r.all
	}
	if c, ok := r.byFrom[addr]; ok {
		return c
	}
	if _, domain, ok := strings.Cut(addr, "@"); ok {
		if c, ok := r.byFrom[domain]; ok {
			return c
		}
	}
	return r.all
}

// Flush does nothing: channels send messages as they are pushed.
func (r *Route) Flush() error {
	return nil
}

// Close does nothing: a channel is in many routes, and is closed by its owner.
func (r *Route) Close() error {
	return nil
}
