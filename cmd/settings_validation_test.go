package main

import (
	"encoding/json"
	"math"
	"os"
	"reflect"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/knadh/listmonk/internal/core"
	"github.com/knadh/listmonk/internal/i18n"
	"github.com/knadh/listmonk/models"
)

func defaultSettings(t *testing.T) models.Settings {
	t.Helper()

	b, err := os.ReadFile("../schema.sql")
	if err != nil {
		t.Fatal(err)
	}
	// Read the shipped defaults so a schema change also exercises validation.
	b = b[strings.Index(string(b), "INSERT INTO settings (key, value) VALUES"):]
	b = b[:strings.Index(string(b), ";")]
	values := make(map[string]json.RawMessage)
	for _, m := range regexp.MustCompile(`(?s)\('([^']+)',\s*'((?:[^']|'')*)'\)`).FindAllSubmatch(b, -1) {
		values[string(m[1])] = json.RawMessage(strings.ReplaceAll(string(m[2]), "''", "'"))
	}
	b, err = json.Marshal(values)
	if err != nil {
		t.Fatal(err)
	}
	var s models.Settings
	if err := json.Unmarshal(b, &s); err != nil {
		t.Fatal(err)
	}
	return s
}

func settingsTestApp(t *testing.T) *App {
	t.Helper()

	i, err := i18n.New([]byte(`{"_.code":"en", "_.name":"English"}`))
	if err != nil {
		t.Fatal(err)
	}
	return &App{i18n: i}
}

func TestSettingsDefaults(t *testing.T) {
	s := defaultSettings(t)
	if err := validateSettings(s); err != nil {
		t.Fatal(err)
	}
	if err := settingsTestApp(t).prepareSettings(&s, s); err != nil {
		t.Fatal(err)
	}
	if err := validateSettings(s); err != nil {
		t.Fatal(err)
	}
}

