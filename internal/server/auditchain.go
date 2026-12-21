package server

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/max-zit/backupzit/internal/server/auditchain"
	"github.com/max-zit/backupzit/internal/syslogsend"
)

// Tamper-evident audit log. Every entry carries a hash over its content and
// the previous entry's hash, keyed with the console's secrets key (a file
// on the server, not in the database): changing or deleting an entry in
// the database breaks the chain, and nobody without the key can compute a
// valid chain again. The newest entry's hash is also written to a file
// next to the key, so deleting the last entries shows as well. Entries can
// be sent to a syslog server as they are written, for a copy off the
// server.

const auditLock = 7342881 // pg advisory lock serialising appends

// auditHash is the HMAC of an entry and the previous hash; the pure
// chain logic lives in internal/server/auditchain (05-05 extraction).
func auditHash(key []byte, id int64, at time.Time, user, action, detail, remote, prev string) string {
	return auditchain.Hash(key, id, at, user, action, detail, remote, prev)
}

// auditHead is the newest entry of the chain, kept outside the database.
type auditHead = auditchain.Head

// AppendAudit adds an entry to the audit log and extends the chain.
func (s *Store) AppendAudit(ctx context.Context, user, action, detail, remote string) (AuditEntry, error) {
	e := AuditEntry{Username: user, Action: action, Detail: clip(detail, 2000), Remote: remote,
		At: time.Now().UTC().Truncate(time.Microsecond)} // PostgreSQL keeps microseconds
	tx, err := s.db.Begin(ctx)
	if err != nil {
		return e, err
	}
	defer tx.Rollback(ctx)
	if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock($1)`, auditLock); err != nil {
		return e, err
	}
	var prev string
	var lastID int64
	if err := tx.QueryRow(ctx, `SELECT id, hash FROM audit_log WHERE hash <> '' ORDER BY id DESC LIMIT 1`).Scan(&lastID, &prev); err != nil && !errors.Is(err, pgx.ErrNoRows) {
		return e, err
	}
	// When the newest entries were deleted, chain to the head kept outside
	// the database, so the gap stays visible after the next entry.
	if h, ok := s.readAuditHead(); ok && h.ID > lastID {
		prev = h.Hash
	}
	if err := tx.QueryRow(ctx, `SELECT nextval(pg_get_serial_sequence('audit_log', 'id'))`).Scan(&e.ID); err != nil {
		return e, err
	}
	e.PrevHash = prev
	e.Hash = auditHash(s.auditKey, e.ID, e.At, e.Username, e.Action, e.Detail, e.Remote, prev)
	if _, err := tx.Exec(ctx, `INSERT INTO audit_log(id, at, username, action, detail, remote, prev_hash, hash) VALUES($1,$2,$3,$4,$5,$6,$7,$8)`,
		e.ID, e.At, e.Username, e.Action, e.Detail, e.Remote, e.PrevHash, e.Hash); err != nil {
		return e, err
	}
	if err := tx.Commit(ctx); err != nil {
		return e, err
	}
	s.writeAuditHead(auditHead{ID: e.ID, Hash: e.Hash})
	if s.auditSink != nil {
		s.auditSink(e)
	}
	return e, nil
}

// AuditIntegrity is the result of checking the chain.
type AuditIntegrity = auditchain.Integrity

// VerifyAudit checks the whole chain and the head kept outside the
// database. Reading the entries (and the legacy/stray counts) stays
// here; the chain check itself is auditchain.Verify.
func (s *Store) VerifyAudit(ctx context.Context) AuditIntegrity {
	res := auditchain.Integrity{Checked: time.Now(), OK: true}
	fail := func(id int64, format string, args ...any) AuditIntegrity {
		res.OK, res.BadID, res.Problem = false, id, fmt.Sprintf(format, args...)
		return res
	}
	if err := s.db.QueryRow(ctx, `SELECT count(*) FROM audit_log WHERE hash = ''`).Scan(&res.Legacy); err != nil {
		return fail(0, "cannot read the audit log: %v", err)
	}
	// Entries without a hash are only the old ones from before the chain
	// existed: one after the chain started was added (or its hash wiped)
	// outside BackupZit.
	var stray int64
	err := s.db.QueryRow(ctx, `SELECT COALESCE(min(id), 0) FROM audit_log WHERE hash = ''
		AND id > (SELECT COALESCE(min(id), 0) FROM audit_log WHERE hash <> '') AND EXISTS (SELECT 1 FROM audit_log WHERE hash <> '')`).Scan(&stray)
	if err != nil {
		return fail(0, "cannot read the audit log: %v", err)
	}
	rows, err := s.db.Query(ctx, `SELECT id, at, username, action, detail, remote, prev_hash, hash FROM audit_log WHERE hash <> '' ORDER BY id`)
	if err != nil {
		return fail(0, "cannot read the audit log: %v", err)
	}
	defer rows.Close()
	var entries []auditchain.Entry
	for rows.Next() {
		var e auditchain.Entry
		if err := rows.Scan(&e.ID, &e.At, &e.Username, &e.Action, &e.Detail, &e.Remote, &e.PrevHash, &e.Hash); err != nil {
			return fail(0, "cannot read the audit log: %v", err)
		}
		entries = append(entries, e)
	}
	if err := rows.Err(); err != nil {
		return fail(0, "cannot read the audit log: %v", err)
	}
	head, headOK := s.readAuditHead()
	// The retention cleanup leaves an anchor: the last entry it removed. The
	// chain check starts there, so trimming does not look like a deletion.
	var anchor auditchain.Anchor
	var anchorAt *time.Time
	err = s.db.QueryRow(ctx, `SELECT audit_anchor_id, audit_anchor_hash, audit_anchor_at, audit_anchor_sig FROM history_retention WHERE id=1`).
		Scan(&anchor.ID, &anchor.Hash, &anchorAt, &anchor.Sig)
	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		return fail(0, "cannot read the audit chain anchor: %v", err)
	}
	if anchorAt != nil {
		anchor.At = *anchorAt
	}
	return auditchain.Verify(s.auditKey, entries, head, headOK, anchor, res.Legacy, stray, res.Checked)
}

// writeAuditHead records h as the newest entry unless the file already
// names a newer one: two appends commit in order, but may reach this point
// in the other order, and an older head would hide the deletion of the
// newest entry (0.72 review R2-6). Each write uses its own temporary file.
func (s *Store) writeAuditHead(h auditHead) {
	if s.auditHeadFile == "" {
		return
	}
	s.auditHeadMu.Lock()
	defer s.auditHeadMu.Unlock()
	if cur, ok := s.readAuditHead(); ok && cur.ID >= h.ID {
		return
	}
	b, _ := json.Marshal(h)
	f, err := os.CreateTemp(filepath.Dir(s.auditHeadFile), filepath.Base(s.auditHeadFile)+".*.tmp")
	if err != nil {
		return
	}
	_, werr := f.Write(b)
	if cerr := f.Close(); werr != nil || cerr != nil {
		_ = os.Remove(f.Name())
		return
	}
	if err := os.Rename(f.Name(), s.auditHeadFile); err != nil {
		_ = os.Remove(f.Name())
	}
}

func (s *Store) readAuditHead() (auditHead, bool) {
	var h auditHead
	if s.auditHeadFile == "" {
		return h, false
	}
	b, err := os.ReadFile(s.auditHeadFile)
	if err != nil || json.Unmarshal(b, &h) != nil || h.ID <= 0 {
		return h, false
	}
	return h, true
}

// ---- syslog export

const settingAuditSyslog = "audit_syslog"

// AuditSyslog sends every audit entry to a syslog server (RFC 5424).
type AuditSyslog = syslogsend.Config

// syslogLine formats an entry as an RFC 5424 message (facility auth,
// severity notice) with the chain hash, so the copy can be compared. Control
// characters (CR, LF, escapes) become spaces: one entry is always one line,
// whatever a name in it holds (0.71 S27).
func syslogLine(host string, e AuditEntry) string {
	esc := func(s string) string {
		return strings.NewReplacer(`\`, `\\`, `"`, `\"`, `]`, `\]`).Replace(mapControl(s, ' '))
	}
	return fmt.Sprintf(`<37>1 %s %s backupzit - audit [audit@32473 id="%d" user="%s" action="%s" remote="%s" hash="%s"] %s`,
		e.At.UTC().Format(time.RFC3339Nano), mapControl(host, ' '), e.ID, esc(e.Username), esc(e.Action), esc(e.Remote), e.Hash,
		mapControl(e.Detail, ' '))
}

