package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"maps"
	"math"
	"net/http"
	"net/mail"
	"regexp"
	"runtime"
	"slices"
	"strings"
	"syscall"
	"time"
	"unicode/utf8"

	"github.com/gofrs/uuid/v5"
	"github.com/jmoiron/sqlx/types"
	koanfjson "github.com/knadh/koanf/parsers/json"
	"github.com/knadh/koanf/providers/rawbytes"
	"github.com/knadh/koanf/v2"
	"github.com/knadh/listmonk/internal/auth"
	"github.com/knadh/listmonk/internal/core"
	"github.com/knadh/listmonk/internal/messenger/email"
	"github.com/knadh/listmonk/internal/messenger/route"
	"github.com/knadh/listmonk/internal/notifs"
	"github.com/knadh/listmonk/internal/sendlimit"
	"github.com/knadh/listmonk/models"
	"github.com/labstack/echo/v5"
)

const pwdMask = "•"

type aboutHost struct {
	OS       string `json:"os"`
	Machine  string `json:"arch"`
	Hostname string `json:"hostname"`
}

type aboutSystem struct {
	NumCPU  int    `json:"num_cpu"`
	AllocMB uint64 `json:"memory_alloc_mb"`
	OSMB    uint64 `json:"memory_from_os_mb"`
}

type about struct {
	Version   string         `json:"version"`
	Build     string         `json:"build"`
	GoVersion string         `json:"go_version"`
	GoArch    string         `json:"go_arch"`
	Database  types.JSONText `json:"database"`
	System    aboutSystem    `json:"system"`
	Host      aboutHost      `json:"host"`
}

var (
	reAlphaNum = regexp.MustCompile(`[^a-z0-9\-]`)
)

// sendingNames returns the names of the SMTP servers, messengers and sending
// groups, by UUID.
func sendingNames(s models.Settings) map[string]string {
	out := map[string]string{}
	for _, v := range s.SMTP {
		out[v.UUID] = v.Name
	}
	for _, v := range s.Messengers {
		out[v.UUID] = v.Name
	}
	for _, v := range s.SendingGroups {
		out[v.UUID] = v.Name
	}
	return out
}

// sendingRenames returns the sending groups and channels renamed from the
// current settings to the new ones, which the campaigns not finished follow at
// the next start. It refuses to delete one that such campaigns go through, and
// to give one a name that another still has in the running app: until it
// restarts, campaigns would go through the other.
func (a *App) sendingRenames(cur, set models.Settings) ([]core.Rename, error) {
	var (
		olds    = sendingNames(cur)
		news    = sendingNames(set)
		renames []core.Rename
		removed = map[string]bool{}
	)
	for id, old := range olds {
		if old == "" {
			continue
		}
		n, ok := news[id]
		if !ok {
			removed[old] = true
			continue
		}
		if n == old {
			continue
		}
		if a.sending != nil {
			if running, ok := a.sending.uuids[n]; ok && running != id {
				return nil, echo.NewHTTPError(http.StatusBadRequest,
					a.i18n.Ts("settings.sending.nameInUse", "name", n))
			}
		}
		renames = append(renames, core.Rename{Old: old, New: n})
	}
	if len(removed) == 0 {
		return renames, nil
	}

	// Campaigns still have the names they had at the last start.
	saves, err := a.core.GetSendingRenames()
	if err != nil {
		return nil, err
	}
	camps, err := a.core.GetUnfinishedCampaigns()
	if err != nil {
		return nil, err
	}
	var inUse []string
	for _, c := range camps {
		if removed[core.FollowRenames(c.Messenger, saves)] && len(inUse) < 10 {
			inUse = append(inUse, c.Name)
		}
	}
	if len(inUse) > 0 {
		return nil, echo.NewHTTPError(http.StatusBadRequest,
			a.i18n.Ts("settings.sending.inUse", "campaigns", strings.Join(inUse, ", ")))
	}
	return renames, nil
}

// sanitizeName returns a sending group or channel's name as it is chosen by:
// lowercase letters, digits and dashes, with dashes for spaces.
func sanitizeName(s string) string {
	s = strings.Join(strings.Fields(strings.ToLower(s)), "-")
	return reAlphaNum.ReplaceAllString(s, "")
}