func TestSettingsValidation(t *testing.T) {
	f := func(change func(*models.Settings), field string) {
		t.Helper()

		s := defaultSettings(t)
		change(&s)
		err := validateSettings(s)
		if field == "" {
			if err != nil {
				t.Fatal(err)
			}
		} else if err == nil || !strings.HasPrefix(err.Error(), field+":") {
			t.Fatalf("expected %s error, got %v", field, err)
		}
	}

	f(func(s *models.Settings) { s.AppSiteName = " " }, "app.site_name")
	f(func(s *models.Settings) { s.AppRootURL = "https://example.com/news" }, "")
	f(func(s *models.Settings) { s.AppRootURL = "https://example.com/?x=1" }, "app.root_url")
	f(func(s *models.Settings) { s.AppLogoURL = "/logo.svg" }, "")
	f(func(s *models.Settings) { s.AppNotifyEmails = []string{"bad"} }, "app.notify_emails[0]")
	f(func(s *models.Settings) { s.AppFromEmail = nil }, "app.from_email")
	f(func(s *models.Settings) { s.AppLang = "../en" }, "app.lang")
	f(func(s *models.Settings) { s.AppBatchSize = 0 }, "app.batch_size")
	f(func(s *models.Settings) { s.AppBatchSize = 100001 }, "app.batch_size")
	f(func(s *models.Settings) { s.AppConcurrency = math.MaxInt }, "app.concurrency")
	f(func(s *models.Settings) { s.AppMaxSendErrors = -1 }, "app.max_send_errors")
	f(func(s *models.Settings) { s.AppMaxSendErrors = 0 }, "")
	f(func(s *models.Settings) { s.CacheSlowQueries = true; s.CacheSlowQueriesInterval = "bad" }, "app.cache_slow_queries_interval")
	f(func(s *models.Settings) { s.PrivacyExportable = []string{"password"} }, "privacy.exportable[0]")
	f(func(s *models.Settings) { s.DomainAllowlist = []string{"https://example.com"} }, "privacy.domain_allowlist[0]")
	f(func(s *models.Settings) { s.DomainBlocklist = []string{"example.com"} }, "")
	f(func(s *models.Settings) { s.SecuritySignedLinks.TTL = "0" }, "")
	f(func(s *models.Settings) { s.SecuritySignedLinks.TTL = "nonsense" }, "security.signed_links.ttl")
	f(func(s *models.Settings) { s.SecuritySessionDuration = "0" }, "security.session_duration")
	f(func(s *models.Settings) { s.SecurityTrustedURLs = []string{"*", "https://example.com"} }, "")
	f(func(s *models.Settings) {
		s.SecurityCaptcha.Altcha.Enabled = true
		s.SecurityCaptcha.Altcha.Complexity = 0
	}, "security.captcha.altcha.complexity")
	f(func(s *models.Settings) { s.SecurityCaptcha.HCaptcha.Enabled = true }, "security.captcha.hcaptcha.key")
	f(func(s *models.Settings) { s.OIDC.Enabled = true }, "security.oidc.provider_url")
	f(func(s *models.Settings) { s.UploadProvider = "unknown" }, "upload.provider")
	f(func(s *models.Settings) { s.UploadMaxFileSize = math.MaxInt64 }, "upload.max_file_size")
	f(func(s *models.Settings) { s.UploadExtensions = []string{"../png"} }, "upload.extensions[0]")
	f(func(s *models.Settings) { s.UploadFilesystem.UploadURI = "/" }, "upload.filesystem.upload_uri")
	f(func(s *models.Settings) { s.UploadS3.Bucket = "my-bucket"; s.UploadProvider = "s3" }, "")
	f(func(s *models.Settings) {
		s.UploadS3.Bucket = "my-bucket"
		s.UploadProvider = "s3"
		s.UploadS3.AwsAccessKeyID = "key"
	}, "upload.s3.aws_secret_access_key")
	f(func(s *models.Settings) {
		s.UploadProvider = "s3"
		s.UploadS3.Bucket = "test"
		s.UploadS3.Expiry = "169h"
	}, "upload.s3.expiry")
	f(func(s *models.Settings) { s.SMTP[0].Port = 65536 }, "smtp[0].port")
	f(func(s *models.Settings) { s.SMTP[0].Host = "smtp.example.com:25" }, "smtp[0].host")
	f(func(s *models.Settings) { s.SMTP[0].AuthProtocol = "invalid" }, "smtp[0].auth_protocol")
	f(func(s *models.Settings) { s.SMTP[0].TLSType = "starttls" }, "smtp[0].tls_type")
	f(func(s *models.Settings) { s.SMTP[0].MaxConns = 0 }, "smtp[0].max_conns")
	f(func(s *models.Settings) { s.SMTP[0].MaxMsgRetries = -1 }, "smtp[0].max_msg_retries")
	f(func(s *models.Settings) { s.SMTP[0].WaitTimeout = "oops" }, "smtp[0].wait_timeout")
	f(func(s *models.Settings) {
		s.SMTP[0].EmailHeaders = []map[string]string{{"X-Test": "ok\r\nBcc: other@example.com"}}
	}, "smtp[0].email_headers[0]")
	f(func(s *models.Settings) { s.SMTP[0].FromAddresses = []string{"https://example.com"} }, "smtp[0].from_addresses[0]")
	f(func(s *models.Settings) { s.SMTP[0].UUID = "bad" }, "smtp[0].uuid")
	f(func(s *models.Settings) {
		s.SMTP[0].UUID = "acbd1234-1111-4111-8111-111111111111"
		s.SMTP[1].UUID = strings.ToUpper(s.SMTP[0].UUID)
	}, "smtp[1].uuid")
	f(func(s *models.Settings) {
		s.SMTP[1].Host = ""
		s.SMTP[1].Port = 0
		s.SMTP[1].WaitTimeout = ""
		s.SMTP[1].IdleTimeout = ""
		s.SMTP[1].MaxConns = 0
	}, "")
	lim := func(count int, dur string) models.ChannelLimit {
		return models.ChannelLimit{Count: count, Duration: dur}
	}
	f(func(s *models.Settings) {
		s.SMTP[0].Priority = 2
		s.SMTP[0].Limits = []models.ChannelLimit{lim(10, "1s"), lim(100, "24h"), lim(3000, "30d")}
		s.SMTP[0].Reserve = 99
	}, "")
	f(func(s *models.Settings) { s.SMTP[0].Priority = -1 }, "smtp[0].priority")
	f(func(s *models.Settings) { s.SMTP[0].Limits = []models.ChannelLimit{lim(0, "24h")} }, "smtp[0].limits[0]")
	f(func(s *models.Settings) { s.SMTP[0].Limits = []models.ChannelLimit{lim(10, "1s"), lim(10, "1w")} }, "smtp[0].limits[1]")
	f(func(s *models.Settings) { s.SMTP[0].Limits = make([]models.ChannelLimit, 11) }, "smtp[0].limits")
	// The reserve must leave campaigns some of every limit of a minute or longer.
	f(func(s *models.Settings) {
		s.SMTP[0].Limits = []models.ChannelLimit{lim(5, "1s"), lim(100, "24h")}
		s.SMTP[0].Reserve = 100
	}, "smtp[0].reserve")
	f(func(s *models.Settings) {
		s.SMTP[0].Limits = []models.ChannelLimit{lim(5, "1s"), lim(100, "24h")}
		s.SMTP[0].Reserve = 5
	}, "")
	f(func(s *models.Settings) { s.SMTP[0].Reserve = -1 }, "smtp[0].reserve")
	f(func(s *models.Settings) { s.SMTP[0].Name = "" }, "smtp[0].name")
	f(func(s *models.Settings) { s.SendingGroups[0].Name = "" }, "sending.groups[0].name")
	f(func(s *models.Settings) {
		s.SendingGroups[0].Members = []string{"0b3c8a52-5e0d-4b47-9a59-2a8e3f8e1cff"}
	}, "sending.groups[0].members[0]")
	f(func(s *models.Settings) { s.SendingSystem = "" }, "sending.system")
	f(func(s *models.Settings) { s.SendingCampaigns = "0b3c8a52-5e0d-4b47-9a59-2a8e3f8e1cff" }, "sending.campaigns")
	// A single channel, of either kind, can be chosen in place of a group.
	f(func(s *models.Settings) { s.SMTP[1].Enabled = true; s.SendingTransactional = s.SMTP[1].UUID }, "")
	// Each choice must lead to an enabled channel.
	f(func(s *models.Settings) { s.SendingTransactional = s.SMTP[1].UUID }, "sending.transactional")
	f(func(s *models.Settings) { s.SMTP[0].Enabled = false }, "sending.system")
	f(func(s *models.Settings) {
		s.SendingGroups[0].Members = []string{s.SMTP[1].UUID}
	}, "sending.system")
	f(func(s *models.Settings) {
		s.SendingGroups[0].Members = nil
	}, "sending.system")
	// A group with one enabled member is enough.
	f(func(s *models.Settings) {
		s.SendingGroups[0].Members = []string{s.SMTP[1].UUID, s.SMTP[0].UUID}
	}, "")
	f(func(s *models.Settings) { v := s.BounceActions["hard"]; v.Count = 0; s.BounceActions["hard"] = v }, "bounce.actions.hard.count")
	f(func(s *models.Settings) { delete(s.BounceActions, "soft") }, "bounce.actions.soft")
	// A channel's bounce settings in use need what their provider and mailbox need.
	f(func(s *models.Settings) { s.SMTP[0].Bounces.Webhook.Provider = "sendgrid" }, "")
	f(func(s *models.Settings) {
		s.SMTP[0].Bounces.Enabled = true
		s.SMTP[0].Bounces.Webhook.Provider = "sendgrid"
	}, "smtp[0].bounces.webhook.key")
	f(func(s *models.Settings) {
		s.SMTP[0].Bounces.Enabled = true
		s.SMTP[0].Bounces.Webhook = models.ChannelWebhook{Provider: "mailgun", Key: "key"}
	}, "")
	f(func(s *models.Settings) { s.SMTP[0].Bounces.Webhook.Provider = "nope" }, "smtp[0].bounces.webhook.provider")
	f(func(s *models.Settings) {
		s.SMTP[0].Bounces.Webhook = models.ChannelWebhook{Provider: "resend", Key: "whsec_short"}
	}, "smtp[0].bounces.webhook.key")
	f(func(s *models.Settings) {
		s.SMTP[0].Bounces.Webhook = models.ChannelWebhook{Provider: "resend", Key: "dGVzdC1yZXNlbmQtc2lnbmluZy1zZWNyZXQ="}
	}, "")
	f(func(s *models.Settings) {
		s.SMTP[0].Bounces.Enabled = true
		s.SMTP[0].Bounces.Webhook.Provider = "postmark"
		s.SMTP[0].Bounces.Webhook.Username = "u"
	}, "smtp[0].bounces.webhook.password")
	f(func(s *models.Settings) {
		s.SMTP[0].Bounces.Enabled = true
		s.SMTP[0].Bounces.Webhook = models.ChannelWebhook{Provider: "mailjet", Password: "p"}
	}, "smtp[0].bounces.webhook.username")
	f(func(s *models.Settings) {
		s.SMTP[0].Bounces.Enabled = true
		s.SMTP[0].Bounces.Webhook = models.ChannelWebhook{Provider: "mailjet", Username: "u", Password: "p"}
	}, "")
	f(func(s *models.Settings) {
		s.SMTP[0].Bounces.Enabled = true
		s.SMTP[0].Bounces.Webhook.Provider = "mailtrap"
	}, "smtp[0].bounces.webhook.key")
	f(func(s *models.Settings) {
		s.SMTP[0].Bounces.Enabled = true
		s.SMTP[0].Bounces.Webhook.Provider = "ses"
	}, "smtp[0].bounces.webhook.topic_arns")
	f(func(s *models.Settings) { s.SMTP[0].Bounces.Webhook.TopicARNs = []string{"bad"} }, "smtp[0].bounces.webhook.topic_arns[0]")
	f(func(s *models.Settings) {
		s.SMTP[0].Bounces.Enabled = true
		s.SMTP[0].Bounces.Mailbox.Enabled = true
	}, "smtp[0].bounces.mailbox.type")
	f(func(s *models.Settings) {
		s.SMTP[0].Bounces.Enabled = true
		s.SMTP[0].Bounces.Mailbox = models.ChannelMailbox{Enabled: true, Type: "imap", Host: "imap.example.com", Port: 993,
			AuthProtocol: "userpass", Username: "u", Folder: "INBOX", ScanInterval: "15m", ReturnPath: "bounces@example.com"}
	}, "")
	f(func(s *models.Settings) {
		s.SMTP[0].Bounces.Mailbox = models.ChannelMailbox{Type: "pop", ScanInterval: "59s"}
	}, "smtp[0].bounces.mailbox.scan_interval")
	f(func(s *models.Settings) { s.SMTP[0].Bounces.Mailbox.ReturnPath = "not an address" }, "smtp[0].bounces.mailbox.return_path")
	f(func(s *models.Settings) { s.MaintenanceDB.Vacuum = true; s.MaintenanceDB.VacuumInterval = "bad" }, "maintenance.db.vacuum_cron_interval")
	f(func(s *models.Settings) { s.AdminCustomJS = "console.log('hello');\n" }, "")
}

