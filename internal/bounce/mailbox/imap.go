package mailbox

import (
	"crypto/tls"
	"fmt"
	"log"
	"net"
	"strconv"
	"time"

	"github.com/emersion/go-imap/v2"
	"github.com/emersion/go-imap/v2/imapclient"
	"github.com/knadh/listmonk/models"
)

// imapTimeout caps dialing. imapclient itself times out each command write
// and each server response after 30s (5 minutes for a message body).
const imapTimeout = 30 * time.Second

// IMAP represents an IMAP mailbox.
type IMAP struct {
	opt Opt
	lo  *log.Logger
}

// NewIMAP returns a new instance of the IMAP mailbox client.
func NewIMAP(opt Opt, lo *log.Logger) *IMAP {
	return &IMAP{opt: opt, lo: lo}
}

// Scan scans the mailbox folder, oldest messages first, and pushes the bounces
// found into the given channel. The scanned messages are deleted from the
// server. A positive limit caps the number of messages scanned.
func (m *IMAP) Scan(limit int, ch chan models.Bounce) error {
	c, err := m.connect()
	if err != nil {
		return err
	}
	defer c.Close()

	bounces, err := m.scan(c, limit)

	// Send the bounces only after the IMAP work is done: the client drops a
	// connection that stays silent for 30s, which a full channel could cause.
	for _, b := range bounces {
		ch <- b
	}

	return err
}

// scan fetches, parses and deletes up to limit messages, then logs out.
func (m *IMAP) scan(c *imapclient.Client, limit int) ([]models.Bounce, error) {
	if m.opt.AuthProtocol != "none" {
		if err := c.Login(m.opt.Username, m.opt.Password).Wait(); err != nil {
			return nil, err
		}
	}

	folder := m.opt.Folder
	if folder == "" {
		folder = "INBOX"
	}

	sel, err := c.Select(folder, nil).Wait()
	if err != nil {
		return nil, fmt.Errorf("error selecting folder %q: %w", folder, err)
	}
	if sel.NumMessages == 0 {
		return nil, c.Logout().Wait()
	}

	// UIDs grow in arrival order, so ascending UIDs are the oldest messages first.
	// Messages flagged deleted by an earlier scan whose expunge failed were
	// recorded then.
	res, err := c.UIDSearch(&imap.SearchCriteria{NotFlag: []imap.Flag{imap.FlagDeleted}}, nil).Wait()
	if err != nil {
		return nil, err
	}
	uids := res.AllUIDs()
	if limit > 0 && len(uids) > limit {
		uids = uids[:limit]
	}
	if len(uids) == 0 {
		return nil, c.Logout().Wait()
	}

	var (
		out     []models.Bounce
		done    []imap.UID
		section = &imap.FetchItemBodySection{Peek: true}
	)
	for _, uid := range uids {
		msgs, err := c.Fetch(imap.UIDSetNum(uid), &imap.FetchOptions{
			UID:         true,
			BodySection: []*imap.FetchItemBodySection{section},
		}).Collect()
		if err != nil {
			m.lo.Printf("error retrieving bounce message %d: %v", uid, err)
			continue
		}
		if len(msgs) == 0 {
			m.lo.Printf("error retrieving bounce message %d: message not found", uid)
			continue
		}

		// A message that was read is deleted, bounce or not; one that could
		// not be read is tried again on the next scan.
		done = append(done, uid)
		bounces, err := parseBounce(msgs[0].FindBodySection(section))
		if err != nil {
			m.lo.Printf("error parsing bounce message %d: %v", uid, err)
			continue
		}
		for _, b := range bounces {
			b.Source = m.opt.Host
			out = append(out, b)
		}
	}

	if len(done) == 0 {
		return out, c.Logout().Wait()
	}

	// Delete the messages read, and only those. If they cannot be flagged, their
	// bounces are left for the next scan, so that none is recorded twice.
	set := imap.UIDSetNum(done...)
	if err := c.Store(set, &imap.StoreFlags{
		Op:     imap.StoreFlagsAdd,
		Flags:  []imap.Flag{imap.FlagDeleted},
		Silent: true,
	}, nil).Close(); err != nil {
		return nil, err
	}

	// Without UIDPLUS, EXPUNGE also removes other messages flagged deleted.

	var expunge *imapclient.ExpungeCommand
	if c.Caps().Has(imap.CapUIDPlus) {
		expunge = c.UIDExpunge(set)
	} else {
		expunge = c.Expunge()
	}
	if err := expunge.Close(); err != nil {
		return out, err
	}

	return out, c.Logout().Wait()
}

// connect dials the server: implicit TLS when TLSEnabled, otherwise a plain
// connection that is upgraded with STARTTLS when the server offers it.
func (m *IMAP) connect() (*imapclient.Client, error) {
	addr := net.JoinHostPort(m.opt.Host, strconv.Itoa(m.opt.Port))
	opt := &imapclient.Options{
		TLSConfig: &tls.Config{InsecureSkipVerify: m.opt.TLSSkipVerify},
		Dialer:    &net.Dialer{Timeout: imapTimeout},
	}

	if m.opt.TLSEnabled {
		c, err := imapclient.DialTLS(addr, opt)
		if err != nil {
			return nil, err
		}
		if err := c.WaitGreeting(); err != nil {
			c.Close()
			return nil, err
		}
		return c, nil
	}

	c, err := imapclient.DialInsecure(addr, opt)
	if err != nil {
		return nil, err
	}
	if err := c.WaitGreeting(); err != nil {
		c.Close()
		return nil, err
	}
	if !c.Caps().Has(imap.CapStartTLS) {
		return c, nil
	}

	// imapclient can only issue STARTTLS on a fresh connection, so reconnect.
	c.Logout().Wait()
	c.Close()
	return imapclient.DialStartTLS(addr, opt)
}
