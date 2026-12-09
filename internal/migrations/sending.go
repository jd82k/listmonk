package migrations

import (
	"encoding/json"
	"regexp"
	"strconv"
	"strings"

	"github.com/gofrs/uuid/v5"
	"github.com/jmoiron/sqlx"
)

var reSendingName = regexp.MustCompile(`[^a-z0-9\-]`)

// addSendingGroups gives every SMTP server and messenger a UUID and a name, and
// creates the sending group "main" of the SMTP servers that sent the default
// e-mail: system e-mails, transactional messages and new campaigns go through it,
// and so do the campaigns that went through the old "email" messenger. It does
// nothing once the sending groups exist.
func addSendingGroups(db *sqlx.DB) error {
	tx, err := db.Beginx()
	if err != nil {
		return err
	}
	defer tx.Rollback()

	var exists bool
	if err := tx.Get(&exists, `SELECT EXISTS(SELECT 1 FROM settings WHERE key = 'sending.groups')`); err != nil {
		return err
	}
	if exists {
		return nil
	}

	var smtp, msgrs []map[string]any
	if err := getSettingJSON(tx, "smtp", &smtp); err != nil {
		return err
	}
	if err := getSettingJSON(tx, "messengers", &msgrs); err != nil {
		return err
	}

	names := map[string]bool{}
	unique := func(name string) string {
		n := name
		for i := 2; names[n]; i++ {
			n = name + "-" + strconv.Itoa(i)
		}
		names[n] = true
		return n
	}
	sanitize := func(s string) string {
		s = strings.Join(strings.Fields(strings.ToLower(s)), "-")
		return reSendingName.ReplaceAllString(strings.ReplaceAll(s, ".", "-"), "")
	}
	// Campaigns choose channels by their names: keep those that have one, then
	// make up names for the others.
	for _, items := range [][]map[string]any{smtp, msgrs} {
		for _, item := range items {
			name, _ := item["name"].(string)
			if name = sanitize(name); name != "" {
				item["name"] = unique(name)
			} else {
				item["name"] = ""
			}
		}
	}
	fix := func(item map[string]any, fallback string) string {
		id, _ := item["uuid"].(string)
		if u, err := uuid.FromString(id); err != nil || u == uuid.Nil {
			id = uuid.Must(uuid.NewV4()).String()
		}
		item["uuid"] = id

		if item["name"] == "" {
			name := sanitize(fallback)
			if name == "" {
				name = "channel"
			}
			item["name"] = unique(name)
		}

		if _, ok := item["from_addresses"]; !ok {
			item["from_addresses"] = []string{}
		}
		return id
	}

	// The servers in the old default "email" messenger: the enabled ones not
	// excluded from it, or else every enabled one, or else all of them.
	var main, enabled, all []string
	for _, s := range smtp {
		host, _ := s["host"].(string)
		id := fix(s, host)
		on, _ := s["enabled"].(bool)
		excluded, _ := s["exclude_from_default"].(bool)
		if on && !excluded {
			main = append(main, id)
		}
		if on {
			enabled = append(enabled, id)
		}
		all = append(all, id)
		delete(s, "exclude_from_default")
		delete(s, "use_for")
	}
	if len(main) == 0 {
		main = enabled
	}
	if len(main) == 0 {
		main = all
	}
	for _, m := range msgrs {
		fix(m, "messenger")
	}

	group := map[string]any{
		"uuid":    uuid.Must(uuid.NewV4()).String(),
		"name":    unique("main"),
		"members": append([]string{}, main...),
	}
	target, _ := json.Marshal(group["uuid"])

	smtpJSON, _ := json.Marshal(nonNil(smtp))
	msgrsJSON, _ := json.Marshal(nonNil(msgrs))
	groupsJSON, _ := json.Marshal([]any{group})
	if _, err := tx.Exec(`
        UPDATE settings SET value = $1 WHERE key = 'smtp';
	`, smtpJSON); err != nil {
		return err
	}
	if _, err := tx.Exec(`UPDATE settings SET value = $1 WHERE key = 'messengers'`, msgrsJSON); err != nil {
		return err
	}
	if _, err := tx.Exec(`
        INSERT INTO settings (key, value) VALUES
            ('sending.groups', $1), ('sending.system', $2), ('sending.transactional', $2), ('sending.campaigns', $2)
        ON CONFLICT (key) DO UPDATE SET value = EXCLUDED.value
	`, groupsJSON, target); err != nil {
		return err
	}

	// Campaigns that went through the old default messenger go through the group.
	if _, err := tx.Exec(`UPDATE campaigns SET messenger = $1 WHERE messenger = 'email'`, group["name"]); err != nil {
		return err
	}

	return tx.Commit()
}

func getSettingJSON(tx *sqlx.Tx, key string, out any) error {
	var b []byte
	if err := tx.Get(&b, `SELECT COALESCE((SELECT value FROM settings WHERE key = $1), '[]'::JSONB)`, key); err != nil {
		return err
	}
	return json.Unmarshal(b, out)
}

func nonNil(v []map[string]any) []map[string]any {
	if v == nil {
		return []map[string]any{}
	}
	return v
}
