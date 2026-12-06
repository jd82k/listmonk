// Package listhooks posts a signed notification to a URL set in the config
// whenever lists are created, updated or deleted, so that an external service
// that keeps a copy of the lists can read them again.
package listhooks

import (
	"bytes"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"net/url"
	"time"

	"github.com/gofrs/uuid/v5"
)

const (
	EventCreated = "list.created"
	EventUpdated = "list.updated"
	EventDeleted = "list.deleted"
)

// Opt is the notifier's config.
type Opt struct {
	URL    string `json:"url"`
	Secret string `json:"secret"`
}

// Notifier posts list events. A nil Notifier does nothing.
type Notifier struct {
	url    string
	secret string
	client *http.Client
	log    *log.Logger

	// Waits before each retry.
	retries []time.Duration
}

// Payload is the body of a notification. It only names the lists: the
// receiver reads them through the API.
type Payload struct {
	ID         string    `json:"id"`
	Event      string    `json:"event"`
	ListIDs    []int     `json:"list_ids"`
	OccurredAt time.Time `json:"occurred_at"`
}

// New returns a Notifier, or nil when no URL is set.
func New(o Opt, lo *log.Logger) *Notifier {
	if o.URL == "" {
		return nil
	}
	if lo == nil {
		lo = log.Default()
	}

	return &Notifier{
		url:    o.URL,
		secret: o.Secret,
		log:    lo,
		client: &http.Client{
			Timeout: 10 * time.Second,
			// The receiver answers itself, a redirect is an error.
			CheckRedirect: func(*http.Request, []*http.Request) error {
				return http.ErrUseLastResponse
			},
		},
		retries: []time.Duration{5 * time.Second, 30 * time.Second, 2 * time.Minute},
	}
}

// Notify posts an event for the given lists in the background, so that it
// never slows down the request that changed them. A failed post is retried a
// few times, then logged.
func (n *Notifier) Notify(event string, listIDs []int) {
	if n == nil || len(listIDs) == 0 {
		return
	}

	id, err := uuid.NewV4()
	if err != nil {
		n.log.Printf("error generating list webhook ID: %v", err)
		return
	}

	body, err := json.Marshal(Payload{
		ID:         id.String(),
		Event:      event,
		ListIDs:    listIDs,
		OccurredAt: time.Now().UTC(),
	})
	if err != nil {
		n.log.Printf("error encoding list webhook: %v", err)
		return
	}

	go n.deliver(event, id.String(), body)
}

func (n *Notifier) deliver(event, id string, body []byte) {
	for attempt := 0; ; attempt++ {
		err := n.post(body)
		if err == nil {
			return
		}

		if attempt >= len(n.retries) {
			n.log.Printf("error sending list webhook %s (%s) after %d attempts: %v", event, id, attempt+1, err)
			return
		}
		time.Sleep(n.retries[attempt])
	}
}

func (n *Notifier) post(body []byte) error {
	req, err := http.NewRequest(http.MethodPost, n.url, bytes.NewReader(body))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("User-Agent", "listmonk")
	if n.secret != "" {
		req.Header.Set("X-Listmonk-Signature", "sha256="+Sign(n.secret, body))
	}

	resp, err := n.client.Do(req)
	if err != nil {
		// Without the URL, which may carry a token in its query
		var uerr *url.Error
		if errors.As(err, &uerr) {
			return uerr.Err
		}
		return err
	}
	defer resp.Body.Close()
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))

	if resp.StatusCode < 200 || resp.StatusCode > 299 {
		return fmt.Errorf("status %d", resp.StatusCode)
	}

	return nil
}

// Sign returns the hex HMAC-SHA256 of the body with the secret.
func Sign(secret string, body []byte) string {
	m := hmac.New(sha256.New, []byte(secret))
	m.Write(body)
	return hex.EncodeToString(m.Sum(nil))
}
