import Alpine from 'alpinejs';
import {
  api,
  config,
  i18n,
  urls,
} from '../main.js';
import * as u from '../utils.js';

// Quick-fill templates for known SMTP providers.
const smtpTemplates = {
  gmail: { host: 'smtp.gmail.com', port: 465, auth_protocol: 'login', tls_type: 'TLS' },
  gmailrelay: { host: 'smtp-relay.gmail.com', port: 465, auth_protocol: 'login', tls_type: 'TLS', hello_hostname: true },
  ses: { host: 'email-smtp.YOUR-REGION.amazonaws.com', port: 465, auth_protocol: 'login', tls_type: 'TLS' },
  azure: { host: 'smtp.azurecomm.net', port: 587, auth_protocol: 'login', tls_type: 'STARTTLS' },
  mailjet: { host: 'in-v3.mailjet.com', port: 465, auth_protocol: 'cram', tls_type: 'TLS' },
  mailgun: { host: 'smtp.mailgun.org', port: 465, auth_protocol: 'login', tls_type: 'TLS' },
  sendgrid: { host: 'smtp.sendgrid.net', port: 465, auth_protocol: 'login', tls_type: 'TLS' },
  forwardemail: { host: 'smtp.forwardemail.net', port: 465, auth_protocol: 'login', tls_type: 'TLS' },
  postmark: { host: 'smtp.postmarkapp.com', port: 587, auth_protocol: 'cram', tls_type: 'STARTTLS' },
  lettermint: { host: 'smtp.lettermint.co', port: 465, auth_protocol: 'login', tls_type: 'TLS' },
};

const OIDC_PROVIDERS = {
  google: 'https://accounts.google.com',
  microsoft: 'https://login.microsoftonline.com/{TENANT_HERE}/v2.0',
  apple: 'https://appleid.apple.com',
};

// newUUID returns a random UUID, so that a new SMTP server, messenger or sending
// group can be chosen before it is saved. crypto.randomUUID() needs HTTPS.
function newUUID() {
  if (window.crypto.randomUUID) {
    return window.crypto.randomUUID();
  }
  const b = window.crypto.getRandomValues(new Uint8Array(16));
  b[6] = (b[6] & 0x0f) | 0x40;
  b[8] = (b[8] & 0x3f) | 0x80;
  const h = Array.from(b, (x) => x.toString(16).padStart(2, '0')).join('');
  return `${h.slice(0, 8)}-${h.slice(8, 12)}-${h.slice(12, 16)}-${h.slice(16, 20)}-${h.slice(20)}`;
}

// normalizeSending readies a channel's sending settings for saving. Limit rows
// left empty are dropped; half-filled ones are refused by the server.
function normalizeSending(ch) {
  ch.limits = (ch.limits || [])
    .map((l) => ({ count: Number(l.count) || 0, duration: String(l.duration ?? '').trim() }))
    .filter((l) => l.count !== 0 || l.duration !== '');
  ch.priority = Number(ch.priority) || 0;
  ch.reserve = ch.limits.length ? (Number(ch.reserve) || 0) : 0;
}

// A channel's bounce settings with every field the form binds to. Topic ARNs
// are edited one per line.
function normalizeBounces(b) {
  const w = b?.webhook || {};
  const m = b?.mailbox || {};
  return {
    enabled: !!b?.enabled,
    webhook: {
      provider: w.provider || '',
      key: w.key || '',
      username: w.username || '',
      password: w.password || '',
      shared_secret: w.shared_secret || '',
      shared_secret_header: w.shared_secret_header || '',
      topic_arns: (w.topic_arns || []).join('\n'),
    },
    mailbox: {
      enabled: !!m.enabled,
      type: m.type || 'imap',
      host: m.host || '',
      port: m.port || (m.type === 'pop' ? 995 : 993),
      auth_protocol: m.auth_protocol || 'userpass',
      username: m.username || '',
      password: m.password || '',
      folder: m.folder || '',
      tls_enabled: m.tls_enabled ?? true,
      tls_skip_verify: !!m.tls_skip_verify,
      scan_interval: m.scan_interval || '15m',
      return_path: m.return_path || '',
    },
  };
}

