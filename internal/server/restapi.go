package server

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"net"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/max-zit/backupzit/internal/apierr"
	"github.com/max-zit/backupzit/internal/server/restapi"
)

// REST API for scripts, RMM and monitoring tools:
//
//	Authorization: Bearer bzt_...
//
// Tokens belong to a user and carry a role no higher than the user's.

// APIToken is a user's API token (the secret is shown only at creation).
type APIToken struct {
	ID        int64
	UserID    int64
	Username  string
	Name      string
	Role      string
	CreatedAt time.Time
	LastUsed  *time.Time
	ExpiresAt *time.Time
	// CreateJobs: the token may create jobs from job templates (0.79); off
	// by default, set by an administrator.
	CreateJobs bool
	// Scope narrows the role: "" or scopeActions (tokenscope.go).
	Scope string
	// OwnerSeen is the owner's last sign-in. StopsAt and Stopped: the token
	// of a single sign-on user stops without a sign-in (tokenStops).
	OwnerSeen   time.Time
	ownerSource string
	StopsAt     *time.Time
	Stopped     bool
}

func (t APIToken) RoleName() string {
	if t.Scope == scopeActions {
		return "Actions for FullZit"
	}
	return roleTitle(t.Role)
}

func (t APIToken) Expired() bool { return t.ExpiresAt != nil && time.Now().After(*t.ExpiresAt) }

var roleRank = map[string]int{"viewer": 1, "restore": 2, "operator": 3, "admin": 4}

// maxDirectoryTokenDays is the longest expiry of an API token of an LDAP or
// single sign-on user.
const maxDirectoryTokenDays = 365

func (s *Store) CreateAPIToken(ctx context.Context, owner User, name, role string, days int) (string, error) {
	return s.createAPIToken(ctx, owner, name, role, days, "", false)
}

// createAPIToken makes a token; createJobs lets it create jobs from job
// templates (the caller checks that an administrator asked for it).
func (s *Store) createAPIToken(ctx context.Context, owner User, name, role string, days int, scope string, createJobs bool) (string, error) {
	name = strings.TrimSpace(name)
	if name == "" || len(name) > 100 {
		return "", errors.New("give the token a name (e.g. the tool that uses it)")
	}
	if _, ok := roleByKey(role); !ok {
		return "", errors.New("choose a role")
	}
	if roleRank[role] > roleRank[owner.Role] {
		return "", errors.New("a token cannot have more rights than your own role")
	}
	if days < 0 || days > 3650 {
		return "", errors.New("expiry must be 0 (never) to 3650 days")
	}
	if (owner.Source == "ldap" || owner.Source == "sso") && (days == 0 || days > maxDirectoryTokenDays) {
		// Directory and single sign-on accounts are not checked against
		// the directory when a token is used: the token must end by itself.
		return "", fmt.Errorf("tokens of directory (LDAP) and single sign-on users must expire within %d days", maxDirectoryTokenDays)
	}
	var exp *time.Time
	if days > 0 {
		t := time.Now().AddDate(0, 0, days)
		exp = &t
	}
	tok := "bzt_" + randomToken(30)
	_, err := s.db.Exec(ctx, `INSERT INTO api_tokens(user_id, name, token_hash, role, expires_at, may_create_jobs, scope) VALUES($1,$2,$3,$4,$5,$6,$7)`,
		owner.ID, name, hashToken(tok), role, exp, createJobs, scope)
	return tok, err
}

func (s *Store) ListAPITokens(ctx context.Context, userID int64) ([]APIToken, error) {
	rows, err := s.db.Query(ctx, `SELECT t.id, t.user_id, u.username, t.name, t.role, t.created_at, t.last_used_at, t.expires_at, t.may_create_jobs, t.scope, u.source, GREATEST(u.last_login_at, u.created_at)
		FROM api_tokens t JOIN users u ON u.id=t.user_id WHERE ($1::bigint=0 OR t.user_id=$1) ORDER BY t.created_at DESC`, userID)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, func(r pgx.CollectableRow) (APIToken, error) {
		var t APIToken
		err := r.Scan(&t.ID, &t.UserID, &t.Username, &t.Name, &t.Role, &t.CreatedAt, &t.LastUsed, &t.ExpiresAt, &t.CreateJobs, &t.Scope, &t.ownerSource, &t.OwnerSeen)
		return t, err
	})
}

