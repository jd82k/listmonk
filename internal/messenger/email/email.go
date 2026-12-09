package email

import (
	"crypto/tls"
	"fmt"
	"net/mail"
	"net/smtp"
	"net/textproto"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/knadh/listmonk/internal/sendlimit"
	"github.com/knadh/listmonk/internal/utils"
	"github.com/knadh/listmonk/models"
	"github.com/knadh/smtppool/v2"
)

const (
	MessengerName = "email"

	hdrReturnPath = "Return-Path"
	hdrBcc        = "Bcc"
	hdrCc         = "Cc"
	hdrMessageID  = "Message-Id"

	// maxPushWait is the longest a message without a held slot waits in Push
	// for a server's short limit (eg: 10 a second) to let it through, and how
	// long campaign messages give way to waiting system messages. A held one
	// waits until its server's short limits let it through (under a minute).
	maxPushWait = 5 * time.Second
)

// Server represents an SMTP server's credentials.
type Server struct {
	// Name is a unique identifier for the server.
	Name          string            `json:"name"`
	Username      string            `json:"username"`
	Password      string            `json:"password"`
	AuthProtocol  string            `json:"auth_protocol"`
	TLSType       string            `json:"tls_type"`
	TLSSkipVerify bool              `json:"tls_skip_verify"`
	EmailHeaders  map[string]string `json:"email_headers"`
	FromAddresses []string          `json:"from_addresses"`
	UUID          string            `json:"uuid"`

	// UseFor is the kinds of messages the server sends in the default messenger:
	// sendlimit.UseCampaigns, sendlimit.UseSystem. Empty is both.
	UseFor []string `json:"use_for"`

	// Priority orders the servers: lower ones are used first.
	Priority int `json:"priority"`

	// Limits are the server's sending limits, eg: 100 in 24h.
	Limits []sendlimit.Limit `json:"limits"`

	// Reserve is how many messages of each limit of a minute or longer campaigns
	// leave for system messages, on a server used for both.
	Reserve int `json:"reserve"`

	// Rest of the options are embedded directly from the smtppool lib.
	// The JSON tag is for config unmarshal to work.
	//lint:ignore SA5008 ,squash is needed by koanf/mapstructure config unmarshal.
	smtppool.Opt `json:",squash"`

	pool *smtppool.Pool
	id   string
}

// usedFor reports whether the server sends messages of a kind in the default messenger.
func (s *Server) usedFor(kind sendlimit.Kind) bool {
	if len(s.UseFor) == 0 {
		return true
	}
	if kind == sendlimit.Campaign {
		return slices.Contains(s.UseFor, sendlimit.UseCampaigns)
	}
	return slices.Contains(s.UseFor, sendlimit.UseSystem)
}

// ServerID returns the ID a server's sending counts are kept under: its UUID,
// or for a server that has none (from a config file), its name or address.
func ServerID(s Server) string {
	switch {
	case s.UUID != "":
		return s.UUID
	case s.Name != "":
		return s.Name
	}
	return s.Username + "@" + s.Host + ":" + strconv.Itoa(s.Port)
}

// Emailer is the SMTP e-mail messenger.
type Emailer struct {
	name string

	// pools holds groups of SMTP servers indexed by a key ('from'-address
	// or a domain set per SMTPs server). An empty key holds all servers
	// and is the fallback round-robin when there's no match (old behaviour).
	pools map[string][]*Server

	// limits counts what each server sends, shared by all the messengers
	// a server is in.
	limits *sendlimit.Registry

	// groups holds, for each kind of message (its index), the servers that may
	// send it from each pool key: worked out once, as the servers never change.
	groups [2]map[string]group
}

// NormalizeAddr normalizes an e-mail address (strip spaces, lowercase).
func NormalizeAddr(s string) string {
	return strings.ToLower(strings.TrimSpace(s))
}

// New returns an SMTP e-mail Messenger backend with the given SMTP servers.
// Group indicates whether the messenger represents a group of SMTP servers (1 or more)
// that are used as a round-robin pool, or a single server.
func New(name string, servers ...Server) (*Emailer, error) {
	return NewWithLimits(name, nil, servers...)
}

