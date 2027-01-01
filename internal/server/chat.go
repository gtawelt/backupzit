package server

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"strings"
	"syscall"
	"time"

	"github.com/max-zit/backupzit/internal/api"
)

// Chat and webhook notifications: besides email, run results go to Slack,
// Microsoft Teams, Discord, ntfy, Gotify, Telegram (chatnative.go) or any
// HTTP endpoint (generic JSON webhook).

const settingChat = "chat_channels"

// ChatChannel is one chat or webhook destination. The whole setting is
// stored encrypted (secretSettings), and the settings page shows neither
// URLs nor tokens.
type ChatChannel struct {
	ID        string `json:"id"`
	Name      string `json:"name"`
	Kind      string `json:"kind"`              // slack | teams | discord | ntfy | gotify | telegram | webhook
	URL       string `json:"url"`               // the webhook; ntfy and Gotify: the server; Telegram: none
	Secret    string `json:"secret,omitempty"`  // webhook: HMAC-SHA256 signing key
	Topic     string `json:"topic,omitempty"`   // ntfy
	Token     string `json:"token,omitempty"`   // ntfy access token, Gotify application token, Telegram bot token
	ChatID    string `json:"chat_id,omitempty"` // Telegram
	OnFailure bool   `json:"on_failure"`
	OnWarning bool   `json:"on_warning"`
	OnSuccess bool   `json:"on_success"`
}

// ChatSettings are all chat and webhook channels.
type ChatSettings struct {
	Channels []ChatChannel `json:"channels"`
}

func (c *ChatChannel) Validate() error {
	c.Name, c.URL = strings.TrimSpace(c.Name), strings.TrimSpace(c.URL)
	c.Topic, c.Token, c.ChatID = strings.TrimSpace(c.Topic), strings.TrimSpace(c.Token), strings.TrimSpace(c.ChatID)
	if c.Name == "" || len(c.Name) > 100 {
		return errors.New("give the channel a name")
	}
	switch c.Kind {
	case "slack", "teams", "webhook", "discord", "ntfy", "gotify", "telegram":
	default:
		return errors.New("choose Slack, Microsoft Teams, Discord, ntfy, Gotify, Telegram or webhook")
	}
	// A legacy ntfy channel keeps its access token in Secret (the native
	// form uses Token); every other non-webhook channel drops Secret.
	if c.Kind != "webhook" && !(c.Kind == "ntfy" && c.legacyPlain()) {
		c.Secret = ""
	}
	if c.Kind != "ntfy" {
		c.Topic = ""
	}
	if c.Kind != "ntfy" && c.Kind != "gotify" && c.Kind != "telegram" {
		c.Token = ""
	}
	if c.Kind != "telegram" {
		c.ChatID = ""
	}
	if c.Kind == "ntfy" || c.Kind == "gotify" || c.Kind == "telegram" {
		if c.legacyPlain() {
			return c.validateLegacyPlain()
		}
		return c.validateNative()
	}
	u, err := url.Parse(c.URL)
	plainHTTP := c.Kind == "webhook" || c.Kind == "ntfy" // internal servers are common
	if err != nil || u.Host == "" || (u.Scheme != "https" && !(u.Scheme == "http" && plainHTTP)) {
		return errors.New("enter the webhook URL (https://…)")
	}
	return nil
}

// wantsStatus reports whether the channel wants runs with this status.
func (c ChatChannel) wantsStatus(status string, anomaly bool) bool {
	switch {
	case anomaly, status == api.StatusFailed:
		return c.OnFailure
	case status == api.StatusWarning:
		return c.OnWarning
	case status == api.StatusSuccess:
		return c.OnSuccess
	}
	return false
}

func (s *Store) chatSettings(ctx context.Context) ChatSettings {
	c, _ := s.readChatSettings(ctx)
	return c
}

// readChatSettings also tells when the channels cannot be read (a database
// error, another secrets key): who saves them again or marks a notification
// as sent must not take that for "no channels".
func (s *Store) readChatSettings(ctx context.Context) (c ChatSettings, err error) {
	err = s.GetSetting(ctx, settingChat, &c)
	return c, err
}