func (s *Store) DeleteAPIToken(ctx context.Context, id, userID int64) error {
	tx, err := s.db.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	if err := lockConnections(ctx, tx); err != nil {
		return err
	}
	ct, err := tx.Exec(ctx, `DELETE FROM api_tokens WHERE id=$1 AND ($2::bigint=0 OR user_id=$2)`, id, userID)
	if err != nil {
		return err
	}
	if ct.RowsAffected() == 0 {
		return ErrNotFound
	}
	if err := deleteOrphanTokens(ctx, tx); err != nil {
		return err
	}
	return tx.Commit(ctx)
}

// apiCaller is the token of an API request: its ID, the owner's own user
// name and whether it may create jobs from templates.
type apiCaller struct {
	TokenID    int64
	Owner      string
	CreateJobs bool
	// Scope narrows the token (tokenscope.go).
	Scope string
	// Actions: the scope is scopeActions and the owner may use it.
	Actions bool
	// ConnectionID: the token belongs to a FullZit connection (connect.go).
	ConnectionID *int64
	// RestoreFiles, RestoreOther and RestoreAsk: filerestoreapi.go.
	RestoreFiles, RestoreOther, RestoreAsk bool
}

// tokenUser authenticates an API token; the returned user carries the
// token's role.
func (s *Store) tokenUser(ctx context.Context, token string) (User, string, apiCaller, error) {
	if !strings.HasPrefix(token, "bzt_") {
		return User{}, "", apiCaller{}, ErrNotFound
	}
	var role, name string
	var c apiCaller
	u, err := scanUserWith(s.db.QueryRow(ctx, `UPDATE api_tokens t SET last_used_at=now() FROM users u
		WHERE u.id=t.user_id AND t.token_hash=$1 AND NOT u.disabled AND (t.expires_at IS NULL OR t.expires_at > now())
		AND (t.connection_id IS NULL OR u.role='admin' AND EXISTS (SELECT 1 FROM fullzit_connections c WHERE c.id=t.connection_id))
		RETURNING `+prefixed("u.", userCols)+`, t.role, t.name, t.id, t.may_create_jobs, t.scope, t.connection_id, t.restore_files, t.restore_other, t.restore_ask`, hashToken(token)),
		&role, &name, &c.TokenID, &c.CreateJobs, &c.Scope, &c.ConnectionID, &c.RestoreFiles, &c.RestoreOther, &c.RestoreAsk)
	if err != nil {
		return User{}, "", apiCaller{}, err
	}
	c.Owner = u.Username
	// Letting a token create jobs is an administrator's choice: it holds
	// only while the owner still is one.
	c.CreateJobs = c.CreateJobs && roleCan(u.Role, PermUsers)
	c.RestoreFiles = c.RestoreFiles && c.ConnectionID != nil && roleCan(u.Role, PermUsers)
	c.RestoreOther = c.RestoreOther && c.RestoreFiles
	// The token's role, but never more than the user currently has.
	if roleRank[role] < roleRank[u.Role] {
		u.Role = role
	}
	return u, fmt.Sprintf("%s (token %q)", u.Username, name), c, nil
}

func prefixed(p, cols string) string {
	parts := strings.Split(cols, ",")
	for i, c := range parts {
		parts[i] = p + strings.TrimSpace(c)
	}
	return strings.Join(parts, ", ")
}