func TestSettingsURLs(t *testing.T) {
	f := func(value string, relative, want bool) {
		t.Helper()
		if got := settingsURL(value, relative); got != want {
			t.Fatalf("settingsURL(%q, %v) = %v, want %v", value, relative, got, want)
		}
	}

	f("http://localhost:9000/news", false, true)
	f("https://[::1]:443/news", false, true)
	f("/uploads/logo.svg", true, true)
	f("/uploads/logo.svg", false, false)
	f("//evil.example.com", true, false)
	f("javascript:alert(1)", true, false)
	f("https://user:password@example.com", false, false)
	f("https://example.com:0", false, false)
	f("https://example.com:65536", false, false)
	f("https://example.com:", false, false)
	f("https://example.com/\r\n", false, false)
}

func TestSettingsDurations(t *testing.T) {
	f := func(value string, want time.Duration, valid bool) {
		t.Helper()
		got, err := settingsDuration(value)
		if (err == nil) != valid || valid && got != want {
			t.Fatalf("settingsDuration(%q) = %v, %v", value, got, err)
		}
	}

	f("7d", 7*24*time.Hour, true)
	f("120d", 120*24*time.Hour, true)
	f("1.5d2h", 38*time.Hour, true)
	f("0", 0, true)
	f("10ms", 10*time.Millisecond, true)
	f("", 0, false)
	f("garbage", 0, false)
	f("999999999999d", 0, false)
}