// StartAuditChain keeps the chain's head next to the secrets key, checks
// the chain at the start and daily, and sends entries to the syslog
// server (Settings → Sign-in & security).
func (s *Server) StartAuditChain(ctx context.Context, dataDir string) {
	s.store.auditHeadFile = dataDir + string(os.PathSeparator) + "audit-head.json"
	host := hostname()
	s.syslog = syslogsend.New(1000, s.log.Warn)
	var c AuditSyslog
	_ = s.store.GetSetting(ctx, settingAuditSyslog, &c)
	s.syslog.Configure(c)
	s.store.auditSink = func(e AuditEntry) {
		// If the server is slow or down the queue fills and the entry is
		// dropped here: the database keeps it in any case.
		s.syslog.Enqueue(syslogLine(host, e))
	}
	go s.syslog.Run(ctx)
	go func() {
		for {
			res := s.store.VerifyAudit(ctx)
			s.auditState.Store(&res)
			if !res.OK {
				s.log.Error("audit log integrity check failed", "problem", res.Problem)
				s.mailAdmins(ctx, func(l *language) (string, string) {
					return "[BackupZit] " + l.T("The audit log was changed"),
						l.T("The integrity check of the audit log failed: %s.", res.Problem) + "\n\n" +
							l.T("Somebody with access to the database changed or deleted audit entries. Check the server and its database access.") + "\n"
				})
			}
			// Daily checkpoint to the syslog copy.
			if res.OK && res.Entries > 0 {
				s.store.auditSink(AuditEntry{At: time.Now().UTC(), Action: "audit.checkpoint", Detail: fmt.Sprintf("chain verified, %d entries", res.Entries), Hash: s.store.auditHeadHash(ctx)})
			}
			select {
			case <-ctx.Done():
				return
			case <-time.After(24 * time.Hour):
			}
		}
	}()
}