func scanUserWith(r pgx.Row, extra ...any) (User, error) {
	var u User
	dest := append([]any{&u.ID, &u.Username, &u.DisplayName, &u.Email, &u.Role, &u.Source, &u.Disabled, &u.LastLogin, &u.CreatedAt, &u.TwoFactor}, extra...)
	return u, notFound(r.Scan(dest...))
}

// ---- HTTP

type apiHandler func(w http.ResponseWriter, r *http.Request) (any, error)

type apiError struct {
	code int
	msg  string
	// extra: more fields next to "error", for an answer the client can
	// recover from (the job that already exists); nil for most errors.
	extra map[string]any
	// cause is the error msg came from, if any (see dbFailure).
	cause error
}

func (e apiError) Error() string { return e.msg }
func (e apiError) Unwrap() error { return e.cause }

// dbFailure reports whether err comes from the database or a cut-off
// request rather than from a rule of the console: its text belongs in the
// log, not in an answer.
func dbFailure(err error) bool {
	var pe *pgconn.PgError
	var ce *pgconn.ConnectError
	var ne net.Error
	return errors.As(err, &pe) || errors.As(err, &ce) || errors.As(err, &ne) ||
		errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) || errors.Is(err, io.ErrUnexpectedEOF)
}

// unstorableText reports whether the database refused a text of the
// request: PostgreSQL stores no NUL character.
func unstorableText(err error) bool {
	var pe *pgconn.PgError
	return errors.As(err, &pe) && (pe.Code == "22021" || pe.Code == "22P05")
}

func apiErr(code int, format string, a ...any) error {
	return apiError{code: code, msg: fmt.Sprintf(format, a...)}
}

// writeRESTError writes an error of the REST API: {"error", "code"}, or the
// standard problem body for a client that asks for it. The fields of extra
// come on top and never replace those.
func writeRESTError(w http.ResponseWriter, r *http.Request, code int, msg string, extra map[string]any) {
	out := map[string]any{}
	maps.Copy(out, extra)
	w.Header().Add("Vary", "Accept")
	if !apierr.WantsProblem(r.Header.Get("Accept")) {
		for k, v := range apierr.Body(code, msg) {
			out[k] = v
		}
		writeJSON(w, code, out)
		return
	}
	maps.Copy(out, apierr.Problem(code, msg))
	w.Header().Set("Content-Type", apierr.ProblemType)
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(out)
}