// sanitizeUUID returns a UUID as given, if it is a valid one, or a new one.
func sanitizeUUID(s string) string {
	if u, err := uuid.FromString(s); err == nil && u != uuid.Nil {
		return u.String()
	}
	return uuid.Must(uuid.NewV4()).String()
}

// normalizeFromAddresses lowercases and trims a channel's From addresses and
// domains, dropping empty ones.
func normalizeFromAddresses(in []string) []string {
	out := make([]string, 0, len(in))
	for _, addr := range in {
		if k := route.NormalizeAddr(addr); k != "" {
			out = append(out, k)
		}
	}
	return out
}

// GetSettings returns settings from the DB.
func (a *App) GetSettings(c *echo.Context) error {
	s, err := a.core.GetSettings()
	if err != nil {
		return err
	}

	maskSettings(&s)

	return c.JSON(http.StatusOK, okResp{s})
}

// maskSettings replaces sensitive values (passwords, secrets, keys) in the
// settings with masked placeholders of the same length.
func maskSettings(s *models.Settings) {
	for i := range s.SMTP {
		s.SMTP[i].Password = strings.Repeat(pwdMask, utf8.RuneCountInString(s.SMTP[i].Password))
	}
	for i := range s.BounceBoxes {
		s.BounceBoxes[i].Password = strings.Repeat(pwdMask, utf8.RuneCountInString(s.BounceBoxes[i].Password))
	}
	for i := range s.Messengers {
		s.Messengers[i].Password = strings.Repeat(pwdMask, utf8.RuneCountInString(s.Messengers[i].Password))
	}

	s.UploadS3.AwsSecretAccessKey = strings.Repeat(pwdMask, utf8.RuneCountInString(s.UploadS3.AwsSecretAccessKey))
	s.BounceSendgrid.Key = strings.Repeat(pwdMask, utf8.RuneCountInString(s.BounceSendgrid.Key))
	s.BounceAzure.SharedSecret = strings.Repeat(pwdMask, utf8.RuneCountInString(s.BounceAzure.SharedSecret))
	s.BouncePostmark.Password = strings.Repeat(pwdMask, utf8.RuneCountInString(s.BouncePostmark.Password))
	s.BounceForwardEmail.Key = strings.Repeat(pwdMask, utf8.RuneCountInString(s.BounceForwardEmail.Key))
	s.BounceLettermint.Key = strings.Repeat(pwdMask, utf8.RuneCountInString(s.BounceLettermint.Key))
	s.BounceResend.Key = strings.Repeat(pwdMask, utf8.RuneCountInString(s.BounceResend.Key))
	s.SecurityCaptcha.HCaptcha.Secret = strings.Repeat(pwdMask, utf8.RuneCountInString(s.SecurityCaptcha.HCaptcha.Secret))
	s.SecurityCaptcha.Cap.Secret = strings.Repeat(pwdMask, utf8.RuneCountInString(s.SecurityCaptcha.Cap.Secret))
	s.OIDC.ClientSecret = strings.Repeat(pwdMask, utf8.RuneCountInString(s.OIDC.ClientSecret))
}

// roleOption is a minimal role representation for the settings OIDC role dropdowns.
type roleOption struct {
	ID   int    `json:"id"`
	Name string `json:"name"`
}

// settingsView is the admin page view for the settings form.
type settingsView struct {
	adminView

	Settings  models.Settings
	UserRoles []roleOption
	ListRoles []roleOption
	Version   string
}

// ViewSettings renders the HTML view for the settings form.
func (a *App) ViewSettings(c *echo.Context) error {
	s, err := a.core.GetSettings()
	if err != nil {
		return err
	}
	maskSettings(&s)

	// Roles for the OIDC default-role dropdowns (security tab).
	var userRoles, listRoles []roleOption
	if can(auth.GetUser(c), auth.PermRolesGet) {
		ur, err := a.core.GetRoles("", "", "")
		if err != nil {
			return err
		}
		for _, r := range ur {
			userRoles = append(userRoles, roleOption{ID: r.ID, Name: r.Name.String})
		}

		lr, err := a.core.GetListRoles("", "", "")
		if err != nil {
			return err
		}
		for _, r := range lr {
			listRoles = append(listRoles, roleOption{ID: r.ID, Name: r.Name.String})
		}
	}

	data := settingsView{
		adminView: newAdminView(c, a.i18n.T("globals.terms.settings"), "", "settings.all"),
		Settings:  s,
		UserRoles: userRoles,
		ListRoles: listRoles,
		Version:   versionString,
	}

	return c.Render(http.StatusOK, "admin-settings", data)
}

