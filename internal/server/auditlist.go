package server

import (
	"context"
	"net/url"
	"strconv"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/max-zit/backupzit/internal/server/core"
)

const auditPageSize = 100
const auditMaxPages = 1000

// auditFilter is the database part of the audit-log filters. Empty strings
// mean "no restriction"; Until is exclusive.
type auditFilter struct {
	User, Action  string
	Since, Until  time.Time
	Limit, Offset int
	// Before keeps what follows this entry in the list (REST API paging).
	Before *core.Cursor
}

// auditQuery is the audit-log filter as the page shows it. Dates are days
// in the console's time zone; To includes its whole day.
type auditQuery struct {
	User, Action, From, To string
	Page                   int
}

func parseAuditQuery(v url.Values, loc *time.Location) (auditQuery, auditFilter) {
	var q auditQuery
	var f auditFilter
	q.User, f.User = v.Get("user"), v.Get("user")
	q.Action, f.Action = v.Get("action"), v.Get("action")
	if d, err := time.ParseInLocation("2006-01-02", v.Get("from"), loc); err == nil {
		q.From, f.Since = d.Format("2006-01-02"), d
	}
	if d, err := time.ParseInLocation("2006-01-02", v.Get("to"), loc); err == nil {
		q.To, f.Until = d.Format("2006-01-02"), d.AddDate(0, 0, 1)
	}
	q.Page = 1
	if p, err := strconv.Atoi(v.Get("page")); err == nil && p > 1 {
		q.Page = min(p, auditMaxPages)
	}
	f.Limit = auditPageSize + 1 // one more: is there an older page?
	f.Offset = (q.Page - 1) * auditPageSize
	return q, f
}

func (q auditQuery) Filtered() bool {
	return q.User != "" || q.Action != "" || q.From != "" || q.To != ""
}

func (q auditQuery) URL(page int) string {
	v := url.Values{}
	if q.User != "" {
		v.Set("user", q.User)
	}
	if q.Action != "" {
		v.Set("action", q.Action)
	}
	if q.From != "" {
		v.Set("from", q.From)
	}
	if q.To != "" {
		v.Set("to", q.To)
	}
	if page > 1 {
		v.Set("page", strconv.Itoa(page))
	}
	if len(v) == 0 {
		return "/audit"
	}
	return "/audit?" + v.Encode()
}

// ListAuditFiltered reads one bounded page of the audit log. The filter
// values are query parameters and never become SQL text.
func (s *Store) ListAuditFiltered(ctx context.Context, f auditFilter) ([]AuditEntry, error) {
	var since, until *time.Time
	if !f.Since.IsZero() {
		since = &f.Since
	}
	if !f.Until.IsZero() {
		until = &f.Until
	}
	beforeAt, beforeID := cursorArgs(f.Before)
	rows, err := s.db.Query(ctx, `SELECT id, at, username, action, detail, remote FROM audit_log
		WHERE ($1::timestamptz IS NULL OR at >= $1)
		  AND ($2::timestamptz IS NULL OR at < $2)
		  AND ($3 = '' OR username = $3)
		  AND ($4 = '' OR action = $4)
		  AND ($7::timestamptz IS NULL OR (at, id) < ($7::timestamptz, $8::bigint))
		ORDER BY at DESC, id DESC LIMIT $5 OFFSET $6`,
		since, until, f.User, f.Action, f.Limit, f.Offset, beforeAt, beforeID)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, func(r pgx.CollectableRow) (AuditEntry, error) {
		var a AuditEntry
		err := r.Scan(&a.ID, &a.At, &a.Username, &a.Action, &a.Detail, &a.Remote)
		return a, err
	})
}