func TestSettingsPreparation(t *testing.T) {
	a := settingsTestApp(t)
	cur := defaultSettings(t)
	cur.SMTP[0].Password = "secret"
	cur.OIDC.ClientSecret = "oidc-secret"
	cur.OIDC.Roles = []models.OIDCRoleMapping{{Claim: "groups", Match: "staff"}}

	f := func(change func(*models.Settings), wantErr bool) models.Settings {
		t.Helper()
		s := defaultSettings(t)
		change(&s)
		if err := a.prepareSettings(&s, cur); (err != nil) != wantErr {
			t.Fatalf("prepareSettings: %v", err)
		}
		return s
	}

	s := f(func(s *models.Settings) {
		s.SMTP[0].UUID = cur.SMTP[0].UUID
		s.SMTP[0].Password = ""
		s.SMTP[0].Name = " Primary Server "
		s.SMTP[0].Host = " smtp.example.com "
		s.OIDC.Roles = nil
		s.UploadExtensions = []string{" .PNG "}
	}, false)
	if s.SMTP[0].Password != "secret" || s.OIDC.ClientSecret != "oidc-secret" || !reflect.DeepEqual(s.OIDC.Roles, cur.OIDC.Roles) {
		t.Fatal("omitted secrets or role mappings were lost")
	}
	if s.SMTP[0].Name != "primary-server" || s.SMTP[0].Host != "smtp.example.com" || s.UploadExtensions[0] != "png" {
		t.Fatal("settings were not normalized")
	}
	s = f(func(s *models.Settings) { s.OIDC.Roles = []models.OIDCRoleMapping{} }, false)
	if len(s.OIDC.Roles) != 0 {
		t.Fatal("explicit empty mapping was not retained")
	}
	f(func(s *models.Settings) { s.SMTP[0].Name = "a b"; s.SMTP[1].Name = "a-b" }, true)

	// Names and UUIDs are unique across SMTP servers, messengers and groups.
	f(func(s *models.Settings) { s.SMTP[0].Name = "Main" }, true)
	f(func(s *models.Settings) { s.SendingGroups[0].UUID = s.SMTP[1].UUID }, true)
	f(func(s *models.Settings) {
		json.Unmarshal([]byte(`[{"name":"Gmail"}]`), &s.Messengers)
	}, true)

	// A group's members are channels, each listed once.
	f(func(s *models.Settings) { s.SendingGroups[0].Members = []string{"nope"} }, true)
	s = f(func(s *models.Settings) {
		s.SendingGroups[0].Members = []string{s.SMTP[0].UUID, s.SMTP[1].UUID, s.SMTP[0].UUID}
	}, false)
	if len(s.SendingGroups[0].Members) != 2 {
		t.Fatalf("duplicate members were kept: %v", s.SendingGroups[0].Members)
	}

	// A new item without a valid UUID gets one.
	s = f(func(s *models.Settings) { s.SendingGroups[0].UUID = "" }, false)
	if s.SendingGroups[0].UUID == "" {
		t.Fatal("no UUID was assigned")
	}
}