// UpdateSettings returns settings from the DB.
func (a *App) UpdateSettings(c *echo.Context) error {
	// Unmarshal and marshal the fields once to sanitize the settings blob.
	var set models.Settings
	if err := c.Bind(&set); err != nil {
		return err
	}

	// Get the existing settings.
	cur, err := a.core.GetSettings()
	if err != nil {
		return err
	}

	if err := a.prepareSettings(&set, cur); err != nil {
		return err
	}
	if err := a.validateSettings(set); err != nil {
		return err
	}
	renames, err := a.sendingRenames(cur, set)
	if err != nil {
		return err
	}

	// Update the settings in the DB.
	if err := a.core.UpdateSettings(set, renames...); err != nil {
		return err
	}

	return a.handleSettingsRestart(c)
}

// prepareSettings preserves omitted secrets before validating the effective configuration.
func (a *App) prepareSettings(set *models.Settings, cur models.Settings) error {
	addr, err := sanitizeFromAddresses(set.AppFromEmail)
	if err != nil {
		return echo.NewHTTPError(http.StatusBadRequest, "app.from_email: "+err.Error())
	}
	set.AppFromEmail = addr

	// Preserve the OIDC role mapping when older clients do not send the field.
	// An explicit empty array still clears the mapping.
	if set.OIDC.Roles == nil {
		set.OIDC.Roles = cur.OIDC.Roles
	}

	// SMTP servers, messengers and sending groups are all chosen by their names
	// and UUIDs, so both are unique among them all.
	var (
		names = map[string]bool{}
		uuids = map[string]bool{}
	)
	claim := func(name, id string) error {
		if name == "" {
			return echo.NewHTTPError(http.StatusBadRequest, a.i18n.T("settings.invalidMessengerName"))
		}
		if names[name] {
			return echo.NewHTTPError(http.StatusBadRequest, a.i18n.Ts("settings.duplicateMessengerName", "name", name))
		}
		if uuids[id] {
			return echo.NewHTTPError(http.StatusBadRequest, a.i18n.Ts("globals.messages.invalidFields", "name", "uuid"))
		}
		names[name], uuids[id] = true, true
		return nil
	}

	for i, s := range set.SMTP {
		// Assign a UUID. The frontend only sends a password when the user explicitly
		// changes the password. In other cases, the existing password in the DB
		// is copied while updating the settings and the UUID is used to match
		// the incoming array of SMTP blocks with the array in the DB. The frontend
		// makes one for a new server, so that a group can have it before it is saved.
		set.SMTP[i].UUID = sanitizeUUID(s.UUID)
		set.SMTP[i].Name = sanitizeName(s.Name)
		if err := claim(set.SMTP[i].Name, set.SMTP[i].UUID); err != nil {
			return err
		}

		// Ensure the HOST is trimmed of any whitespace.
		// This is a common mistake when copy-pasting SMTP settings.
		set.SMTP[i].Host = strings.TrimSpace(s.Host)

		// If there's no password coming in from the frontend, copy the existing
		// password by matching the UUID.
		if s.Password == "" {
			for _, c := range cur.SMTP {
				if set.SMTP[i].UUID == c.UUID {
					set.SMTP[i].Password = c.Password
				}
			}
		}

		// Values of `from_addresses` are either an e-mail address or an FQDN.
		// Duplicates across channels are allowed (they take turns).
		set.SMTP[i].FromAddresses = normalizeFromAddresses(s.FromAddresses)
	}

	// Always remove the trailing slash from the app root URL.
	set.AppRootURL = strings.TrimRight(set.AppRootURL, "/")

	// Bounce boxes.
	for i, s := range set.BounceBoxes {
		// Assign a UUID. The frontend only sends a password when the user explicitly
		// changes the password. In other cases, the existing password in the DB
		// is copied while updating the settings and the UUID is used to match
		// the incoming array of blocks with the array in the DB.
		if s.UUID == "" {
			set.BounceBoxes[i].UUID = uuid.Must(uuid.NewV4()).String()
		}

		// Ensure the HOST is trimmed of any whitespace.
		// This is a common mistake when copy-pasting SMTP settings.
		set.BounceBoxes[i].Host = strings.TrimSpace(s.Host)

		// If there's no password coming in from the frontend, copy the existing
		// password by matching the UUID.
		if s.Password == "" {
			for _, c := range cur.BounceBoxes {
				if s.UUID == c.UUID {
					set.BounceBoxes[i].Password = c.Password
				}
			}
		}
	}

	for i, m := range set.Messengers {
		// UUID to keep track of password changes similar to the SMTP logic above.
		set.Messengers[i].UUID = sanitizeUUID(m.UUID)
		set.Messengers[i].Name = sanitizeName(m.Name)
		if err := claim(set.Messengers[i].Name, set.Messengers[i].UUID); err != nil {
			return err
		}

		if m.Password == "" {
			for _, c := range cur.Messengers {
				if set.Messengers[i].UUID == c.UUID {
					set.Messengers[i].Password = c.Password
				}
			}
		}
		set.Messengers[i].FromAddresses = normalizeFromAddresses(m.FromAddresses)
	}

	// Sending groups, of the channels above, each listed once.
	channels := maps.Clone(uuids)
	for i, g := range set.SendingGroups {
		set.SendingGroups[i].UUID = sanitizeUUID(g.UUID)
		set.SendingGroups[i].Name = sanitizeName(g.Name)
		if err := claim(set.SendingGroups[i].Name, set.SendingGroups[i].UUID); err != nil {
			return err
		}

		members := make([]string, 0, len(g.Members))
		for _, id := range g.Members {
			if !channels[id] {
				return echo.NewHTTPError(http.StatusBadRequest,
					a.i18n.Ts("settings.sending.unknownMember", "name", set.SendingGroups[i].Name))
			}
			if !slices.Contains(members, id) {
				members = append(members, id)
			}
		}
		set.SendingGroups[i].Members = members
	}

	// S3 password?
	if set.UploadS3.AwsSecretAccessKey == "" {
		set.UploadS3.AwsSecretAccessKey = cur.UploadS3.AwsSecretAccessKey
	}
	if set.BounceSendgrid.Key == "" {
		set.BounceSendgrid.Key = cur.BounceSendgrid.Key
	}
	if set.BounceAzure.SharedSecret == "" {
		set.BounceAzure.SharedSecret = cur.BounceAzure.SharedSecret
	}
	if set.BouncePostmark.Password == "" {
		set.BouncePostmark.Password = cur.BouncePostmark.Password
	}
	if set.BounceForwardEmail.Key == "" {
		set.BounceForwardEmail.Key = cur.BounceForwardEmail.Key
	}
	if set.BounceLettermint.Key == "" {
		set.BounceLettermint.Key = cur.BounceLettermint.Key
	}
	if set.BounceResend.Key == "" {
		set.BounceResend.Key = cur.BounceResend.Key
	}
	if set.SecurityCaptcha.HCaptcha.Secret == "" {
		set.SecurityCaptcha.HCaptcha.Secret = cur.SecurityCaptcha.HCaptcha.Secret
	}
	if set.SecurityCaptcha.Cap.Secret == "" {
		set.SecurityCaptcha.Cap.Secret = cur.SecurityCaptcha.Cap.Secret
	}
	if set.OIDC.ClientSecret == "" {
		set.OIDC.ClientSecret = cur.OIDC.ClientSecret
	}

	for n, v := range set.UploadExtensions {
		set.UploadExtensions[n] = strings.ToLower(strings.TrimPrefix(strings.TrimSpace(v), "."))
	}

	// Domain blocklist / allowlist.
	doms := make([]string, 0, len(set.DomainBlocklist))
	for _, d := range set.DomainBlocklist {
		if d = strings.TrimSpace(strings.ToLower(d)); d != "" {
			doms = append(doms, d)
		}
	}
	set.DomainBlocklist = doms

	doms = make([]string, 0, len(set.DomainAllowlist))
	for _, d := range set.DomainAllowlist {
		if d = strings.TrimSpace(strings.ToLower(d)); d != "" {
			doms = append(doms, d)
		}
	}
	set.DomainAllowlist = doms

	urls := make([]string, 0, len(set.SecurityTrustedURLs))
	for _, u := range set.SecurityTrustedURLs {
		if u = strings.TrimSpace(u); u != "" {
			urls = append(urls, u)
		}
	}
	set.SecurityTrustedURLs = urls

	return nil
}

