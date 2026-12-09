package main

import (
	"strconv"

	"github.com/knadh/koanf/v2"
	"github.com/knadh/listmonk/internal/core"
	"github.com/knadh/listmonk/internal/manager"
	"github.com/knadh/listmonk/internal/messenger/email"
	"github.com/knadh/listmonk/internal/messenger/postback"
	"github.com/knadh/listmonk/internal/messenger/route"
	"github.com/knadh/listmonk/internal/sendlimit"
)

// Sending targets: the kinds of route a name can be.
const (
	routeGroup = "group"
)

// sending holds the channels (SMTP servers and messengers) that messages are
// sent through, and the routes they are sent by: one for each sending group and
// one for each channel.
type sending struct {
	limits   *sendlimit.Registry
	channels []*route.Channel

	// routes are the sending groups and then the channels, by name.
	routes []*route.Route
	types  map[string]string // route name: routeGroup, route.TypeSMTP, route.TypeMessenger
	uuids  map[string]string // route name: the UUID of its group or channel

	// system is the route system e-mails go through. Never nil: one with no
	// channels if the setting names no route that exists.
	system *route.Route

	// transactional and campaigns are the names of the routes transactional
	// messages that choose none go through and that new campaigns start with,
	// or "" if the setting names no route that exists.
	transactional string
	campaigns     string

	// systemBroken is true if system e-mails have no channel to go through.
	systemBroken bool
}

// channelID returns the key of a channel's sending counts: its UUID, or for one
// that has none (from a config file), its name.
func channelID(uuid, name string) string {
	if uuid != "" {
		return uuid
	}
	return name
}