// webhookEvent is the JSON body of generic webhooks.
type webhookEvent struct {
	Event      string     `json:"event"` // "run.finished"
	RunID      int64      `json:"run_id"`
	Kind       string     `json:"kind"`
	KindTitle  string     `json:"kind_title"`
	Status     string     `json:"status"`
	Suspicious string     `json:"suspicious,omitempty"`
	Job        string     `json:"job,omitempty"`
	JobID      *int64     `json:"job_id,omitempty"`
	Agent      string     `json:"agent"`
	AgentID    int64      `json:"agent_id"`
	Message    string     `json:"message,omitempty"`
	Errors     []string   `json:"errors,omitempty"`
	StartedAt  *time.Time `json:"started_at,omitempty"`
	FinishedAt *time.Time `json:"finished_at,omitempty"`
	// How long the run took and, for backups, the files and bytes of the
	// source, the bytes read from it and the bytes uploaded to the storage.
	DurationS   int    `json:"duration_s"`
	Files       uint64 `json:"files,omitempty"`
	Bytes       uint64 `json:"bytes,omitempty"`
	BytesRead   uint64 `json:"bytes_read,omitempty"`
	BytesStored uint64 `json:"bytes_stored,omitempty"`
	Snapshot    string `json:"snapshot,omitempty"`
	URL         string `json:"url,omitempty"`
}

// chatClient posts to Slack, Teams and webhooks (A18): it follows no
// redirects (a webhook answers itself; a redirect could lead to an address
// the settings never showed) and connects to no link-local address (cloud
// metadata services at 169.254.169.254, fe80::/10). Private and loopback
// addresses stay allowed: internal webhooks are common.
var chatClient = &http.Client{
	Timeout:       20 * time.Second,
	CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	Transport: &http.Transport{
		Proxy:               chatProxy,
		DialContext:         (&net.Dialer{Timeout: 10 * time.Second, Control: refuseLinkLocal}).DialContext,
		TLSHandshakeTimeout: 10 * time.Second,
		ForceAttemptHTTP2:   true,
	},
}

// proxyFromEnv is the proxy of the environment; tests replace it.
var proxyFromEnv = http.ProxyFromEnvironment

// chatProxy is the proxy of the environment, but not for a webhook that
// points at a link-local address: through a proxy the connection goes to the
// proxy, so refuseLinkLocal would only ever see the proxy's address (N-6).
// The target is looked up here once more, as the dial check does after DNS.
func chatProxy(req *http.Request) (*url.URL, error) {
	px, err := proxyFromEnv(req)
	if err != nil || px == nil {
		return px, err
	}
	host := req.URL.Hostname()
	var addrs []netip.Addr
	if ip, err := netip.ParseAddr(host); err == nil {
		addrs = append(addrs, ip)
	} else if found, err := net.DefaultResolver.LookupNetIP(req.Context(), "ip", host); err == nil {
		addrs = found
	}
	for _, ip := range addrs {
		if err := refuseLinkLocal("", net.JoinHostPort(ip.String(), "0"), nil); err != nil {
			return nil, err
		}
	}
	return px, nil
}

// refuseLinkLocal refuses connections to link-local addresses, checked on
// the address actually dialled (after DNS), so a name cannot point there.
func refuseLinkLocal(_, address string, _ syscall.RawConn) error {
	host, _, err := net.SplitHostPort(address)
	if err != nil {
		return err
	}
	if ip, err := netip.ParseAddr(host); err == nil && (ip.Unmap().IsLinkLocalUnicast() || ip.Unmap().IsLinkLocalMulticast()) {
		return fmt.Errorf("%s is a link-local address; webhooks cannot be sent there", host)
	}
	return nil
}