// UpdateSettingsByKey updates a single setting key-value in the DB.
func (a *App) UpdateSettingsByKey(c *echo.Context) error {
	key := c.Param("key")
	if key == "" {
		return echo.NewHTTPError(http.StatusBadRequest, a.i18n.T("globals.messages.invalidData"))
	}

	// internal.secret_key cannot be updated.
	if key == "internal.secret_key" {
		return echo.NewHTTPError(http.StatusForbidden, "`internal.secret_key` cannot be updated")
	}

	// Read the raw JSON body as the value.
	var b json.RawMessage
	if err := c.Bind(&b); err != nil {
		return err
	}

	cur, err := a.core.GetSettings()
	if err != nil {
		return err
	}

	set, err := settingsWithKey(cur, key, b)
	if err != nil {
		return echo.NewHTTPError(http.StatusBadRequest, err.Error())
	}

	// Single-key writes replace the value, including empty secrets. Using the
	// candidate as the source retains that contract during shared preparation.
	if err := a.prepareSettings(&set, set); err != nil {
		return err
	}
	if err := a.validateSettings(set); err != nil {
		return err
	}
	renames, err := a.sendingRenames(cur, set)
	if err != nil {
		return err
	}

	values, err := settingsVals(set)
	if err != nil {
		return err
	}
	if err := a.core.UpdateSettingsByKey(key, values[key], renames...); err != nil {
		return err
	}

	return a.handleSettingsRestart(c)
}