// NewWithLimits returns an SMTP e-mail Messenger backend whose servers keep their
// sending counts in limits, which may be shared with other messengers. A nil
// limits keeps them in memory, for this messenger only.
func NewWithLimits(name string, limits *sendlimit.Registry, servers ...Server) (*Emailer, error) {
	if limits == nil {
		limits = sendlimit.New(nil, nil)
	}
	e := &Emailer{
		name:   name,
		pools:  make(map[string][]*Server),
		limits: limits,
	}

	for _, srv := range servers {
		s := srv

		var auth smtp.Auth
		switch s.AuthProtocol {
		case "cram":
			auth = smtp.CRAMMD5Auth(s.Username, s.Password)
		case "plain":
			auth = smtp.PlainAuth("", s.Username, s.Password, s.Host)
		case "login":
			auth = &smtppool.LoginAuth{Username: s.Username, Password: s.Password}
		case "", "none":
		default:
			return nil, fmt.Errorf("unknown SMTP auth type '%s'", s.AuthProtocol)
		}
		s.Opt.Auth = auth

		// TLS config.
		s.Opt.SSL = smtppool.SSLNone
		if s.TLSType != "none" {
			s.TLSConfig = &tls.Config{}
			if s.TLSSkipVerify {
				s.TLSConfig.InsecureSkipVerify = s.TLSSkipVerify
			} else {
				s.TLSConfig.ServerName = s.Host
			}

			// SSL/TLS, not STARTTLS.
			switch s.TLSType {
			case "TLS":
				s.Opt.SSL = smtppool.SSLTLS
			case "STARTTLS":
				s.Opt.SSL = smtppool.SSLSTARTTLS
			}
		}

		pool, err := smtppool.New(s.Opt)
		if err != nil {
			return nil, err
		}

		s.pool = pool
		s.id = ServerID(s)

		if err := limits.Register(s.id, sendlimit.Config{
			Limits:   s.Limits,
			Reserve:  s.Reserve,
			Priority: s.Priority,
			Both:     s.usedFor(sendlimit.Campaign) && s.usedFor(sendlimit.System),
		}); err != nil {
			return nil, err
		}

		// Add to the global list (empty key) and to each from-address
		// bucket. Duplicate keys across servers are fine and get round-robin'd.
		e.pools[""] = append(e.pools[""], &s)
		for _, addr := range s.FromAddresses {
			if key := NormalizeAddr(addr); key != "" {
				e.pools[key] = append(e.pools[key], &s)
			}
		}
	}

	e.makeGroups()
	return e, nil
}

// group is servers that may send a message, with their IDs for the limits.
type group struct {
	servers []*Server
	ids     []string
}

func newGroup(servers []*Server) group {
	g := group{servers: servers, ids: make([]string, len(servers))}
	for i, s := range servers {
		g.ids[i] = s.id
	}
	return g
}

// makeGroups works out the servers that may send each kind of message. A named
// messenger has one server, chosen for the message, so it sends any kind. In the
// default messenger: the servers used for the kind (or all, if none is), then of
// those, the ones a From address is routed to, if any.
func (e *Emailer) makeGroups() {
	all := e.pools[""]
	for _, kind := range []sendlimit.Kind{sendlimit.Campaign, sendlimit.System} {
		base := all
		if e.name == MessengerName {
			base = slices.DeleteFunc(slices.Clone(all), func(s *Server) bool { return !s.usedFor(kind) })
			if len(base) == 0 {
				base = all
			}
		}

		groups := map[string]group{"": newGroup(base)}
		for key, srvs := range e.pools {
			if key == "" {
				continue
			}
			routed := slices.DeleteFunc(slices.Clone(srvs), func(s *Server) bool { return !slices.Contains(base, s) })
			if len(routed) > 0 {
				groups[key] = newGroup(routed)
			}
		}
		e.groups[kind] = groups
	}
}