// sendChat posts a run result to a channel.
func (n *Notifier) sendChat(ctx context.Context, l *language, c ChatChannel, r Run) error {
	link := ""
	if u := n.publicURL(); u != "" {
		link = fmt.Sprintf("%s/runs/%d", u, r.ID)
	}
	title, _ := n.runMessage(l, r)
	title = strings.TrimPrefix(title, "[BackupZit] ")
	var body []byte
	switch c.Kind {
	case "slack":
		icon := map[string]string{api.StatusFailed: ":red_circle:", api.StatusWarning: ":large_yellow_circle:", api.StatusSuccess: ":large_green_circle:"}[r.Status]
		if r.Anomaly != "" {
			icon = ":rotating_light:"
		}
		text := fmt.Sprintf("%s *%s*", icon, slackEscape(title))
		if r.Message != "" {
			text += "\n" + slackEscape(r.Message)
		}
		if r.Anomaly != "" {
			text += "\n*" + slackEscape(l.T("Unusual backup:")) + "* " + slackEscape(l.T("%s — retention of the job is paused.", r.Anomaly))
		}
		if link != "" {
			text += fmt.Sprintf("\n<%s|%s>", link, slackEscape(l.T("Open in BackupZit")))
		}
		body, _ = json.Marshal(map[string]any{"text": text})
	case "teams":
		color := map[string]string{api.StatusFailed: "Attention", api.StatusWarning: "Warning", api.StatusSuccess: "Good"}[r.Status]
		items := []any{teamsText(title, true, color)}
		if r.Message != "" {
			items = append(items, teamsText(r.Message, false, ""))
		}
		if r.Anomaly != "" {
			items = append(items, teamsText(l.T("Unusual backup:")+" "+l.T("%s — retention of the job is paused.", r.Anomaly), false, "Attention"))
		}
		card := map[string]any{"type": "AdaptiveCard", "$schema": "http://adaptivecards.io/schemas/adaptive-card.json", "version": "1.4", "body": items}
		if link != "" {
			card["actions"] = []any{map[string]any{"type": "Action.OpenUrl", "title": l.T("Open in BackupZit"), "url": link}}
		}
		body, _ = json.Marshal(map[string]any{"type": "message", "attachments": []any{map[string]any{"contentType": "application/vnd.microsoft.card.adaptive", "content": card}}})
	case "discord", "ntfy", "gotify", "telegram":
		if c.legacyPlain() {
			text := r.Message
			if r.Anomaly != "" {
				text += "\n" + l.T("Unusual backup:") + " " + l.T("%s — retention of the job is paused.", r.Anomaly)
			}
			alert := r.Status != api.StatusSuccess || r.Anomaly != ""
			return postPlain(ctx, c, title, strings.TrimSpace(text), link, l.T("Open in BackupZit"), alert)
		}
		m := chatNote{Severity: r.Status, Title: title, Text: r.Message, Link: link, LinkText: l.T("Open in BackupZit")}
		if r.Anomaly != "" {
			m.Severity, m.Unusual = api.StatusFailed, true
			m.NoteLabel, m.Note = l.T("Unusual backup:"), l.T("%s — retention of the job is paused.", r.Anomaly)
		}
		return postNative(ctx, c, m)
	default:
		ev := webhookEvent{Event: "run.finished", RunID: r.ID, Kind: r.Kind, KindTitle: kindName(r.Kind), Status: r.Status, Suspicious: r.Anomaly,
			JobID: r.JobID, Agent: r.Hostname, Message: r.Message, Errors: r.notifiedErrors(commandOutputNote), StartedAt: r.StartedAt, FinishedAt: r.FinishedAt, URL: link}
		if r.JobName != nil {
			ev.Job = *r.JobName
		}
		ev.AgentID, ev.DurationS, ev.Snapshot = r.AgentID, int(r.Duration().Seconds()), r.SnapshotID
		var st runStats
		if len(r.Stats) > 0 && json.Unmarshal(r.Stats, &st) == nil {
			ev.Files, ev.Bytes, ev.BytesRead, ev.BytesStored = st.Files, st.Bytes, st.BytesRead, st.BytesStored
		}
		body, _ = json.Marshal(ev)
	}
	return postChat(ctx, c, body)
}

// sendChatText posts a message that is not about one run (e.g. a missed
// RPO): a title, a line of text and a console path to link; webhooks get
// event as JSON (with "url").
func (n *Notifier) sendChatText(ctx context.Context, l *language, c ChatChannel, title, text, path string, event map[string]any) error {
	link := ""
	if u := n.publicURL(); u != "" {
		link = u + path
	}
	var body []byte
	switch c.Kind {
	case "slack":
		msg := ":warning: *" + slackEscape(title) + "*\n" + slackEscape(text)
		if link != "" {
			msg += fmt.Sprintf("\n<%s|%s>", link, slackEscape(l.T("Open in BackupZit")))
		}
		body, _ = json.Marshal(map[string]any{"text": msg})
	case "teams":
		card := map[string]any{"type": "AdaptiveCard", "$schema": "http://adaptivecards.io/schemas/adaptive-card.json", "version": "1.4",
			"body": []any{teamsText(title, true, "Attention"), teamsText(text, false, "")}}
		if link != "" {
			card["actions"] = []any{map[string]any{"type": "Action.OpenUrl", "title": l.T("Open in BackupZit"), "url": link}}
		}
		body, _ = json.Marshal(map[string]any{"type": "message", "attachments": []any{map[string]any{"contentType": "application/vnd.microsoft.card.adaptive", "content": card}}})
	case "discord", "ntfy", "gotify", "telegram":
		if c.legacyPlain() {
			return postPlain(ctx, c, title, text, link, l.T("Open in BackupZit"), true)
		}
		return postNative(ctx, c, chatNote{Severity: api.StatusWarning, Title: title, Text: text, Link: link, LinkText: l.T("Open in BackupZit")})
	default:
		ev := map[string]any{}
		for k, v := range event {
			ev[k] = v
		}
		if link != "" {
			ev["url"] = link
		}
		body, _ = json.Marshal(ev)
	}
	return postChat(ctx, c, body)
}

