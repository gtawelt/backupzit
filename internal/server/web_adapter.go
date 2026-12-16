package server

import (
	"net/http"

	"github.com/max-zit/backupzit/internal/server/core"
	"github.com/max-zit/backupzit/internal/server/web"
)

// Web wiring (plan 05-08): the network/VMware/update handlers live in
// internal/server/web and work over Deps callbacks; this adapter backs
// them with the existing server machinery (flash redirects with the
// unchanged signing key, audit, root helper) — sole behaviour source,
// no change. The old handler methods are thin wrappers delegating here.

func (s *Server) webDeps() web.Deps {
	return web.Deps{
		Store:         core.NewStore(coreBackend{s: s}),
		Audit:         s.audit,
		RedirectErr:   redirectErr,
		RedirectMsg:   redirectMsg,
		RedirectFlash: redirectFlash,
		ServerError:   s.serverError,
		Translate: func(r *http.Request, format string, args ...any) string {
			return requestLanguage(r).T(format, args...)
		},
		RequestHelper: s.requestHelper,
	}
}