func TestSendingRenames(t *testing.T) {
	a := settingsTestApp(t)
	cur := defaultSettings(t)
	set := defaultSettings(t)
	set.SMTP[0].Name = "primary"
	set.SendingGroups[0].Name = "newsletter"
	got, err := a.sendingRenames(cur, set)
	if err != nil {
		t.Fatal(err)
	}
	slices.SortFunc(got, func(a, b core.Rename) int { return strings.Compare(a.Old, b.Old) })
	want := []core.Rename{{Old: "main", New: "newsletter"}, {Old: "yoursite", New: "primary"}}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("got %v, want %v", got, want)
	}

	// A name the running app still gives another group or channel is refused
	// until it restarts; giving one back its running name is not.
	a.sending = &sending{uuids: map[string]string{"main": cur.SendingGroups[0].UUID, "yoursite": cur.SMTP[0].UUID}}
	set = defaultSettings(t)
	set.SMTP[1].Name = "main"
	set.SendingGroups[0].Name = "news"
	if _, err := a.sendingRenames(cur, set); err == nil {
		t.Fatal("a running name was given to another channel")
	}
	cur2 := defaultSettings(t)
	cur2.SendingGroups[0].Name = "news"
	if _, err := a.sendingRenames(cur2, defaultSettings(t)); err != nil {
		t.Fatal(err)
	}
}