// postPlain sends a title and text to the channels that take plain messages
// (Discord, Telegram, ntfy). Nothing in them is formatted, so a job name or
// message cannot become a link, a mention or markup in the channel.
// legacyPlain reports whether the channel was stored in the fork's
// URL form (Telegram bot URL with chat_id, ntfy server/topic URL) before
// the native channels (chatnative.go) existed; those keep sending as
// before and only change shape when saved again in the settings page.
func (c ChatChannel) legacyPlain() bool {
	switch c.Kind {
	case "telegram":
		// Native channels carry the token in Token and no URL; a stored
		// URL-form channel has only the bot URL (api.telegram.org, or a
		// self-hosted/test endpoint that stood in for it).
		return c.Token == "" && strings.TrimSpace(c.URL) != ""
	case "ntfy":
		if c.Topic != "" {
			return false
		}
		u, err := url.Parse(c.URL)
		return err == nil && strings.Trim(u.Path, "/") != ""
	}
	return false
}

// validateLegacyPlain checks a channel stored in the fork's URL form
// (see legacyPlain): Telegram keeps the bot URL with its chat_id query,
// ntfy the server/topic URL (http allowed, as for native ntfy).
func (c *ChatChannel) validateLegacyPlain() error {
	u, err := url.Parse(c.URL)
	if err != nil || u.Host == "" {
		return errors.New("enter the webhook URL (https://…)")
	}
	switch c.Kind {
	case "telegram":
		if u.Scheme != "https" || u.Query().Get("chat_id") == "" {
			return errors.New("the Telegram URL needs the chat: https://api.telegram.org/bot<token>/sendMessage?chat_id=<id>")
		}
	case "ntfy":
		if u.Scheme != "https" && u.Scheme != "http" {
			return errors.New("enter the webhook URL (https://…)")
		}
		topic := strings.Trim(u.Path, "/")
		if topic == "" || strings.Contains(topic, "/") {
			return errors.New("the ntfy URL is the topic: https://ntfy.sh/<topic>")
		}
	}
	return nil
}

func postPlain(ctx context.Context, c ChatChannel, title, text, link, linkTitle string, alert bool) error {
	body, target := plainPayload(c, title, text, link, linkTitle, alert)
	return postChatTo(ctx, c, target, body, nil)
}

func plainPayload(c ChatChannel, title, text, link, linkTitle string, alert bool) ([]byte, string) {
	msg := title
	if text != "" {
		msg += "\n" + text
	}
	target := c.URL
	var body []byte
	switch c.Kind {
	case "discord":
		if link != "" {
			msg += "\n" + linkTitle + ": " + link
		}
		// No mentions (@everyone, roles) from a job name or message.
		body, _ = json.Marshal(map[string]any{"content": clipRunes(msg, 2000), "allowed_mentions": map[string]any{"parse": []string{}}})
	case "telegram":
		if link != "" {
			msg += "\n" + linkTitle + ": " + link
		}
		body, _ = json.Marshal(map[string]any{"text": clipRunes(msg, 4000), "disable_web_page_preview": true})
	case "ntfy":
		// ntfy's JSON publishing goes to the server root with the topic in
		// the body, which keeps titles in any language intact.
		u, _ := url.Parse(c.URL)
		topic := strings.Trim(u.Path, "/")
		u.Path, u.RawQuery, u.Fragment = "/", "", ""
		target = u.String()
		m := map[string]any{"topic": topic, "title": title, "message": clipRunes(text, 4000), "priority": 3, "tags": []string{"white_check_mark"}}
		if text == "" {
			m["message"] = title
		}
		if alert {
			m["priority"], m["tags"] = 4, []string{"warning"}
		}
		if link != "" {
			m["click"] = link
		}
		body, _ = json.Marshal(m)
	}
	return body, target
}

