package bounce

import (
	"encoding/json"
	"errors"
	"fmt"

	"github.com/knadh/listmonk/internal/bounce/webhooks"
	"github.com/knadh/listmonk/models"
	"github.com/labstack/echo/v5"
)

// ErrUnknownType is returned for a notification type a provider does not send.
var ErrUnknownType = errors.New("unknown notification type")

// Hook takes the bounce notifications that one channel's provider sends to the
// channel's webhook URL.
type Hook struct {
	// Channel is the name of the channel, recorded with its bounces.
	Channel  string
	Provider string

	ses          *webhooks.SES
	azure        *webhooks.Azure
	sendgrid     *webhooks.Sendgrid
	postmark     *webhooks.Postmark
	forwardemail *webhooks.Forwardemail
	lettermint   *webhooks.Lettermint
	resend       *webhooks.Resend
	mailgun      *webhooks.Mailgun
	mailjet      *webhooks.Mailjet
	mailtrap     *webhooks.Mailtrap
}

// NewHook returns the webhook of a channel for its provider.
func NewHook(channel string, w models.ChannelWebhook) (*Hook, error) {
	h := &Hook{Channel: channel, Provider: w.Provider}

	var err error
	switch w.Provider {
	case "ses":
		h.ses = webhooks.NewSES(w.TopicARNs)
	case "azure":
		h.azure = webhooks.NewAzure(w.SharedSecret, w.SharedSecretHeader)
	case "sendgrid":
		h.sendgrid, err = webhooks.NewSendgrid(w.Key)
	case "postmark":
		h.postmark = webhooks.NewPostmark(w.Username, w.Password)
	case "forwardemail":
		h.forwardemail = webhooks.NewForwardemail([]byte(w.Key))
	case "lettermint":
		h.lettermint = webhooks.NewLettermint([]byte(w.Key))
	case "resend":
		h.resend, err = webhooks.NewResend(w.Key)
	case "mailgun":
		h.mailgun, err = webhooks.NewMailgun(w.Key)
	case "mailjet":
		h.mailjet = webhooks.NewMailjet(w.Username, w.Password)
	case "mailtrap":
		h.mailtrap, err = webhooks.NewMailtrap(w.Key)
	default:
		return nil, fmt.Errorf("unknown bounce provider %q", w.Provider)
	}
	if err != nil {
		return nil, err
	}

	return h, nil
}

// Process checks a notification sent to the channel's webhook URL and returns
// its bounces, recorded as the channel's, and those who unsubscribed at the
// provider. resp, if not nil, is the reply that the
// provider expects in place of the usual one (a subscription validation).
func (h *Hook) Process(c *echo.Context, body []byte) (bounces []models.Bounce, unsubs []models.ProviderUnsubscribe, resp json.RawMessage, err error) {
	hdr := c.Request().Header

	switch h.Provider {
	// Amazon SES, through SNS.
	case "ses":
		switch hdr.Get("X-Amz-Sns-Message-Type") {
		// SNS webhook registration confirmation. Only after these are processed will the endpoint
		// start getting bounce notifications.
		case "SubscriptionConfirmation", "UnsubscribeConfirmation":
			err = h.ses.ProcessSubscription(body)
		case "Notification":
			var b models.Bounce
			if b, err = h.ses.ProcessBounce(body); err == nil {
				bounces = []models.Bounce{b}
			}
		default:
			err = ErrUnknownType
		}

	// Azure ACS through Event Grid.
	case "azure":
		switch hdr.Get("aeg-event-type") {
		// Event Grid webhook registration validation.
		case "SubscriptionValidation", "SubscriptionValidationEvent":
			resp, err = h.azure.ProcessSubscription(body)
		case "", "Notification":
			bounces, err = h.azure.ProcessBounce(c.Request(), body)
		default:
			err = ErrUnknownType
		}

	case "sendgrid":
		bounces, err = h.sendgrid.ProcessBounce(hdr.Get("X-Twilio-Email-Event-Webhook-Signature"),
			hdr.Get("X-Twilio-Email-Event-Webhook-Timestamp"), body)

	case "postmark":
		bounces, err = h.postmark.ProcessBounce(body, c)

	case "forwardemail":
		bounces, err = h.forwardemail.ProcessBounce(hdr.Get("X-Webhook-Signature"), body)

	case "lettermint":
		bounces, err = h.lettermint.ProcessBounce(hdr.Get("X-Lettermint-Signature"), body)

	case "resend":
		bounces, err = h.resend.ProcessBounce(hdr.Get("svix-id"), hdr.Get("svix-timestamp"), hdr.Get("svix-signature"), body)

	case "mailgun":
		bounces, err = h.mailgun.ProcessBounce(body)

	case "mailjet":
		bounces, unsubs, err = h.mailjet.ProcessBounce(body, c)

	case "mailtrap":
		bounces, unsubs, err = h.mailtrap.ProcessBounce(hdr.Get("Mailtrap-Signature"), body)
	}
	if err != nil {
		return nil, nil, nil, err
	}

	for i := range bounces {
		bounces[i].Channel = h.Channel
	}
	return bounces, unsubs, resp, nil
}