// api authenticates a token and checks perm; responses are JSON.
func (s *Server) api(perm Perm, h apiHandler) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		if wait := s.guard.Blocked(r, ""); wait > 0 {
			w.Header().Set("Retry-After", strconv.Itoa(int(wait.Seconds())+1))
			writeRESTError(w, r, http.StatusTooManyRequests, "too many failed sign-ins from this address", nil)
			return
		}
		token, _ := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
		u, who, caller, err := s.store.tokenUser(r.Context(), strings.TrimSpace(token))
		if err != nil {
			s.guard.Fail(r, "", "API token sign-ins")
			time.Sleep(300 * time.Millisecond)
			writeRESTError(w, r, http.StatusUnauthorized, "missing, invalid or expired API token", nil)
			return
		}
		if err := s.ssoTokenStopped(r.Context(), u); err != nil {
			// The token itself is right: not a failed sign-in, which would
			// block the address of the tool that uses it.
			writeRESTError(w, r, http.StatusUnauthorized, err.Error(), nil)
			return
		}
		if u.Source == "ldap" {
			// Not a sign-in: the directory decides whether the account
			// still exists and which role it has now (B8).
			role, err := s.checkLDAPToken(r.Context(), u)
			if err != nil {
				writeRESTError(w, r, http.StatusUnauthorized, err.Error(), nil)
				return
			}
			if caller.ConnectionID != nil && !roleCan(role, PermUsers) {
				// A FullZit connection ends with its approver's role.
				writeRESTError(w, r, http.StatusUnauthorized, "the administrator who allowed this connection no longer is one", nil)
				return
			}
			if roleRank[role] < roleRank[u.Role] {
				u.Role = role
			}
			// The directory's role, not the last sign-in's, decides
			// whether the owner still is an administrator.
			caller.CreateJobs = caller.CreateJobs && roleCan(role, PermUsers)
			caller.RestoreFiles = caller.RestoreFiles && roleCan(role, PermUsers)
		}
		if s.tokenNeeds2FA(r.Context(), u) {
			writeRESTError(w, r, http.StatusForbidden, "two-factor authentication is required for this account: set it up in the console first", nil)
			return
		}
		caller.Actions = caller.Scope == scopeActions && roleCan(u.Role, PermJobs)
		u, ok := scopedUser(u, caller, perm, r)
		if !ok {
			writeRESTError(w, r, http.StatusForbidden, "this token may only read, and run, test, check, enable and disable jobs", nil)
			return
		}
		if !u.Can(string(perm)) {
			writeRESTError(w, r, http.StatusForbidden, "the token's role does not allow this", nil)
			return
		}
		u.Username = who
		ctx := context.WithValue(r.Context(), userCtxKey, &u)
		r = r.WithContext(context.WithValue(ctx, apiCallerKey, caller))
		v, err := h(w, r)
		if err != nil {
			var ae apiError
			switch {
			case unstorableText(err):
				writeRESTError(w, r, http.StatusBadRequest, "the request contains a character that cannot be stored", nil)
			case dbFailure(err):
				s.log.Error("api", "path", r.URL.Path, "err", err)
				writeRESTError(w, r, http.StatusInternalServerError, "internal error", nil)
			case errors.As(err, &ae):
				writeRESTError(w, r, ae.code, ae.msg, ae.extra)
			case errors.Is(err, ErrNotFound):
				writeRESTError(w, r, http.StatusNotFound, "not found", nil)
			case errors.Is(err, ErrRunActive):
				writeRESTError(w, r, http.StatusConflict, "a run of this job is already queued or running", nil)
			default:
				s.log.Error("api", "path", r.URL.Path, "err", err)
				writeRESTError(w, r, http.StatusInternalServerError, "internal error", nil)
			}
			return
		}
		if _, done := v.(answered); done {
			return
		}
		code := http.StatusOK
		if r.Method == http.MethodPost {
			code = http.StatusAccepted
		}
		writeJSON(w, code, v)
	}
}

// JSON shapes (stable field names, independent of internal structs).

type apiRun struct {
	ID   int64  `json:"id"`
	Kind string `json:"kind"`
	// Category groups the kinds: backup, restore_test, check, restore or
	// other (0.79).
	Category   string          `json:"category"`
	Status     string          `json:"status"`
	Trigger    string          `json:"trigger"`
	AgentID    int64           `json:"agent_id"`
	Agent      string          `json:"agent"`
	JobID      *int64          `json:"job_id"`
	Job        string          `json:"job"`
	QueuedAt   time.Time       `json:"queued_at"`
	StartedAt  *time.Time      `json:"started_at"`
	FinishedAt *time.Time      `json:"finished_at"`
	DurationS  int             `json:"duration_s"`
	Snapshot   string          `json:"snapshot,omitempty"`
	Message    string          `json:"message,omitempty"`
	Errors     []string        `json:"errors,omitempty"`
	Stats      json.RawMessage `json:"stats,omitempty"`
	Suspicious string          `json:"suspicious,omitempty"`
	Expired    bool            `json:"expired"`
	// Commands: outcome and output of the commands before and after a backup.
	Commands json.RawMessage `json:"commands,omitempty"`
	// RestoredTo is the folder a restore over the API made (0.84).
	RestoredTo string `json:"restored_to,omitempty"`
	// Progress of a running run, once its agent reports it (0.72).
	Progress *apiProgress `json:"progress,omitempty"`
}