func postChat(ctx context.Context, c ChatChannel, body []byte) error {
	return postChatTo(ctx, c, c.URL, body, nil)
}

// postChatTo posts body to target with the webhook client. Its errors go
// to the console log and, from Send test, into the page address, so they
// carry no secret: the URL of a *url.Error is cut to scheme and host, and
// the channel's URL, token and target are taken out of the whole text.
func postChatTo(ctx context.Context, c ChatChannel, target string, body []byte, header map[string]string) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, target, bytes.NewReader(body))
	if err != nil {
		return c.scrubErr(err, target)
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("User-Agent", "BackupZit")
	for k, v := range header {
		req.Header.Set(k, v)
	}
	// A legacy ntfy channel kept its access token in Secret: it goes
	// out as a Bearer token and is never an HMAC signature (that is the
	// generic webhook's Secret). Native ntfy sends its token in Token
	// through the header map instead.
	if c.Kind == "ntfy" && c.legacyPlain() {
		if c.Secret != "" {
			req.Header.Set("Authorization", "Bearer "+c.Secret)
		}
	} else if c.Secret != "" {
		m := hmac.New(sha256.New, []byte(c.Secret))
		m.Write(body)
		req.Header.Set("X-BackupZit-Signature", "sha256="+hex.EncodeToString(m.Sum(nil)))
	}
	resp, err := chatClient.Do(req)
	if err != nil {
		return c.scrubErr(err, target)
	}
	defer resp.Body.Close()
	if resp.StatusCode >= 300 {
		b, _ := io.ReadAll(io.LimitReader(resp.Body, 300))
		return c.scrubErr(fmt.Errorf("%s answered %s: %s", c.Name, resp.Status, strings.TrimSpace(string(b))), target)
	}
	return nil
}

// scrubErr returns err without the channel's secrets (see postChatTo).
func (c ChatChannel) scrubErr(err error, target string) error {
	var ue *url.Error
	if errors.As(err, &ue) {
		err = &url.Error{Op: ue.Op, URL: redactURL(ue.URL), Err: ue.Err}
	}
	msg := err.Error()
	secrets := []string{target, c.URL, c.Token, c.Secret}
	for _, s := range []string{target, c.URL} {
		// An answer may repeat the path (or query) alone.
		if u, err := url.Parse(s); err == nil {
			secrets = append(secrets, u.RequestURI(), u.EscapedPath(), u.RawQuery)
		}
	}
	for _, s := range secrets {
		if len(s) >= 4 {
			msg = strings.ReplaceAll(msg, s, redactURL(s)) // a path or token is no URL: "…"
		}
	}
	return errors.New(msg)
}

// redactURL keeps the scheme and host of a URL (webhook URLs hold their
// key in the path); anything else becomes "…".
func redactURL(s string) string {
	u, err := url.Parse(s)
	if err != nil || u.Host == "" {
		return "…"
	}
	out := u.Scheme + "://" + u.Host
	if u.Path != "" && u.Path != "/" || u.RawQuery != "" {
		out += "/…"
	}
	return out
}

func slackEscape(s string) string {
	return strings.NewReplacer("&", "&amp;", "<", "&lt;", ">", "&gt;").Replace(s)
}

// ---- settings page

