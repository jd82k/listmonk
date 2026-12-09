package email

import (
	"crypto/tls"
	"encoding/json"
	"fmt"
	"net/mail"
	"net/smtp"
	"net/textproto"
	"strings"

	"github.com/knadh/listmonk/internal/sendlimit"
	"github.com/knadh/listmonk/internal/utils"
	"github.com/knadh/listmonk/models"
	"github.com/knadh/smtppool/v2"
)

const (
	hdrReturnPath = "Return-Path"
	hdrBcc        = "Bcc"
	hdrCc         = "Cc"
	hdrMessageID  = "Message-Id"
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

	// Priority orders the channels of a route: lower ones are used first.
	Priority int `json:"priority"`

	// Limits are the server's sending limits, eg: 100 in 24h.
	Limits []sendlimit.Limit `json:"limits"`

	// Reserve is how many messages of each limit of a minute or longer campaigns
	// leave for other messages.
	Reserve int `json:"reserve"`

	// ReturnPath is the envelope sender of messages without a Return-Path
	// header: the address of the server's bounce mailbox, if any.
	ReturnPath string `json:"-"`

	// Provider is the provider of the server's bounce webhook, if any.
	Provider string `json:"-"`

	// Rest of the options are embedded directly from the smtppool lib.
	// The JSON tag is for config unmarshal to work.
	//lint:ignore SA5008 ,squash is needed by koanf/mapstructure config unmarshal.
	smtppool.Opt `json:",squash"`
}

// Emailer sends messages through one SMTP server. Sending limits and the choice
// of a server are the route's (internal/messenger/route).
type Emailer struct {
	srv  Server
	pool *smtppool.Pool
}

// New returns an Emailer that sends through an SMTP server.
func New(s Server) (*Emailer, error) {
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
	return &Emailer{srv: s, pool: pool}, nil
}

// Push sends a message through the server.
func (e *Emailer) Push(m models.Message) error {
	return e.send(m)
}

// send sends a message through the server.
func (e *Emailer) send(m models.Message) error {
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
	for k, v := range e.srv.EmailHeaders {
		em.Headers.Set(k, v)
	}

	// Attach e-mail level headers.
	for k, v := range m.Headers {
		em.Headers.Set(k, v[0])
	}

	// Have the provider send back which campaign message this is in its
	// notifications: an unsubscribe at the provider then leaves only the
	// campaign's lists, as one with listmonk's own link does.
	if h := models.MessageRefHeaders[e.srv.Provider]; h != "" && em.Headers.Get(h) == "" {
		ref := models.MessageRef{CampaignUUID: m.Headers.Get(models.EmailHeaderCampaignUUID)}
		if ref.CampaignUUID != "" {
			b, _ := json.Marshal(ref)
			em.Headers.Set(h, string(b))
		}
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
	} else if e.srv.ReturnPath != "" {
		em.Sender = e.srv.ReturnPath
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

	return e.pool.Send(em)
}

// Close closes the SMTP pool.
func (e *Emailer) Close() error {
	e.pool.Close()
	return nil
}