// Name returns the messenger's name.
func (e *Emailer) Name() string {
	return e.name
}

// Push sends a message through one of the messenger's servers that is within its
// sending limits: the one held for it (see HoldCampaign) or else the first by
// priority, taking turns. If that server fails, the next one is tried.
func (e *Emailer) Push(m models.Message) error {
	kind := sendlimit.System
	if m.Campaign != nil {
		kind = sendlimit.Campaign
	}

	g := e.candidates(m.From, kind)
	pool := g.servers
	if len(pool) == 0 {
		if h, ok := m.SendHold.(*sendlimit.Hold); ok {
			e.limits.Release(h)
		}
		return fmt.Errorf("no SMTP servers available for messenger %q", e.name)
	}

	// A slot held for the message, on a server that may send it.
	hold, _ := m.SendHold.(*sendlimit.Hold)
	if hold != nil && findServer(pool, hold.Server()) == nil {
		e.limits.Release(hold)
		hold = nil
	}

	var (
		tried   map[string]bool
		lastErr error
		waited  time.Duration
		waiting bool
	)
	// A held message counts in the server's limits shorter than a minute only
	// now that it is sent: wait for them (they free within a minute). It gives
	// way to waiting system messages while it has waited less than maxPushWait.
	// Meanwhile, another server that may send it now takes it, as Pick would.
	for hold != nil {
		giveWay := waited < maxPushWait
		ok, wait := e.limits.Start(hold, kind, giveWay)
		if ok {
			break
		}
		if wait == 0 {
			e.limits.Release(hold)
			hold = nil
			break
		}
		if len(g.ids) > 1 {
			if other, _ := e.pick(g.ids, kind, map[string]bool{hold.Server(): true}, giveWay); other != nil {
				e.limits.Release(hold)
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
				e.limits.WaitingSystem(g.ids, -1)
			}
		}()
	}
	for {
		if hold == nil {
			// A campaign message gives way to waiting system messages, but not on its
			// last try, nor when another server failed to send it.
			h, wait := e.pick(g.ids, kind, tried, lastErr == nil && waited+time.Second < maxPushWait)
			if h == nil {
				if lastErr != nil {
					return lastErr
				}
				if wait > 0 && waited+wait <= maxPushWait {
					if kind == sendlimit.System && !waiting {
						waiting = true
						e.limits.WaitingSystem(g.ids, 1)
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
				e.limits.WaitingSystem(g.ids, -1)
			}
		}

		srv := findServer(pool, hold.Server())
		err := e.send(srv, m)
		if err == nil {
			e.limits.Sent(hold)
			return nil
		}

		// Try the next server; this one comes last for a while.
		e.limits.Release(hold)
		e.limits.Failed(srv.id)
		if tried == nil {
			tried = make(map[string]bool)
		}
		tried[srv.id] = true
		lastErr = err
		hold = nil
	}
}

// pick is Registry.Pick, or PickGivingWay with giveWay.
func (e *Emailer) pick(ids []string, kind sendlimit.Kind, skip map[string]bool, giveWay bool) (*sendlimit.Hold, time.Duration) {
	if giveWay {
		return e.limits.PickGivingWay(ids, kind, skip)
	}
	return e.limits.Pick(ids, kind, skip)
}

// HoldCampaign takes a sending slot for a campaign message from a From address
// on one of the servers that may send it, to be given to Push in the message's
// SendHold. If every server is at its limits, it returns how long until one has
// room. It returns neither if the message cannot be held (no server may ever send
// it): Push then reports the error.
func (e *Emailer) HoldCampaign(from string) (any, time.Duration) {
	g := e.candidates(from, sendlimit.Campaign)
	if len(g.servers) == 0 {
		return nil, 0
	}
	h, wait := e.limits.HoldFor(g.ids, sendlimit.Campaign)
	if h == nil {
		return nil, wait
	}
	return h, 0
}

// ReleaseHold gives back a slot from HoldCampaign whose message is not sent.
func (e *Emailer) ReleaseHold(hold any) {
	if h, ok := hold.(*sendlimit.Hold); ok {
		e.limits.Release(h)
	}
}

// candidates returns the servers that may send a message of a kind from an
// address (makeGroups).
func (e *Emailer) candidates(from string, kind sendlimit.Kind) group {
	groups := e.groups[kind]
	if len(e.pools) > 1 {
		if g, ok := groups[e.poolKey(from)]; ok {
			return g
		}
	}
	return groups[""]
}

func findServer(pool []*Server, id string) *Server {
	for _, s := range pool {
		if s.id == id {
			return s
		}
	}
	return nil
}

// send sends a message through a server.
func (e *Emailer) send(srv *Server, m models.Message) error {
	// Are there attachments?
	var files []smtppool.Attachment
	if m.Attachments != nil {
		files = make([]smtppool.Attachment, 0, len(m.Attachments))
		for _, f := range m.Attachments {
			a := smtppool.Attachment{
				Filename:    f.Name,
				Header:      f.Header,
				Content:     make([]byte, len(f.Content)),
				HTMLRelated: f.IsInline,
			}
			copy(a.Content, f.Content)
			files = append(files, a)
		}
	}

	// Create the email.
	em := smtppool.Email{
		From:        m.From,
		To:          m.To,
		Subject:     m.Subject,
		Attachments: files,
	}

	em.Headers = textproto.MIMEHeader{}

	// Attach SMTP level headers.
	for k, v := range srv.EmailHeaders {
		em.Headers.Set(k, v)
	}

	// Attach e-mail level headers.
	for k, v := range m.Headers {
		em.Headers.Set(k, v[0])
	}

	// Generate Message-Id based on the From address.
	if em.Headers.Get(hdrMessageID) == "" {
		d := "localhost"
		if a, err := mail.ParseAddress(m.From); err == nil {
			d = a.Address[strings.LastIndex(a.Address, "@")+1:]
		}
		if r, err := utils.GenerateRandomString(24); err == nil {
			em.Headers.Set(hdrMessageID, fmt.Sprintf("<%s@%s>", r, d))
		}
	}

	// If the `Return-Path` header is set, it should be set as the
	// the SMTP envelope sender (via the Sender field of the email struct).
	if sender := em.Headers.Get(hdrReturnPath); sender != "" {
		em.Sender = sender
		em.Headers.Del(hdrReturnPath)
	}

	// If the `Bcc` header is set, it should be set on the Envelope
	if bcc := em.Headers.Get(hdrBcc); bcc != "" {
		for _, part := range strings.Split(bcc, ",") {
			em.Bcc = append(em.Bcc, strings.TrimSpace(part))
		}
		em.Headers.Del(hdrBcc)
	}

	// If the `Cc` header is set, it should be set on the Envelope
	if cc := em.Headers.Get(hdrCc); cc != "" {
		for _, part := range strings.Split(cc, ",") {
			em.Cc = append(em.Cc, strings.TrimSpace(part))
		}
		em.Headers.Del(hdrCc)
	}

	switch m.ContentType {
	case "plain":
		em.Text = []byte(m.Body)
	default:
		em.HTML = m.Body
		if len(m.AltBody) > 0 {
			em.Text = m.AltBody
		}
	}

	return srv.pool.Send(em)
}

// Flush flushes the message queue to the server.
func (e *Emailer) Flush() error {
	return nil
}

// Close closes the SMTP pools.
func (e *Emailer) Close() error {
	for _, s := range e.pools[""] {
		s.pool.Close()
	}
	return nil
}

// poolKey returns the key of the pool of servers configured to handle the given
// From address: the address, or its domain. It returns "" if there is none.
func (e *Emailer) poolKey(from string) string {
	addr := utils.ParseEmailAddress(from)
	if addr == "" {
		return ""
	}

	if _, ok := e.pools[addr]; ok {
		return addr
	}

	if _, after, ok := strings.Cut(addr, "@"); ok {
		if _, ok := e.pools[after]; ok {
			return after
		}
	}

	return ""
}