func (s *Server) handleSettingsChat(w http.ResponseWriter, r *http.Request, user string) {
	ctx := r.Context()
	back := "/settings/chat"
	cs, err := s.store.readChatSettings(ctx)
	if err != nil {
		redirectErr(w, r, back, fmt.Errorf("the saved channels cannot be read, so nothing was changed: %w", err))
		return
	}
	switch r.FormValue("action") {
	case "add":
		c := ChatChannel{Name: r.FormValue("name"), Kind: r.FormValue("kind"), URL: r.FormValue("url"), Secret: strings.TrimSpace(r.FormValue("secret")),
			OnFailure: r.FormValue("on_failure") == "on", OnWarning: r.FormValue("on_warning") == "on", OnSuccess: r.FormValue("on_success") == "on"}
		// The form keeps the fields of every type (hidden ones are sent
		// too), each under its own name. The native fields only replace
		// the URL form when one was actually sent: a channel added in
		// the legacy URL form (ntfy server/topic URL with the token in
		// Secret, Telegram bot URL with chat_id) keeps url/secret.
		switch c.Kind {
		case "ntfy":
			if r.FormValue("server_url") != "" || r.FormValue("topic") != "" || r.FormValue("ntfy_token") != "" {
				c.URL, c.Topic, c.Token = r.FormValue("server_url"), r.FormValue("topic"), r.FormValue("ntfy_token")
				c.Secret = ""
			}
		case "gotify":
			c.URL, c.Token = r.FormValue("server_url"), r.FormValue("gotify_token")
		case "telegram":
			if r.FormValue("bot_token") != "" || r.FormValue("chat_id") != "" {
				c.Token, c.ChatID = r.FormValue("bot_token"), r.FormValue("chat_id")
				c.URL = ""
			}
		}
		if err := c.Validate(); err != nil {
			redirectErr(w, r, back, err)
			return
		}
		b := make([]byte, 6)
		rand.Read(b)
		c.ID = hex.EncodeToString(b)
		cs.Channels = append(cs.Channels, c)
		s.audit(r, "settings.chat", "added %s channel %q", c.Kind, c.Name)
	case "delete", "test", "update":
		i := -1
		for k, c := range cs.Channels {
			if c.ID == r.FormValue("id") {
				i = k
			}
		}
		if i < 0 {
			redirectErr(w, r, back, errors.New("unknown channel"))
			return
		}
		c := cs.Channels[i]
		switch r.FormValue("action") {
		case "delete":
			// A stolen session must not silence the alerts.
			if !s.stepUp(w, r, user, "Remove channel", requestLanguage(r).T("Remove channel %v?", c.Name), back, "action", "id") {
				return
			}
			cs.Channels = append(cs.Channels[:i], cs.Channels[i+1:]...)
			s.audit(r, "settings.chat", "removed channel %q", c.Name)
		case "update":
			fail, warn := r.FormValue("on_failure") == "on", r.FormValue("on_warning") == "on"
			if (c.OnFailure && !fail || c.OnWarning && !warn) &&
				!s.stepUp(w, r, user, "Send less to a channel", requestLanguage(r).T("The channel %v will get fewer failures or warnings.", c.Name), back, "action", "id", "on_failure", "on_warning", "on_success") {
				return
			}
			c.OnFailure, c.OnWarning, c.OnSuccess = fail, warn, r.FormValue("on_success") == "on"
			cs.Channels[i] = c
			s.audit(r, "settings.chat", "changed channel %q", c.Name)
		case "test":
			n := s.Notifier
			if n == nil {
				n = NewNotifier(s.store, s.log, s.ConsoleURL)
			}
			var es EmailSettings
			_ = s.store.GetSetting(ctx, settingEmail, &es)
			l := notifyLanguage(es)
			now := time.Now()
			name := "Test"
			test := Run{ID: 0, Kind: api.KindBackup, Status: api.StatusSuccess, Hostname: "backupzit", JobName: &name, StartedAt: &now, FinishedAt: &now,
				Message: l.T("This is a test message from BackupZit: the channel is configured correctly.")}
			ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
			defer cancel()
			if err := n.sendChat(ctx, l, c, test); err != nil {
				redirectErr(w, r, back, fmt.Errorf("test message failed: %w", err))
				return
			}
			redirectMsg(w, r, back, "Test message sent to "+c.Name+".")
			return
		}
	default:
		redirectErr(w, r, back, errors.New("unknown action"))
		return
	}
	if err := s.store.SetSetting(ctx, settingChat, cs); err != nil {
		s.serverError(w, err)
		return
	}
	redirectMsg(w, r, back, "Settings saved.")
}

// teamsText is a block of plain text for a Teams card (B11, 0.62): a
// RichTextBlock with one TextRun, which Teams shows as it is, while a
// TextBlock reads markdown, so a job name or a message with [text](link)
// became a link in the channel.
func teamsText(text string, bold bool, color string) map[string]any {
	run := map[string]any{"type": "TextRun", "text": text}
	if bold {
		run["weight"] = "Bolder"
	}
	if color != "" {
		run["color"] = color
	}
	return map[string]any{"type": "RichTextBlock", "inlines": []any{run}}
}
