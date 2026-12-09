package models

import (
	"encoding/json"
	"time"
)

const (
	BounceTypeHard      = "hard"
	BounceTypeSoft      = "soft"
	BounceTypeComplaint = "complaint"
)

// Bounce represents a single bounce event.
type Bounce struct {
	ID        int             `db:"id" json:"id"`
	Type      string          `db:"type" json:"type"`
	Source    string          `db:"source" json:"source"`
	Channel   string          `db:"channel" json:"channel"`
	Meta      json.RawMessage `db:"meta" json:"meta"`
	CreatedAt time.Time       `db:"created_at" json:"created_at"`

	// One of these should be provided.
	Email            string `db:"email" json:"email,omitempty"`
	SubscriberUUID   string `db:"subscriber_uuid" json:"subscriber_uuid,omitempty"`
	SubscriberID     int    `db:"subscriber_id" json:"subscriber_id,omitempty"`
	SubscriberName   string `db:"subscriber_name" json:"-"`
	SubscriberStatus string `db:"subscriber_status" json:"subscriber_status"`

	CampaignUUID string           `db:"campaign_uuid" json:"campaign_uuid,omitempty"`
	Campaign     *json.RawMessage `db:"campaign" json:"campaign"`

	// Pseudofield for getting the total number of bounces
	// in searches and queries.
	Total int `db:"total" json:"-"`
}

// MessageRef names the campaign of a campaign message, in a header that a
// provider sends back in its notifications about the message:
// "X-MJ-EventPayload" for Mailjet, "X-MT-Custom-Variables" for Mailtrap. The
// recipient is the notification's e-mail. Kept short: the header must fit one
// line (76 characters), as Mailtrap reads it unfolded.
type MessageRef struct {
	CampaignUUID string `json:"campaign"`
}

// MessageRefHeaders are the headers that providers send back, by provider.
var MessageRefHeaders = map[string]string{
	"mailjet":  "X-MJ-EventPayload",
	"mailtrap": "X-MT-Custom-Variables",
}

// ProviderUnsubscribe is a recipient who unsubscribed at the provider, with the
// List-Unsubscribe header that some providers put in place of listmonk's.
type ProviderUnsubscribe struct {
	Email string

	// The campaign of the message they unsubscribed from, if the provider sent
	// it back (not for other messages, or ones sent before listmonk asked).
	MessageRef
}

// BounceCampaign is parsed from the bounce's raw campaign JSON for rendering in HTML views.
type BounceCampaign struct {
	ID   int    `json:"id"`
	Name string `json:"name"`
}

// Campaigns unmarshals the bounce's raw campaign JSON, or returns nil if the
// bounce isn't associated with a campaign.
func (b Bounce) Campaigns() *BounceCampaign {
	if b.Campaign == nil || len(*b.Campaign) == 0 {
		return nil
	}

	var out BounceCampaign
	if err := json.Unmarshal(*b.Campaign, &out); err != nil {
		return nil
	}

	return &out
}