func TestFollowRenames(t *testing.T) {
	saves := [][]core.Rename{
		{{Old: "main", New: "a"}, {Old: "b", New: "main"}},
		{{Old: "a", New: "c"}},
	}
	for in, want := range map[string]string{"main": "c", "b": "main", "a": "c", "x": "x"} {
		if got := core.FollowRenames(in, saves); got != want {
			t.Errorf("%s: got %s, want %s", in, got, want)
		}
	}
}

func TestSettingsSingleKey(t *testing.T) {
	cur := defaultSettings(t)
	f := func(key, value string, wantErr bool) models.Settings {
		t.Helper()
		s, err := settingsWithKey(cur, key, json.RawMessage(value))
		if err == nil {
			err = settingsTestApp(t).prepareSettings(&s, s)
		}
		if err == nil {
			err = validateSettings(s)
		}
		if (err != nil) != wantErr {
			t.Fatalf("%s = %s: %v", key, value, err)
		}
		return s
	}

	f("unknown", `1`, true)
	f("internal.secret_key", `"secret"`, true)
	f("app.message_rate", `10`, true)
	f("app.concurrency", `"10"`, true)
	f("app.concurrency", `null`, true)
	f("app.concurrency", `0`, true)
	f("upload.provider", `"s3"`, true)
	f("smtp", `null`, true)
	s := f("app.site_name", `"Updated"`, false)
	if s.AppSiteName != "Updated" || s.AppConcurrency != cur.AppConcurrency {
		t.Fatal("single-key overlay changed unrelated settings")
	}
	s = f("app.notify_emails", `null`, false)
	if s.AppNotifyEmails == nil || len(s.AppNotifyEmails) != 0 {
		t.Fatal("null was not converted to an empty array")
	}
	cur.OIDC.ClientSecret = "secret"
	s = f("security.oidc", `{"enabled":false}`, false)
	if s.OIDC.ClientSecret != "" {
		t.Fatal("single-key replacement unexpectedly preserved a secret")
	}
	s = f("upload.extensions", `[" .PNG "]`, false)
	values, err := settingsVals(s)
	if err != nil || string(values["upload.extensions"]) != `["png"]` {
		t.Fatalf("single-key write did not use normalized value: %s, %v", values["upload.extensions"], err)
	}
}

