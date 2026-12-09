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

	// The messages left in the folder: not listmonk's bounces. They are not
	// read again while the folder keeps its UIDVALIDITY. Only the scanner's
	// goroutine uses them.
	kept     map[imap.UID]struct{}
	validity uint32
}

// NewIMAP returns a new instance of the IMAP mailbox client.
func NewIMAP(opt Opt, lo *log.Logger) *IMAP {
	return &IMAP{opt: opt, lo: lo}
}

// Scan scans the mailbox folder, oldest messages first, and pushes the bounces
// found into the given channel. Only listmonk's own bounces are deleted from
// the server; other messages are left unchanged, not even marked read, and are
// not read again. A positive limit caps the number of messages read.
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

// scan fetches and parses up to limit messages not read before, deletes
// listmonk's bounces among them, then logs out.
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
	if sel.UIDValidity != m.validity || m.kept == nil {
		m.kept = map[imap.UID]struct{}{}
		m.validity = sel.UIDValidity
	}
	if sel.NumMessages == 0 {
		clear(m.kept)
		return nil, c.Logout().Wait()
	}

	// UIDs grow in arrival order, so ascending UIDs are the oldest messages first.
	// Messages flagged deleted, by people or by an earlier scan whose expunge
	// did not happen (their bounces were recorded then), are skipped.
	res, err := c.UIDSearch(&imap.SearchCriteria{NotFlag: []imap.Flag{imap.FlagDeleted}}, nil).Wait()
	if err != nil {
		return nil, err
	}
	var (
		uids    []imap.UID
		present = map[imap.UID]struct{}{}
	)
	for _, uid := range res.AllUIDs() {
		present[uid] = struct{}{}
		if _, ok := m.kept[uid]; !ok {
			uids = append(uids, uid)
		}
	}
	// Forget the kept messages that are gone.
	for uid := range m.kept {
		if _, ok := present[uid]; !ok {
			delete(m.kept, uid)
		}
	}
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

		// One that could not be read is tried again on the next scan.
		raw := msgs[0].FindBodySection(section)
		if len(raw) == 0 {
			m.lo.Printf("error fetching bounce message %d: no body returned", uid)
			continue
		}
		bounces, remove, err := take(raw)
		if err != nil {
			m.lo.Printf("error parsing bounce message %d, left in the mailbox: %v", uid, err)
		}
		if !remove {
			m.kept[uid] = struct{}{}
			continue
		}
		done = append(done, uid)
		for _, b := range bounces {
			b.Source = m.opt.Host
			out = append(out, b)
		}
	}

	if len(done) == 0 {
		return out, c.Logout().Wait()
	}

	// Delete listmonk's bounces, and only those. If they cannot be flagged, their
	// bounces are left for the next scan, so that none is recorded twice.
	set := imap.UIDSetNum(done...)
	if err := c.Store(set, &imap.StoreFlags{
		Op:     imap.StoreFlagsAdd,
		Flags:  []imap.Flag{imap.FlagDeleted},
		Silent: true,
	}, nil).Close(); err != nil {
		return nil, err
	}

	// Without UIDPLUS there is only EXPUNGE, which would also remove the
	// messages people flagged deleted: the bounces stay flagged, skipped by
	// later scans, until a mail client or the server expunges them.
	if c.Caps().Has(imap.CapUIDPlus) {
		if err := c.UIDExpunge(set).Close(); err != nil {
			return out, err
		}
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