// initSending initializes the enabled channels, a route for each sending group
// and each channel, and the sending counts their channels share.
func initSending(ko *koanf.Koanf) *sending {
	s := &sending{
		limits: sendlimit.New(channelUsageStore{q: queries}, lo),
		types:  map[string]string{},
		uuids:  map[string]string{},
	}

	// Campaigns follow the renames of sending groups and channels saved since the
	// last start, before any is processed. Only an instance that processes
	// campaigns does it: a passive one starting must not rename them under an
	// active one that still has the old names.
	if ko.Bool("passive") {
		lo.Println("passive mode: campaigns follow renamed sending groups when an active instance starts")
	} else if err := core.ApplySendingRenames(db); err != nil {
		lo.Fatalf("error renaming the sending groups of campaigns: %v", err)
	}

	// Channels by UUID, for the groups, and the UUID of each channel.
	var (
		byUUID = map[string]*route.Channel{}
		uuids  []string
	)
	add := func(uuid string, ch *route.Channel, cfg sendlimit.Config) {
		if err := s.limits.Register(ch.ID, cfg); err != nil {
			lo.Fatalf("error initializing %s: %v", ch.Name, err)
		}
		s.channels = append(s.channels, ch)
		uuids = append(uuids, uuid)
		if uuid != "" {
			byUUID[uuid] = ch
		}
	}

	// SMTP servers.
	for i, item := range ko.Slices("smtp") {
		if !item.Bool("enabled") {
			continue
		}
		var srv email.Server
		if err := item.UnmarshalWithConf("", &srv, koanf.UnmarshalConf{Tag: "json"}); err != nil {
			lo.Fatalf("error reading SMTP config: %v", err)
		}
		if srv.Name == "" {
			srv.Name = "smtp-" + strconv.Itoa(i+1)
		}
		// Bounces come back to the server's bounce mailbox.
		if item.Bool("bounces.enabled") && item.Bool("bounces.mailbox.enabled") {
			srv.ReturnPath = item.String("bounces.mailbox.return_path")
		}
		if item.Bool("bounces.enabled") {
			srv.Provider = item.String("bounces.webhook.provider")
		}
		em, err := email.New(srv)
		if err != nil {
			lo.Fatalf("error initializing SMTP server %s: %v", srv.Name, err)
		}
		add(srv.UUID, &route.Channel{
			ID:            channelID(srv.UUID, srv.Name),
			Name:          srv.Name,
			Type:          route.TypeSMTP,
			FromAddresses: srv.FromAddresses,
			Sender:        em,
		}, sendlimit.Config{Limits: srv.Limits, Reserve: srv.Reserve, Priority: srv.Priority})
		lo.Printf("initialized SMTP server %s: %s@%s", srv.Name, srv.Username, srv.Host)
	}

	// HTTP postback messengers.
	for _, item := range ko.Slices("messengers") {
		if !item.Bool("enabled") {
			continue
		}
		var o postback.Options
		if err := item.UnmarshalWithConf("", &o, koanf.UnmarshalConf{Tag: "json"}); err != nil {
			lo.Fatalf("error reading Postback config: %v", err)
		}
		p, err := postback.New(o)
		if err != nil {
			lo.Fatalf("error initializing Postback messenger %s: %v", o.Name, err)
		}
		var limits []sendlimit.Limit
		if err := item.UnmarshalWithConf("limits", &limits, koanf.UnmarshalConf{Tag: "json"}); err != nil {
			lo.Fatalf("error reading the sending limits of messenger %s: %v", o.Name, err)
		}
		uuid := item.String("uuid")
		add(uuid, &route.Channel{
			ID:            channelID(uuid, o.Name),
			Name:          o.Name,
			Type:          route.TypeMessenger,
			FromAddresses: item.Strings("from_addresses"),
			Sender:        p,
		}, sendlimit.Config{Limits: limits, Reserve: item.Int("reserve"), Priority: item.Int("priority")})
		lo.Printf("initialized Postback messenger: %s", o.Name)
	}

	// A route for each sending group, of its enabled channels.
	targets := map[string]*route.Route{}
	for _, g := range ko.Slices("sending.groups") {
		name := g.String("name")
		var chans []*route.Channel
		for _, id := range g.Strings("members") {
			if ch, ok := byUUID[id]; ok {
				chans = append(chans, ch)
			}
		}
		r := route.New(name, s.limits, chans)
		s.routes = append(s.routes, r)
		s.types[name] = routeGroup
		s.uuids[name] = g.String("uuid")
		targets[g.String("uuid")] = r
		if len(chans) == 0 {
			lo.Printf("warning: sending group %s has no enabled channels", name)
		}
	}

	// And one for each channel, which is chosen by its name.
	for i, ch := range s.channels {
		r := route.New(ch.Name, s.limits, []*route.Channel{ch})
		s.routes = append(s.routes, r)
		s.types[ch.Name] = ch.Type
		s.uuids[ch.Name] = uuids[i]
		if uuids[i] != "" {
			targets[uuids[i]] = r
		}
	}

	// What system e-mails and transactional messages go through, and what new
	// campaigns start with.
	target := func(key string) *route.Route {
		r := targets[ko.String(key)]
		if r == nil {
			lo.Printf("error: %s names no sending group or enabled channel. choose one in Settings -> Sending groups", key)
		}
		return r
	}
	if r := target("sending.system"); r != nil {
		s.system = r
		if len(r.Channels()) == 0 {
			lo.Printf("error: system e-mails cannot be sent: %s has no enabled channels. choose another in Settings -> Sending groups", r.Name())
		}
	} else {
		s.system = route.New("", s.limits, nil)
	}
	s.systemBroken = len(s.system.Channels()) == 0
	if r := target("sending.transactional"); r != nil {
		s.transactional = r.Name()
	}
	if r := target("sending.campaigns"); r != nil {
		s.campaigns = r.Name()
	}

	// Delete the counts no limit needs any more, and write new ones in batches.
	s.limits.Prune()
	go s.limits.Run()

	return s
}

// messengers returns the routes as the campaign manager's messengers.
func (s *sending) messengers() []manager.Messenger {
	out := make([]manager.Messenger, len(s.routes))
	for i, r := range s.routes {
		out[i] = r
	}
	return out
}

// close writes the sending counts, closes the channels, and writes the counts of
// what was still being sent: before the DB closes.
func (s *sending) close() {
	s.limits.Stop()
	for _, ch := range s.channels {
		ch.Sender.Close()
	}
	s.limits.Flush()
}