// validateUploadMaxFileSize ensures the KB limit can be converted to bytes safely.
func validateUploadMaxFileSize(size int64) error {
	if size < 1 || size > math.MaxInt64/1024 {
		return echo.NewHTTPError(http.StatusBadRequest, "upload.max_file_size must be a positive integer in KB within the supported byte range")
	}
	return nil
}

// validateOIDCSettings validates default roles and claim mapping.
func (a *App) validateOIDCSettings(set models.Settings) error {
	userRoles, err := a.core.GetRoles("", "", "")
	if err != nil {
		return err
	}

	listRoles, err := a.core.GetListRoles("", "", "")
	if err != nil {
		return err
	}

	if err := validateOIDCSettings(set, userRoles, listRoles); err != nil {
		return echo.NewHTTPError(http.StatusBadRequest, err.Error())
	}

	return nil
}

// handleSettingsRestart checks for running campaigns and either triggers an
// immediate app restart or marks the app as needing a restart.
func (a *App) handleSettingsRestart(c *echo.Context) error {
	// If there are any active campaigns, don't do an auto reload and
	// warn the user on the frontend.
	if a.manager.HasRunningCampaigns() {
		a.Lock()
		a.needsRestart = true
		a.Unlock()

		return c.JSON(http.StatusOK, okResp{struct {
			NeedsRestart bool `json:"needs_restart"`
		}{true}})
	}

	// No running campaigns. Reload the app.
	go func() {
		<-time.After(time.Millisecond * 500)
		a.chReload <- syscall.SIGHUP
	}()

	return c.JSON(http.StatusOK, okResp{true})
}

// logsView is the admin page view for the log viewer.
type logsView struct {
	adminView

	Lines []string
}

// ViewLogs renders the HTML view for the application log viewer.
func (a *App) ViewLogs(c *echo.Context) error {
	data := logsView{
		adminView: newAdminView(c, a.i18n.T("globals.terms.logs"), "", "settings.logs"),
		Lines:     a.bufLog.Lines(),
	}

	return c.Render(http.StatusOK, "admin-logs", data)
}

// GetLogs returns the log entries stored in the log buffer.
func (a *App) GetLogs(c *echo.Context) error {
	return c.JSON(http.StatusOK, okResp{a.bufLog.Lines()})
}