// apiProgress is how far a running run is: the same figures as the run page.
type apiProgress struct {
	Stage string `json:"stage"`
	// Unit is what done and total count: bytes, or packs for a data check
	// or repair; total is left out while not known.
	Unit    string `json:"unit"`
	Done    uint64 `json:"done"`
	Total   uint64 `json:"total,omitempty"`
	Percent *int   `json:"percent,omitempty"`
	// Estimated: percent and seconds_left of a file backup are estimated
	// from its previous backup.
	Estimated bool `json:"estimated,omitempty"`
	// Count is the files done so far (items for Microsoft 365, count_unit).
	Count     uint64 `json:"count,omitempty"`
	CountUnit string `json:"count_unit,omitempty"`
	// SpeedPerS is unit per second over the last minutes.
	SpeedPerS   uint64 `json:"speed_per_s,omitempty"`
	SecondsLeft *int64 `json:"seconds_left,omitempty"`
	// Step is the agent's own step name ("locks", "copy-plan", "copy") with
	// its count; vm, vms_done and vms_total for VM backups.
	Step      string `json:"step,omitempty"`
	StepDone  uint64 `json:"step_done,omitempty"`
	StepTotal uint64 `json:"step_total,omitempty"`
	VM        string `json:"vm,omitempty"`
	VMsDone   int    `json:"vms_done,omitempty"`
	VMsTotal  int    `json:"vms_total,omitempty"`
	// StalledMinutes: a copy has moved no data for this long while its
	// agent still reports.
	StalledMinutes int       `json:"stalled_minutes,omitempty"`
	ReportedAt     time.Time `json:"reported_at"`
}

// apiProgressOf is the progress of a running run for the REST API, nil
// while there is none.
func (s *Server) apiProgressOf(ctx context.Context, r Run) *apiProgress {
	f, ok := s.progressFigures(ctx, r)
	if !ok {
		return nil
	}
	p := &apiProgress{Stage: f.Stage, Unit: f.Unit, Done: f.Done, Total: f.Total, Estimated: f.Estimated,
		Count: f.Count, Step: f.Step, StepDone: f.StepDone, StepTotal: f.StepTotal,
		VM: f.VM, VMsDone: f.VMsDone, VMsTotal: f.VMsTotal, StalledMinutes: int(f.Stalled.Minutes()), ReportedAt: f.Reported}
	if f.Count > 0 {
		p.CountUnit = f.CountUnit
	}
	if f.Percent >= 0 {
		pc := f.Percent
		p.Percent = &pc
	}
	if f.Rate > 0 {
		p.SpeedPerS = uint64(f.Rate)
	}
	if f.HasLeft {
		left := int64(f.Left.Seconds())
		p.SecondsLeft = &left
	}
	return p
}

// toAPIRunJSON is a run for the REST API; without withCommands (a token
// whose role may not see the commands) without their output (S22).
func toAPIRunJSON(r Run, withCommands bool) apiRun {
	if !withCommands {
		r = r.withoutCommandOutput()
	}
	return apiRun{ID: r.ID, Kind: r.Kind, RestoredTo: r.RestoredTo(), Category: runCategory(r.Kind), Status: r.Status, Trigger: r.Trigger, AgentID: r.AgentID, Agent: r.Hostname,
		JobID: r.JobID, Job: deref(r.JobName), QueuedAt: r.QueuedAt, StartedAt: r.StartedAt, FinishedAt: r.FinishedAt,
		DurationS: int(r.Duration().Seconds()), Snapshot: r.SnapshotID, Message: r.Message, Errors: r.Errors,
		Stats: r.Stats, Suspicious: r.Anomaly, Expired: r.Expired, Commands: r.Commands}
}

// registerAPI wires the REST routes: the handlers live in
// internal/server/restapi and work only through the service core
// (see restapi_adapter.go); this stays the central registration.
func (s *Server) registerAPI(mux *http.ServeMux) {
	mux.HandleFunc("GET /api/v1/zit/info", s.handleZitInfo)
	mux.HandleFunc("GET /api/v1/connect", s.handleConnectVersion)
	mux.HandleFunc("POST /api/v1/connect/token", s.handleConnectToken)
	mux.HandleFunc("DELETE /api/v1/connect", s.api(PermView, s.handleConnectEnd))
	restapi.Register(mux, s.restapiDeps())
	s.registerAPIJobTemplates(mux)
	s.registerAPIFiles(mux)
}

