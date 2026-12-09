package bounce

import (
	"fmt"
	"log"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/jmoiron/sqlx"
	"github.com/knadh/listmonk/internal/bounce/mailbox"
	"github.com/knadh/listmonk/models"
)

// Mailbox represents a POP/IMAP mailbox client that can scan messages and pass
// them to a given channel.
type Mailbox interface {
	Scan(limit int, ch chan models.Bounce) error
}

// Channel is an SMTP server or messenger whose bounces come back through its
// own webhook URL and/or mailbox.
type Channel struct {
	UUID string
	Name string

	// Webhook is nil if the channel's webhook URL takes no notifications.
	Webhook *models.ChannelWebhook

	// Mailbox is nil if no mailbox is scanned for the channel's bounces.
	Mailbox *models.ChannelMailbox
}

// Opt represents bounce processing options.
type Opt struct {
	// WebhooksEnabled turns the channels' webhook URLs on.
	WebhooksEnabled bool

	Channels []Channel

	RecordBounceCB func(models.Bounce) error
}

// scanner scans a mailbox at an interval for the channels whose bounces come
// back to it.
type scanner struct {
	key      string
	settings models.ChannelMailbox
	channel  string
	host     string
	box      Mailbox
	interval time.Duration
}

// Manager handles e-mail bounces.
type Manager struct {
	queue    chan models.Bounce
	hooks    map[string]*Hook // by channel UUID
	scanners []scanner
	queries  *Queries
	opt      Opt
	log      *log.Logger
}

// Queries contains the queries.
type Queries struct {
	DB          *sqlx.DB
	RecordQuery *sqlx.Stmt
}

// New returns a new instance of the bounce manager. A channel whose webhook or
// mailbox cannot be set up is logged and goes without it.
func New(opt Opt, q *Queries, lo *log.Logger) *Manager {
	m := &Manager{
		opt:     opt,
		queries: q,
		queue:   make(chan models.Bounce, 1000),
		hooks:   make(map[string]*Hook),
		log:     lo,
	}

	for _, ch := range opt.Channels {
		if ch.Webhook != nil && opt.WebhooksEnabled {
			h, err := NewHook(ch.Name, *ch.Webhook)
			if err != nil {
				lo.Printf("error setting up the bounce webhook of %s: %v", ch.Name, err)
			} else {
				m.hooks[ch.UUID] = h
			}
		}

		if ch.Mailbox != nil {
			s, err := newScanner(ch.Name, *ch.Mailbox, lo)
			if err != nil {
				lo.Printf("error setting up the bounce mailbox of %s: %v", ch.Name, err)
				continue
			}

			// A mailbox that several channels share is scanned once, and its
			// bounces are recorded as all of theirs.
			i := slices.IndexFunc(m.scanners, func(o scanner) bool { return o.key == s.key })
			if i >= 0 {
				if s.settings != m.scanners[i].settings {
					lo.Printf("bounce mailbox %s of %s is shared with %s, whose mailbox settings are used", s.host, ch.Name, m.scanners[i].channel)
				}
				m.scanners[i].channel += ", " + ch.Name
			} else {
				m.scanners = append(m.scanners, s)
			}
		}
	}

	return m
}

func newScanner(channel string, b models.ChannelMailbox, lo *log.Logger) (scanner, error) {
	interval, err := time.ParseDuration(b.ScanInterval)
	if err != nil || interval < time.Minute {
		return scanner{}, fmt.Errorf("invalid scan interval %q", b.ScanInterval)
	}
	opt := mailbox.Opt{
		Host:          b.Host,
		Port:          b.Port,
		AuthProtocol:  b.AuthProtocol,
		Username:      b.Username,
		Password:      b.Password,
		Folder:        b.Folder,
		TLSEnabled:    b.TLSEnabled,
		TLSSkipVerify: b.TLSSkipVerify,
		ScanInterval:  interval,
	}

	folder := b.Folder
	if b.Type == "imap" && folder == "" {
		folder = "INBOX"
	}
	key := strings.Join([]string{b.Type, strings.ToLower(b.Host), strconv.Itoa(b.Port), b.Username, folder}, "\x00")
	s := scanner{key: key, settings: b, channel: channel, host: b.Host, interval: interval}
	switch b.Type {
	case "pop":
		s.box = mailbox.NewPOP(opt, lo)
	case "imap":
		s.box = mailbox.NewIMAP(opt, lo)
	default:
		return scanner{}, fmt.Errorf("unknown bounce mailbox type %q", b.Type)
	}
	return s, nil
}

// Hook returns the webhook of the channel with the UUID, or nil if it has none.
func (m *Manager) Hook(uuid string) *Hook {
	return m.hooks[uuid]
}

// Run is a blocking function that listens for bounce events from webhooks and or mailboxes
// and executes them on the DB.
func (m *Manager) Run() {
	for _, s := range m.scanners {
		go m.runScanner(s)
	}

	for b := range m.queue {
		if b.CreatedAt.IsZero() {
			b.CreatedAt = time.Now()
		}

		if err := m.opt.RecordBounceCB(b); err != nil {
			continue
		}
	}
}

// runScanner runs a blocking loop that scans a channel's mailbox at its interval
// and records the bounces found as the channel's.
func (m *Manager) runScanner(s scanner) {
	ch := make(chan models.Bounce, 100)
	go func() {
		for b := range ch {
			b.Channel = s.channel
			m.queue <- b
		}
	}()

	for {
		m.log.Printf("scanning bounce mailbox %s of %s", s.host, s.channel)
		if err := s.box.Scan(1000, ch); err != nil {
			m.log.Printf("error scanning bounce mailbox %s of %s: %v", s.host, s.channel, err)
		}

		time.Sleep(s.interval)
	}
}

// Record records a new bounce event given the subscriber's email or UUID.
func (m *Manager) Record(b models.Bounce) error {
	m.queue <- b
	return nil
}
