package core

import (
	"bytes"
	"database/sql"
	"encoding/json"
	"errors"
	"net/http"

	"github.com/jmoiron/sqlx"
	"github.com/jmoiron/sqlx/types"
	"github.com/knadh/listmonk/internal/utils"
	"github.com/knadh/listmonk/models"
	"github.com/labstack/echo/v5"
	"github.com/lib/pq"
)

// GetSettings returns settings from the DB.
func (c *Core) GetSettings() (models.Settings, error) {
	var (
		b   types.JSONText
		out models.Settings
	)

	if err := c.q.GetSettings.Get(&b); err != nil {
		return out, echo.NewHTTPError(http.StatusInternalServerError,
			c.i18n.Ts("globals.messages.errorFetching",
				"name", "{globals.terms.settings}", "error", pqErrMsg(err)))
	}

	// Unmarshal the settings and filter out sensitive fields.
	if err := json.Unmarshal([]byte(b), &out); err != nil {
		return out, echo.NewHTTPError(http.StatusInternalServerError,
			c.i18n.Ts("settings.errorEncoding", "error", err.Error()))
	}

	return out, nil
}

// UpdateSettings updates settings.
// Rename is a sending group or channel's change of name, which campaigns not
// finished follow.
type Rename struct {
	Old string `json:"old"`
	New string `json:"new"`
}

// UpdateSettings saves the settings, and records the renames of sending groups
// and channels, in one transaction. Campaigns follow the renames at the next
// start (ApplySendingRenames), when the running app knows the new names.
func (c *Core) UpdateSettings(s models.Settings, renames ...Rename) error {
	// Persist empty collections as arrays, not JSON null.
	s.AppFromEmail = utils.NilToSlice(s.AppFromEmail)
	s.AppNotifyEmails = utils.NilToSlice(s.AppNotifyEmails)
	s.PrivacyExportable = utils.NilToSlice(s.PrivacyExportable)
	s.DomainBlocklist = utils.NilToSlice(s.DomainBlocklist)
	s.DomainAllowlist = utils.NilToSlice(s.DomainAllowlist)
	s.SecurityTrustedURLs = utils.NilToSlice(s.SecurityTrustedURLs)
	s.UploadExtensions = utils.NilToSlice(s.UploadExtensions)
	s.SMTP = utils.NilToSlice(s.SMTP)
	s.Messengers = utils.NilToSlice(s.Messengers)
	s.BounceBoxes = utils.NilToSlice(s.BounceBoxes)
	s.SendingGroups = utils.NilToSlice(s.SendingGroups)

	// Marshal settings.
	b, err := json.Marshal(s)
	if err != nil {
		return echo.NewHTTPError(http.StatusInternalServerError,
			c.i18n.Ts("settings.errorEncoding", "error", err.Error()))
	}

	// Update the settings in the DB.
	return c.updateSettings(c.q.UpdateSettings, renames, b)
}

// updateSettings runs a settings update with its arguments and records the
// renames of sending groups and channels, in one transaction.
func (c *Core) updateSettings(stmt *sqlx.Stmt, renames []Rename, args ...any) error {
	fail := func(err error) error {
		return echo.NewHTTPError(http.StatusInternalServerError,
			c.i18n.Ts("globals.messages.errorUpdating", "name", "{globals.terms.settings}", "error", pqErrMsg(err)))
	}

	tx, err := c.db.Beginx()
	if err != nil {
		return fail(err)
	}
	defer tx.Rollback()

	if _, err := tx.Stmtx(stmt).Exec(args...); err != nil {
		return fail(err)
	}
	if len(renames) > 0 {
		b, err := json.Marshal(renames)
		if err != nil {
			return fail(err)
		}
		if _, err := tx.Stmtx(c.q.AddSendingRenames).Exec(b); err != nil {
			return fail(err)
		}
	}
	if err := tx.Commit(); err != nil {
		return fail(err)
	}
	return nil
}