// ---- token management pages (My account)

func (s *Server) handleTokenCreate(w http.ResponseWriter, r *http.Request, user string) {
	me := currentUser(r)
	// A lasting token is like a new sign-in: a stolen session must not
	// mint one (same confirmation as creating a user).
	if err := s.confirmAdmin(r); err != nil {
		redirectErr(w, r, "/account#tokens", err)
		return
	}
	// A token must not get around required two-factor authentication
	// (security review B2): set it up first.
	if !me.TwoFactor && s.sessionSettings(r.Context()).mustUse2FA(me) {
		redirectErr(w, r, "/account/2fa", errors.New("set up two-factor authentication first: it is required for your account"))
		return
	}
	// Creating jobs from templates (0.79) is an administrator's choice, for
	// a token whose role manages jobs; confirmed above with the token.
	createJobs := r.FormValue("create_jobs") == "on"
	if createJobs && !me.Can(string(PermUsers)) {
		redirectErr(w, r, "/account#tokens", errors.New("only an administrator can let a token create jobs"))
		return
	}
	role, scope := r.FormValue("role"), ""
	if role == roleChoiceActions {
		role, scope = "operator", scopeActions
	}
	if createJobs && !roleCan(role, PermJobs) {
		redirectErr(w, r, "/account#tokens", errors.New("a token that creates jobs needs the operator or administrator role"))
		return
	}
	// A value that is not a number must not become 0, "never expires".
	days, err := strconv.Atoi(strings.TrimSpace(r.FormValue("days")))
	if err != nil {
		redirectErr(w, r, "/account#tokens", errors.New("enter after how many days the token expires (0 = never)"))
		return
	}
	tok, err := s.store.createAPIToken(r.Context(), *me, r.FormValue("name"), role, days, scope, createJobs)
	if err != nil {
		redirectErr(w, r, "/account#tokens", err)
		return
	}
	note := ""
	if scope != "" {
		note = ", only " + scope
	}
	if createJobs {
		note += ", may create jobs from templates"
	}
	s.audit(r, "api_token.create", "%q, role %s%s", r.FormValue("name"), role, note)
	s.renderAccount(w, r, user, tok)
}

func (s *Server) handleTokenDelete(w http.ResponseWriter, r *http.Request, _ string) {
	me := currentUser(r)
	id, _ := pathID(r)
	owner := me.ID
	if me.Can(string(PermUsers)) {
		owner = 0 // administrators may revoke any token
	}
	if err := s.store.DeleteAPIToken(r.Context(), id, owner); err != nil {
		redirectErr(w, r, "/account#tokens", errors.New("token not found"))
		return
	}
	s.audit(r, "api_token.delete", "token %d", id)
	back := "/account#tokens"
	if strings.HasPrefix(r.FormValue("back"), "/users") {
		back = "/users"
	}
	redirectMsg(w, r, back, "API token revoked.")
}

// tokenNeeds2FA reports a token of an account that must use two-factor
// authentication but has not set it up (B2): such tokens answer 403 until it
// is set up. The account's own role decides, not the token's.
func (s *Server) tokenNeeds2FA(ctx context.Context, u User) bool {
	if u.TwoFactor {
		return false
	}
	set := s.sessionSettings(ctx)
	if set.Require2FA == "" {
		return false
	}
	acct := u
	if err := s.store.db.QueryRow(ctx, `SELECT role FROM users WHERE id=$1`, u.ID).Scan(&acct.Role); err != nil {
		return true // unknown: refuse rather than let the token through
	}
	return set.mustUse2FA(&acct)
}