func TestSettingsIntegrations(t *testing.T) {
	f := func(key, value, field string) {
		t.Helper()
		s, err := settingsWithKey(defaultSettings(t), key, json.RawMessage(value))
		if err != nil {
			t.Fatal(err)
		}
		err = validateSettings(s)
		if field == "" {
			if err != nil {
				t.Fatal(err)
			}
		} else if err == nil || !strings.HasPrefix(err.Error(), field+":") {
			t.Fatalf("expected %s error, got %v", field, err)
		}
	}

	f("messengers", `[{"name":"sms", "enabled":true, "root_url":"https://example.com", "max_conns":10, "timeout":"5s"}]`, "")
	f("messengers", `[{"name":"sms", "enabled":false}]`, "")
	f("messengers", `[{"name":"sms", "enabled":true}]`, "messengers[0].root_url")
	f("messengers", `[{"name":"sms", "timeout":"bad"}]`, "messengers[0].timeout")
	f("messengers", `[{"name":"sms", "max_conns":-1}]`, "messengers[0].max_conns")
	f("messengers", `[{"name":"sms", "max_msg_retries":-1}]`, "messengers[0].max_msg_retries")
	// Messengers have sending limits as SMTP servers do.
	f("messengers", `[{"name":"sms", "priority":2, "limits":[{"count":100,"duration":"24h"}], "reserve":10}]`, "")
	f("messengers", `[{"name":"sms", "limits":[{"count":0,"duration":"24h"}]}]`, "messengers[0].limits[0]")
	f("messengers", `[{"name":"sms", "limits":[{"count":10,"duration":"24h"}], "reserve":10}]`, "messengers[0].reserve")
	f("messengers", `[{"name":"sms", "priority":-1}]`, "messengers[0].priority")
	f("security.oidc", `{"enabled":true,"provider_url":"https://example.com","redirect_url":"https://listmonk.example.com/auth/oidc","client_id":"client","client_secret":"secret"}`, "")
	f("security.oidc", `{"enabled":false,"provider_url":"not-a-url"}`, "security.oidc.provider_url")
	f("security.oidc", `{"roles":[{"claim":" ","match":"staff"}]}`, "security.oidc.roles[0].claim")
	f("messengers", `[{"name":"sms", "bounces":{"webhook":{"provider":"sendgrid","key":"bm90LWEta2V5"}}}]`, "messengers[0].bounces.webhook.key")
	f("messengers", `[{"name":"sms", "bounces":{"enabled":true,"webhook":{"provider":"azure","shared_secret":"secret"}}}]`, "")
	f("messengers", `[{"name":"sms", "bounces":{"webhook":{"shared_secret_header":"X Bad Header"}}}]`, "messengers[0].bounces.webhook.shared_secret_header")
	f("messengers", `[{"name":"sms", "bounces":{"enabled":true,"webhook":{"provider":"ses","topic_arns":["arn:aws:sns:ap-south-1:123456789012:bounces"]}}}]`, "")
	f("smtp", `[{"name":"x","enabled":false,"from_addresses":["Display <user@example.com>"]}]`, "smtp[0].from_addresses[0]")
}