// GetSendingRenames returns the renames of sending groups and channels that
// campaigns follow at the next start, one list for each save.
func (c *Core) GetSendingRenames() ([][]Rename, error) {
	var b []byte
	if err := c.q.GetSendingRenames.Get(&b); err != nil {
		return nil, echo.NewHTTPError(http.StatusInternalServerError,
			c.i18n.Ts("globals.messages.errorFetching", "name", "{globals.terms.settings}", "error", pqErrMsg(err)))
	}
	var out [][]Rename
	if err := json.Unmarshal(b, &out); err != nil {
		return nil, echo.NewHTTPError(http.StatusInternalServerError, err.Error())
	}
	return out, nil
}

// UnfinishedCampaign is a campaign not finished or cancelled, and the sending
// group or channel it goes through.
type UnfinishedCampaign struct {
	Name      string `db:"name"`
	Messenger string `db:"messenger"`
}

// GetUnfinishedCampaigns returns the campaigns not finished or cancelled.
func (c *Core) GetUnfinishedCampaigns() ([]UnfinishedCampaign, error) {
	var out []UnfinishedCampaign
	if err := c.q.GetUnfinishedMsgrs.Select(&out); err != nil {
		return nil, echo.NewHTTPError(http.StatusInternalServerError,
			c.i18n.Ts("globals.messages.errorFetching", "name", "{globals.terms.campaigns}", "error", pqErrMsg(err)))
	}
	return out, nil
}

// ApplySendingRenames renames the sending groups and channels of the campaigns
// not finished, as recorded by the saves since the last start, and forgets them.
// It runs at startup, before campaigns are processed.
func ApplySendingRenames(db *sqlx.DB) error {
	tx, err := db.Beginx()
	if err != nil {
		return err
	}
	defer tx.Rollback()

	var b []byte
	if err := tx.Get(&b, `SELECT value FROM settings WHERE key = 'sending.renames' FOR UPDATE`); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil
		}
		return err
	}
	var saves [][]Rename
	if err := json.Unmarshal(b, &saves); err != nil {
		return err
	}

	// Each save's renames at once, so that swapped names stay swapped.
	for _, renames := range saves {
		olds, news := make([]string, len(renames)), make([]string, len(renames))
		for i, r := range renames {
			olds[i], news[i] = r.Old, r.New
		}
		if _, err := tx.Exec(`
			UPDATE campaigns AS c SET messenger = r.new
			FROM UNNEST($1::TEXT[], $2::TEXT[]) AS r(old, new)
			WHERE c.messenger = r.old AND c.status NOT IN ('finished', 'cancelled')`,
			pq.Array(olds), pq.Array(news)); err != nil {
			return err
		}
	}
	if _, err := tx.Exec(`DELETE FROM settings WHERE key = 'sending.renames'`); err != nil {
		return err
	}
	return tx.Commit()
}

// FollowRenames returns the name a campaign's sending group or channel has after
// the recorded renames.
func FollowRenames(name string, saves [][]Rename) string {
	for _, renames := range saves {
		for _, r := range renames {
			if r.Old == name {
				name = r.New
				break
			}
		}
	}
	return name
}

// UpdateSettingsByKey updates a single setting by key.
func (c *Core) UpdateSettingsByKey(key string, value json.RawMessage, renames ...Rename) error {
	switch key {
	case "app.from_email",
		"app.notify_emails",
		"privacy.exportable",
		"privacy.domain_blocklist",
		"privacy.domain_allowlist",
		"security.trusted_urls",
		"upload.extensions",
		"smtp",
		"messengers",
		"bounce.mailboxes",
		"sending.groups":
		if bytes.Equal(bytes.TrimSpace(value), []byte("null")) {
			value = json.RawMessage("[]")
		}
	}

	if err := c.updateSettings(c.q.UpdateSettingsByKey, renames, key, value); err != nil {
		return err
	}

	return nil
}