// TestSMTPSettings returns the log entries stored in the log buffer.
func (a *App) TestSMTPSettings(c *echo.Context) error {
	// Copy the raw JSON post body.
	reqBody, err := io.ReadAll(c.Request().Body)
	if err != nil {
		a.log.Printf("error reading SMTP test: %v", err)
		return echo.NewHTTPError(http.StatusBadRequest, a.i18n.Ts("globals.messages.internalError"))
	}

	// Load the JSON into koanf to parse SMTP settings properly including timestrings.
	ko := koanf.New(".")
	if err := ko.Load(rawbytes.Provider(reqBody), koanfjson.Parser()); err != nil {
		a.log.Printf("error unmarshalling SMTP test request: %v", err)
		return echo.NewHTTPError(http.StatusBadRequest, a.i18n.Ts("globals.messages.internalError"))
	}

	req := email.Server{}
	if err := ko.UnmarshalWithConf("", &req, koanf.UnmarshalConf{Tag: "json"}); err != nil {
		a.log.Printf("error scanning SMTP test request: %v", err)
		return echo.NewHTTPError(http.StatusBadRequest, a.i18n.Ts("globals.messages.internalError"))
	}

	to := ko.String("email")
	if to == "" {
		return echo.NewHTTPError(http.StatusBadRequest, a.i18n.Ts("globals.messages.missingFields", "name", "email"))
	}

	// Initialize a new SMTP pool. The test is not held to the server's sending limits.
	req.Limits = nil
	req.MaxConns = 1
	req.IdleTimeout = time.Second * 2
	req.PoolWaitTimeout = time.Second * 2
	msgr, err := email.New(req)
	if err != nil {
		return echo.NewHTTPError(http.StatusBadRequest,
			a.i18n.Ts("globals.messages.errorCreating", "name", "SMTP", "error", err.Error()))
	}
	defer msgr.Close()

	// Render the test email template body.
	var b bytes.Buffer
	if err := notifs.Tpls.ExecuteTemplate(&b, "smtp-test", nil); err != nil {
		a.log.Printf("error compiling notification template '%s': %v", "smtp-test", err)
		return err
	}

	m := models.Message{}
	m.From = a.cfg.FromEmail
	m.To = []string{to}
	m.Subject = a.i18n.T("globals.buttons.testConnection")
	m.Body = b.Bytes()
	if err := msgr.Push(m); err != nil {
		return echo.NewHTTPError(http.StatusInternalServerError, err.Error())
	}

	return c.JSON(http.StatusOK, okResp{a.bufLog.Lines()})
}

// GetSendingUsage returns how much of each of its sending limits every enabled
// channel (SMTP server or messenger) has used, by the channel's UUID.
func (a *App) GetSendingUsage(c *echo.Context) error {
	out := map[string][]sendlimit.WindowUsage{}
	for _, ch := range a.sending.channels {
		if u := a.sending.limits.Usage(ch.ID); len(u) > 0 {
			out[ch.ID] = u
		}
	}

	return c.JSON(http.StatusOK, okResp{out})
}

func (a *App) GetAboutInfo(c *echo.Context) error {
	var mem runtime.MemStats
	runtime.ReadMemStats(&mem)

	out := a.about
	out.System.AllocMB = mem.Alloc / 1024 / 1024
	out.System.OSMB = mem.Sys / 1024 / 1024

	return c.JSON(http.StatusOK, out)
}

func sanitizeFromAddresses(addresses []string) ([]string, error) {
	if len(addresses) > 250 {
		return nil, fmt.Errorf("max 250 `from` addresses are allowed")
	}

	out := make([]string, 0, len(addresses))
	seen := make(map[string]struct{}, len(addresses))
	for _, a := range addresses {
		a = strings.TrimSpace(a)
		if a == "" {
			continue
		}
		if utf8.RuneCountInString(a) > stdInputMaxLen {
			return nil, fmt.Errorf("`from` address cannot exceed %d characters", stdInputMaxLen)
		}

		// The first from email address must not contain template expressions as that's
		// used in non-campaign emails also.
		if models.HasTplExpr(a) {
			if len(out) == 0 {
				return nil, fmt.Errorf("default (first) `from` address cannot contain template expressions")
			}
		} else {
			if _, err := mail.ParseAddress(a); err != nil {
				return nil, fmt.Errorf("invalid from email address: %s", a)
			}
		}
		if _, ok := seen[a]; ok {
			continue
		}
		seen[a] = struct{}{}
		out = append(out, a)
	}

	if len(out) == 0 {
		return nil, fmt.Errorf("at least one `from` address is required")
	}

	return out, nil
}