func (s *Store) auditHeadHash(ctx context.Context) string {
	var h string
	_ = s.db.QueryRow(ctx, `SELECT hash FROM audit_log WHERE hash <> '' ORDER BY id DESC LIMIT 1`).Scan(&h)
	return h
}

// handleAuditVerify checks the chain now (Audit log page).
func (s *Server) handleAuditVerify(w http.ResponseWriter, r *http.Request, user string) {
	res := s.store.VerifyAudit(r.Context())
	s.auditState.Store(&res)
	if !res.OK {
		redirectErr(w, r, "/audit", errors.New("the audit log was changed: "+res.Problem))
		return
	}
	redirectMsg(w, r, "/audit", "The audit log is intact.")
}

func (s *Server) handleSettingsAuditSyslog(w http.ResponseWriter, r *http.Request, user string) {
	const back = "/settings/security#audit-syslog"
	// Where the off-site copy of the audit log goes, or that there is none: a
	// stolen session could redirect or stop it before doing harm (M-41).
	if err := s.confirmAdmin(r); err != nil {
		redirectErr(w, r, back, err)
		return
	}
	c := AuditSyslog{Address: strings.TrimSpace(r.FormValue("address")), Protocol: r.FormValue("protocol")}
	if c.Address == "" {
		c.Protocol = ""
	}
	if err := c.Validate(); err != nil {
		redirectErr(w, r, back, err)
		return
	}
	if err := s.store.SetSetting(r.Context(), settingAuditSyslog, c); err != nil {
		s.serverError(w, err)
		return
	}
	if s.syslog != nil {
		s.syslog.Configure(c)
	}
	s.audit(r, "settings.audit_syslog", "syslog %s %s", c.Protocol, c.Address)
	if c.Address != "" && s.syslog != nil {
		if err := s.syslog.Send(syslogLine(hostname(), AuditEntry{At: time.Now().UTC(), Action: "audit.test", Detail: "test message from the BackupZit console"})); err != nil {
			redirectErr(w, r, back, fmt.Errorf("saved, but the syslog server did not take the test message: %w", err))
			return
		}
	}
	redirectMsg(w, r, back, "Audit log export saved.")
}

func (s *Server) auditSyslogSettings(ctx context.Context) AuditSyslog {
	var c AuditSyslog
	if s.store != nil {
		_ = s.store.GetSetting(ctx, settingAuditSyslog, &c)
	}
	return c
}

func hostname() string {
	h, _ := os.Hostname()
	return h
}