// Prepares a channel's bounce settings for saving. Returns the name of a secret
// that holds part of a masked value, if any.
function prepareBounces(ch, name) {
  const b = ch.bounces;
  b.webhook.topic_arns = b.webhook.topic_arns.split('\n').map((v) => v.trim()).filter((v) => v !== '');
  let dummy = '';
  [[b.webhook, 'key'], [b.webhook, 'password'], [b.webhook, 'shared_secret'], [b.mailbox, 'password']].forEach(([obj, key]) => {
    if (isDummy(obj[key])) {
      obj[key] = '';
    } else if (hasDummy(obj[key])) {
      dummy = `${name} bounces`;
    }
  });
  return dummy;
}

function isDummy(pwd) {
  return !pwd || (pwd.match(/•/g) || []).length === pwd.length;
}

function hasDummy(pwd) {
  return pwd.includes('•');
}

// Persist the open/closed state of SMTP/messenger accordions.
const OPEN_KEY = 'settings.openBoxes';
function loadOpen() {
  try {
    return JSON.parse(localStorage.getItem(OPEN_KEY)) || {};
  } catch (e) {
    return {};
  }
}

function component(settings, userRoles, listRoles) {
  const openState = loadOpen();

  // Normalize the raw settings into a display-friendly form (mirrors the old getSettings()).
  const normalize = (data) => {
    const d = JSON.parse(JSON.stringify(data));
    d['security.oidc'].default_user_role_id ||= '';
    d['security.oidc'].default_list_role_id ||= '';
    d['security.oidc'].roles = (d['security.oidc'].roles || []).map((r) => ({
      ...r, user_role_id: r.user_role_id ?? '', list_role_id: r.list_role_id ?? '',
    }));

    // Serialize the email_headers map to a display string.
    for (let i = 0; i < d.smtp.length; i += 1) {
      d.smtp[i].strEmailHeaders = JSON.stringify(d.smtp[i].email_headers || [], null, 4);
      d.smtp[i].showHeaders = false;
      d.smtp[i].open = !!openState.smtp?.[i];

      d.smtp[i].uuid ||= newUUID();
      d.smtp[i].from_addresses ||= [];
      d.smtp[i].priority ??= 1;
      d.smtp[i].limits ||= [];
      d.smtp[i].reserve ??= 0;
      d.smtp[i].bounces = normalizeBounces(d.smtp[i].bounces);
    }

    // Messengers render as collapsible accordions too.
    (d.messengers || []).forEach((m, i) => {
      m.open = !!openState.messengers?.[i];
      m.uuid ||= newUUID();
      m.from_addresses ||= [];
      m.priority ??= 1;
      m.limits ||= [];
      m.reserve ??= 0;
      m.bounces = normalizeBounces(m.bounces);
    });

    // Sending groups, of the channels' UUIDs.
    d['sending.groups'] = (d['sending.groups'] || []).map((g, i) => ({
      ...g, members: g.members || [], open: !!openState['sending.groups']?.[i],
    }));

    // One sender per line.
    d['app.from_email'] = (d['app.from_email'] || []).join('\n');

    // Domain block/allow lists, convert array to multi-line string.
    d['privacy.domain_blocklist'] = (d['privacy.domain_blocklist'] || []).join('\n');
    d['privacy.domain_allowlist'] = (d['privacy.domain_allowlist'] || []).join('\n');

    return d;
  };

  const form = normalize(settings);

  // Keep search index+DOM references outside of Alpine.
  let searchIndex = [];
  let tabButtons = [];
  let tabPanels = [];

  return {
    form,
    userRoles,
    listRoles,

    smtpTestItem: null,
    channelUsage: {},
    testEmail: '',
    errMsg: '',

    isRestarting: false,

    init() {
      this.$nextTick(() => this.buildSearchIndex());
      this.loadUsage();
      this.$watch("form['security.oidc'].enabled", (enabled) => {
        if (enabled && !this.form['security.oidc'].redirect_url) {
          this.form['security.oidc'].redirect_url = `${this.form['app.root_url'].replace(/\/+$/, '')}/auth/oidc`;
        }
      });
    },

    // ===============
    // Search.
    // Index every keyword tagged block and its tab.
    buildSearchIndex() {
      const tabs = this.$refs.tabs;
      if (!tabs) {
        return;
      }

      tabButtons = Array.from(tabs.querySelectorAll(':scope > [role="tablist"] > [role="tab"]'));
      tabPanels = Array.from(tabs.querySelectorAll(':scope > [role="tabpanel"]'));
      searchIndex = [];
      tabPanels.forEach((p, i) => {
        p.querySelectorAll('[data-keywords]').forEach((el) => {
          searchIndex.push({ el, panelIndex: i, keywords: (el.dataset.keywords || '').toLowerCase() });
        });
      });
    },

    onSearch(e) {
      const q = (e.target.value || '').trim().toLowerCase();
      const terms = q.split(/\s+/).filter(Boolean);

      // If there are no matches, then all settings are shown as nromal.
      const panels = new Set();
      const matches = searchIndex.map((b) => {
        const ok = terms.length > 0 && terms.every((t) => b.keywords.includes(t));
        if (ok) {
          panels.add(b.panelIndex);
        }
        return ok;
      });

      if (panels.size === 0) {
        this.resetSearch();
        return;
      }

      this.$root.classList.add('is-searching');
      searchIndex.forEach((b, i) => b.el.classList.toggle('search-hide', !matches[i]));

      // Show only panels+tabs that have at least one matching block.
      tabPanels.forEach((p, i) => p.classList.toggle('search-match', panels.has(i)));
      tabButtons.forEach((t, i) => t.classList.toggle('search-hide', !panels.has(i)));
    },

    // Undo all search filters and render tabs and panels as normal.
    resetSearch() {
      this.$root.classList.remove('is-searching');
      searchIndex.forEach((b) => b.el.classList.remove('search-hide'));
      tabButtons.forEach((t) => t.classList.remove('search-hide'));
      tabPanels.forEach((p) => p.classList.remove('search-match'));
    },

    clearSearch() {
      this.$refs.search.value = '';
      this.resetSearch();
    },

    // Clicking a tab while searching resets the search and navigates to that tab.
    onTabClick(e) {
      if (e.target.closest('[role="tab"]') && this.$root.classList.contains('is-searching')) {
        this.clearSearch();
      }
    },

    // ot-tabs handles left/right arrows. Since this is vertical, handle up/down.
    onTabKeydown(e) {
      const dir = { ArrowUp: -1, ArrowDown: 1 }[e.key];
      if (!dir || !e.target.closest('[role="tab"]')) {
        return;
      }
      e.preventDefault();

      const tabs = this.$refs.tabs;
      const btns = tabs.querySelectorAll(':scope > [role="tablist"] > [role="tab"]');
      const next = (tabs.activeIndex + dir + btns.length) % btns.length;

      tabs.activeIndex = next;
      btns[next].focus();
    },

    // ===============
    // Getters / setters.
    get isURLOk() {
      try {
        const url = new URL(this.form['security.oidc'].redirect_url);
        return url.hostname !== 'localhost' && url.hostname !== '127.0.0.1';
      } catch (e) {
        return false;
      }
    },

    get captchaEnabled() {
      const c = this.form['security.captcha'];
      return c.altcha.enabled || c.hcaptcha.enabled || c.cap.enabled;
    },
    set captchaEnabled(v) {
      this.form['security.captcha'].altcha.enabled = !!v;
      this.form['security.captcha'].hcaptcha.enabled = false;
      this.form['security.captcha'].cap.enabled = false;
    },

    get captchaProvider() {
      const c = this.form['security.captcha'];
      if (c.hcaptcha.enabled) return 'hcaptcha';
      if (c.cap.enabled) return 'cap';
      return 'altcha';
    },
    set captchaProvider(v) {
      this.form['security.captcha'].hcaptcha.enabled = v === 'hcaptcha';
      this.form['security.captcha'].altcha.enabled = v === 'altcha';
      this.form['security.captcha'].cap.enabled = v === 'cap';
    },

    get trustedURLs() {
      const d = this.form['security.trusted_urls'];
      return Array.isArray(d) ? d.join('\n') : '';
    },
    set trustedURLs(v) {
      this.form['security.trusted_urls'] = v.split('\n');
    },

    // ===============
    // Event handlers.
    countLines(str) {
      return (str || '').split('\n').filter((l) => l.trim()).length;
    },

    // Toggle an andpersist accordion box open/closed state.
    setOpen(group, n, open) {
      this.form[group][n].open = open;
      (openState[group] ??= {})[n] = open;
      localStorage.setItem(OPEN_KEY, JSON.stringify(openState));
    },

    setOIDCProvider(provider) {
      this.form['security.oidc'].provider_url = OIDC_PROVIDERS[provider];
      this.form['security.oidc'].provider_name = provider.charAt(0).toUpperCase() + provider.slice(1);
      this.$nextTick(() => this.$refs.oidcClientID?.focus());
    },

    onS3URLChange() {
      // Don't touch a custom non-AWS URL.
      if (this.form['upload.s3'].url !== '' && !this.form['upload.s3'].url.match(/amazonaws\.com/)) {
        return;
      }
      this.form['upload.s3'].url = `https://s3.${this.form['upload.s3'].aws_default_region}.amazonaws.com`;
    },

    // ===============
    // Sending groups.

    // Every SMTP server and messenger, which groups and the three choices can have.
    get sendingChannels() {
      return [
        ...this.form.smtp.map((s) => ({ uuid: s.uuid, name: s.name || s.host, type: 'smtp', enabled: s.enabled })),
        ...this.form.messengers.map((m) => ({ uuid: m.uuid, name: m.name, type: 'messenger', enabled: m.enabled })),
      ];
    },

    // "resend (SMTP)", "sms (messenger, disabled)".
    channelLabel(c) {
      const kind = c.type === 'smtp' ? 'SMTP' : i18n.tc('globals.terms.messenger', 1).toLowerCase();
      const off = c.enabled ? '' : `, ${i18n.t('globals.terms.disabled').toLowerCase()}`;
      return `${c.name || '…'} (${kind}${off})`;
    },

    // Whether a group or channel chosen by UUID has an enabled channel, and
    // whether it has a messenger.
    targetInfo(uuid) {
      const g = this.form['sending.groups'].find((x) => x.uuid === uuid);
      const chans = this.sendingChannels.filter((c) => (g ? g.members.includes(c.uuid) : c.uuid === uuid));
      return { enabled: chans.some((c) => c.enabled), messenger: chans.some((c) => c.enabled && c.type === 'messenger') };
    },

    groupSummary(g) {
      const names = this.sendingChannels.filter((c) => g.members.includes(c.uuid)).map((c) => c.name);
      return names.length ? names.join(', ') : i18n.t('settings.sending.noMembers');
    },

    addGroup() {
      this.form['sending.groups'].push({ uuid: newUUID(), name: '', members: [], open: true });
      this.$nextTick(() => {
        const items = document.querySelectorAll('.sending-groups input[placeholder="newsletter"]');
        items[items.length - 1]?.focus();
      });
    },

    async removeGroup(n) {
      if (!(await u.confirm())) {
        return;
      }
      this.removeFromGroups(this.form['sending.groups'][n].uuid);
      this.form['sending.groups'].splice(n, 1);
    },

    // A deleted channel or group leaves the groups it was in and is no longer chosen.
    removeFromGroups(uuid) {
      this.form['sending.groups'].forEach((g) => { g.members = g.members.filter((m) => m !== uuid); });
      ['sending.system', 'sending.transactional', 'sending.campaigns'].forEach((k) => {
        if (this.form[k] === uuid) {
          this.form[k] = '';
          u.toast(i18n.t('settings.sending.chooseAgain'), 'warning');
        }
      });
    },

    // ===============
    // SMTP.
    addSMTP() {
      this.form.smtp.push({
        uuid: newUUID(), name: '', enabled: true, host: '', hello_hostname: '', port: 587, auth_protocol: 'none',
        username: '', password: '', email_headers: [], strEmailHeaders: '[]', showHeaders: false,
        from_addresses: [], max_conns: 10, max_msg_retries: 2, msg_retry_delay: '10ms',
        idle_timeout: '15s', wait_timeout: '5s', tls_type: 'STARTTLS', tls_skip_verify: false,
        priority: 1, limits: [], reserve: 0, bounces: normalizeBounces(),
        open: true,
      });
      this.$nextTick(() => {
        const items = document.querySelectorAll('.mail-servers input[placeholder="smtp.yourmailserver.net"]');
        items[items.length - 1]?.focus();
      });
    },

    async removeSMTP(n) {
      if (!(await u.confirm())) {
        return;
      }
      this.removeFromGroups(this.form.smtp[n].uuid);
      this.form.smtp.splice(n, 1);
    },

    fillSMTP(n, key) {
      this.form.smtp[n] = {
        ...this.form.smtp[n],
        ...smtpTemplates[key],
        username: '',
        password: '',
        hello_hostname: smtpTemplates[key].hello_hostname ? new URL(config.root_url).hostname : '',
        tls_skip_verify: false,
      };
      this.$nextTick(() => document.querySelector(`.smtp-username-${n}`)?.focus());
    },

    // How much of each saved sending limit the servers have used.
    async loadUsage() {
      try {
        this.channelUsage = await api('settings.sendingUsage', '/settings/sending/usage') || {};
      } catch (e) {
        this.channelUsage = {};
      }
    },

    // "87 used" for a server's limit, if it is saved as shown.
    usageText(item, j) {
      const used = this.channelUsage[item.uuid]?.[j];
      const l = item.limits[j];
      if (!used || !l || used.count !== l.count || used.duration !== l.duration) {
        return '';
      }
      return i18n.t('settings.smtp.limitUsed').replace('{num}', u.formatNumber(used.used));
    },

    showSMTPTest(n) {
      this.smtpTestItem = this.smtpTestItem === n ? null : n;
      this.errMsg = '';
      if (this.smtpTestItem === n) {
        // The test box lives inside the accordion body, so make sure it's open.
        this.form.smtp[n].open = true;
        this.$nextTick(() => document.querySelector(`.test-email-${n}`)?.focus());
      }
    },

    isTestEnabled(item) {
      if (!item.host || !item.port) {
        return false;
      }
      if (item.auth_protocol !== 'none' && hasDummy(item.password)) {
        return false;
      }
      return true;
    },

    async doSMTPTest(item, n) {
      if (!this.isTestEnabled(item)) {
        u.toast(i18n.t('settings.smtp.testEnterEmail'), 'warning');
        this.$nextTick(() => {
          const el = document.querySelector(`.smtp-password-${n}`);
          this.form.smtp[n].password = '';
          el?.focus();
        });
        return;
      }

      this.errMsg = '';
      try {
        await api('settings.testSMTP', '/settings/smtp/test', 'POST', { ...item, email: this.testEmail });
        u.toast(i18n.t('campaigns.testSent'));
      } catch (err) {
        this.errMsg = err.message;
      }
    },

    // ===============
    // Messengers.
    addMessenger() {
      this.form.messengers.push({
        uuid: newUUID(), enabled: true, root_url: '', name: '', username: '', password: '',
        max_conns: 25, max_msg_retries: 2, timeout: '5s', from_addresses: [],
        priority: 1, limits: [], reserve: 0, bounces: normalizeBounces(), open: true,
      });
      this.$nextTick(() => {
        const items = document.querySelectorAll('.messengers input[placeholder="mymessenger"]');
        items[items.length - 1]?.focus();
      });
    },

    // Empties a channel's masked webhook secrets when its provider changes: the
    // saved ones are the old provider's.
    clearMaskedWebhook(item) {
      ['key', 'password', 'shared_secret'].forEach((k) => {
        if (item.bounces.webhook[k] && isDummy(item.bounces.webhook[k])) {
          item.bounces.webhook[k] = '';
        }
      });
    },

    // The URL that a channel's provider posts bounce notifications to.
    webhookURL(item) {
      return `${(this.form['app.root_url'] || '').replace(/\/+$/, '')}/webhooks/channel/${item.uuid}`;
    },

    async removeMessenger(n) {
      if (!(await u.confirm())) {
        return;
      }
      this.removeFromGroups(this.form.messengers[n].uuid);
      this.form.messengers.splice(n, 1);
    },

    // ===============
    // Submit.
    async onSubmit() {
      // Jump to the first invalid control if there's one.
      const invalid = Array.from(this.$root.elements).find((el) => el.willValidate && !el.validity.valid);
      if (invalid) {
        this.clearSearch();
        const panel = invalid.closest('[role="tabpanel"]');
        const index = tabPanels.indexOf(panel);
        if (index !== -1) {
          this.$refs.tabs.activeIndex = index;
        }

        for (let el = invalid.parentElement; el && el !== this.$root; el = el.parentElement) {
          if (el.tagName === 'DETAILS') {
            el.open = true;
          }
        }

        await this.$nextTick();
        invalid.reportValidity();
        return;
      }

      const form = JSON.parse(JSON.stringify(this.form));
      let dummy = '';

      // SMTP servers.
      for (let i = 0; i < form.smtp.length; i += 1) {
        form.smtp[i].host = form.smtp[i].host?.trim();
        if (isDummy(form.smtp[i].password)) {
          form.smtp[i].password = '';
        } else if (hasDummy(form.smtp[i].password)) {
          dummy = `smtp #${i + 1}`;
        }
        form.smtp[i].email_headers = (form.smtp[i].strEmailHeaders && form.smtp[i].strEmailHeaders !== '[]')
          ? JSON.parse(form.smtp[i].strEmailHeaders) : [];

        normalizeSending(form.smtp[i]);
        dummy = prepareBounces(form.smtp[i], `smtp #${i + 1}`) || dummy;
      }

      const nested = [
        [form['upload.s3'], 'aws_secret_access_key', 's3'],
        [form['security.captcha'].hcaptcha, 'secret', 'captcha'],
        [form['security.captcha'].cap, 'secret', 'captcha'],
        [form['security.oidc'], 'client_secret', 'oidc'],
      ];
      nested.forEach(([obj, key, name]) => {
        if (isDummy(obj[key])) {
          obj[key] = '';
        } else if (hasDummy(obj[key])) {
          dummy = name;
        }
      });

      for (let i = 0; i < form.messengers.length; i += 1) {
        normalizeSending(form.messengers[i]);
        dummy = prepareBounces(form.messengers[i], `messenger #${i + 1}`) || dummy;
        if (isDummy(form.messengers[i].password)) {
          form.messengers[i].password = '';
        } else if (hasDummy(form.messengers[i].password)) {
          dummy = `messenger #${i + 1}`;
        }
      }

      if (dummy) {
        u.toast(i18n.ts('globals.messages.passwordChangeFull', { name: dummy }), 'warning');
        return;
      }

      form['app.from_email'] = form['app.from_email'].split('\n');

      // Convert domain lists multi-line string back to arrays.
      form['privacy.domain_blocklist'] = form['privacy.domain_blocklist'].split('\n').map((v) => v.trim().toLowerCase()).filter((v) => v !== '');
      form['privacy.domain_allowlist'] = form['privacy.domain_allowlist'].split('\n').map((v) => v.trim().toLowerCase()).filter((v) => v !== '');

      // OIDC role ids.
      form['security.oidc'].default_user_role_id = form['security.oidc'].default_user_role_id
        ? parseInt(form['security.oidc'].default_user_role_id, 10) : null;
      form['security.oidc'].default_list_role_id = form['security.oidc'].default_list_role_id
        ? parseInt(form['security.oidc'].default_list_role_id, 10) : null;
      form['security.oidc'].roles.forEach((r) => {
        r.user_role_id = r.user_role_id ? parseInt(r.user_role_id, 10) : null;
        r.list_role_id = r.list_role_id ? parseInt(r.list_role_id, 10) : null;
      });

      // Strip display-only fields.
      form.smtp.forEach((s) => { delete s.strEmailHeaders; delete s.showHeaders; delete s.open; });
      form.messengers.forEach((m) => { delete m.open; });
      form['sending.groups'].forEach((g) => { delete g.open; });

      try {
        await api('settings', '/settings', 'PUT', form);
      } catch {
        return;
      }

      this._awaitRestart();
    },

    // The settings save request returns instantly, but the backend restarts after
    // that. Poll for completeion and then refresh the settings on the form.
    _awaitRestart() {
      this.isRestarting = true;
      const poll = setInterval(() => {
        fetch(`${urls.api}/health`).then(async (r) => {
          if (r.ok) {
            clearInterval(poll);
            try {
              this.form = normalize(await api('settings', '/settings'));
              u.toast(i18n.ts('globals.messages.updated', { name: i18n.t('globals.terms.settings') }), 'success');
            } finally {
              this.isRestarting = false;
            }
          }
        }).catch(() => { });
      }, 500);
    },
  };
}

document.addEventListener('alpine:init', () => {
  Alpine.data('settingsView', component);
}, { once: true });