func TestSettingsCompatibility(t *testing.T) {
	for _, rule := range []string{"example.com", "*.example.com", "例え.jp", "*.例え.jp"} {
		for _, key := range []string{"privacy.domain_allowlist", "privacy.domain_blocklist"} {
			t.Run(key+"/"+rule, func(t *testing.T) {
				b, _ := json.Marshal([]string{rule})
				s, err := settingsWithKey(defaultSettings(t), key, b)
				if err != nil {
					t.Fatal(err)
				}
				if err := validateSettings(s); err != nil {
					t.Fatal(err)
				}
			})
		}
	}
	for _, rule := range []string{"*", "*.*.example.com", "foo*.example.com", "https://example.com", "foo bar.com", "-example.com"} {
		if settingsDomainPattern(rule) {
			t.Errorf("accepted invalid domain rule %q", rule)
		}
	}
	for _, kind := range []string{"soft", "hard", "complaint"} {
		s := defaultSettings(t)
		v := s.BounceActions[kind]
		v.Action = "unsubscribe"
		s.BounceActions[kind] = v
		if err := validateSettings(s); err != nil {
			t.Fatal(err)
		}
	}
	for _, value := range []string{"0", "0s", "500ms"} {
		s := defaultSettings(t)
		s.SMTP[0].WaitTimeout = value
		s.UploadProvider = "s3"
		s.UploadS3.Bucket = "test"
		s.UploadS3.Expiry = value
		if err := validateSettings(s); err != nil {
			t.Fatal(err)
		}
	}
	for _, expiry := range []string{"", "-1s", "169h", "invalid"} {
		s := defaultSettings(t)
		s.UploadProvider = "s3"
		s.UploadS3.Bucket = "test"
		s.UploadS3.Expiry = expiry
		if err := validateSettings(s); err == nil {
			t.Errorf("accepted invalid active S3 expiry %q", expiry)
		}
	}
	for _, enabled := range []bool{false, true} {
		for _, key := range []string{"app.cache_slow_queries_interval", "maintenance.db", "upload.s3"} {
			s := defaultSettings(t)
			s.CacheSlowQueries = enabled
			s.MaintenanceDB.Vacuum = enabled
			if enabled {
				s.UploadProvider = "s3"
				s.UploadS3.Bucket = "test"
			}
			switch key {
			case "app.cache_slow_queries_interval":
				s.CacheSlowQueriesInterval = "invalid"
			case "maintenance.db":
				s.MaintenanceDB.VacuumInterval = "invalid"
			case "upload.s3":
				s.UploadS3.Expiry = "720h"
			}
			if err := validateSettings(s); (err != nil) != enabled {
				t.Errorf("%s enabled=%v: %v", key, enabled, err)
			}
		}
	}
	for _, value := range []string{
		`[{"name":"sms","enabled":true,"root_url":"http://localhost/send","timeout":"0","max_conns":0}]`,
		`[{"name":"sms","enabled":true,"root_url":"http://localhost/send","timeout":"-1s","max_conns":0}]`,
		`[{"name":"sms","enabled":true,"root_url":"http://localhost/send","timeout":"0","max_conns":-1}]`,
	} {
		s, err := settingsWithKey(defaultSettings(t), "messengers", json.RawMessage(value))
		if err != nil {
			t.Fatal(err)
		}
		if err := validateSettings(s); (err != nil) != strings.Contains(value, "-1") {
			t.Errorf("%s: %v", value, err)
		}
	}
}

func TestPrepareBouncesSecrets(t *testing.T) {
	cur := models.ChannelBounces{
		Webhook: models.ChannelWebhook{Provider: "resend", Key: "saved-key"},
		Mailbox: models.ChannelMailbox{Password: "saved-pass"},
	}

	// Unchanged secrets come back empty from the frontend and are kept.
	set := models.ChannelBounces{Webhook: models.ChannelWebhook{Provider: "resend"}}
	prepareBounces(&set, &cur)
	if set.Webhook.Key != "saved-key" || set.Mailbox.Password != "saved-pass" {
		t.Fatalf("secrets not kept: %+v", set)
	}

	// Another provider's secret is not kept: it would not be this provider's.
	set = models.ChannelBounces{Webhook: models.ChannelWebhook{Provider: "mailgun"}}
	prepareBounces(&set, &cur)
	if set.Webhook.Key != "" {
		t.Fatalf("kept the old provider's key: %q", set.Webhook.Key)
	}
	if set.Mailbox.Password != "saved-pass" {
		t.Fatal("mailbox password not kept")
	}
}
