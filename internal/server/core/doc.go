// Package core is the service core (Dienst-Kern) of the console server:
// the single import source for the handler subpackages (the REST API
// today, the web console later), per docs/ARCHITEKTUR.md and decision
// D-11 of phase 05. Handler packages import this package instead of the
// server package, internal/repo or internal/backend; internal/archtest
// enforces that for internal/server/restapi.
//
// The Store type is the REST-facing contract: the data-transfer types
// below (Agent, Job, Run, Target, Summary, ...), the shared errors, the
// permission keys and the pure helpers the handlers need (missing-agent
// counting, upload counts, command-output redaction, RPO standing). The
// implementation behind Store is the existing server Store, adapted in
// internal/server: its methods and the domain types they return live in
// 77 files of that package, so moving the type itself would mean moving
// every one of them (and the templates and tests that hang on them) in
// one step. The server-side adapter converts between the server types
// and the DTOs here; the SQL and every write path stay in the server
// Store, used unchanged. Migrating the server Store type proper into
// this package is a follow-up extraction, not part of plan 05-07.
package core
