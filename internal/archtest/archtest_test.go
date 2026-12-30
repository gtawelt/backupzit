// Package archtest enforces the layering described in docs/ARCHITEKTUR.md.
//
// It reads the imports of every non-test Go file (all build tags, so the
// Windows, macOS and Linux files are all checked on any host) and fails when
// a package imports a higher layer or breaks one of the extra rules below.
// A new package has to be added to layerOf, which forces the author to decide
// where it belongs.
package archtest

import (
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"
)

// Layers, bottom to top. A package may import packages of its own layer or
// below, never above.
const (
	lFoundation = iota // no knowledge of backups: units, fsutil, tlsutil, ...
	lStorage           // backend (object store) and repo (repository format)
	lEngine            // archiver, restorer, imaging, diskimg, checker, ...
	lWorkload          // workload and hypervisor connectors, recovery, update
	lProtocol          // api (agent<->server wire protocol), anomaly
	lService           // agent and server: the two long-running services
	lFrontend          // cmd/*: CLI, web console host, tray, recovery GUI
)

var layerOf = map[string]int{
	"agentcap": lFoundation, "apierr": lFoundation, "design": lFoundation, "fsutil": lFoundation, "hardened": lFoundation,
	"hypinv": lFoundation, "launchd": lFoundation, "leftover": lFoundation,
	"localipc": lFoundation, "logfile": lFoundation, "macperm": lFoundation,
	"nbd": lFoundation, "netcfg": lFoundation, "tlsutil": lFoundation,
	"trayhide": lFoundation,
	"uicheck":  lFoundation, "uilang": lFoundation, "units": lFoundation,
	"vmlock": lFoundation, "vss": lFoundation, "winenc": lFoundation,
	"imaging/ntfsresize": lFoundation, "schedule": lFoundation, "cloudflare": lFoundation, "syslogsend": lFoundation, "totp": lFoundation, "samlcheck": lFoundation, "markdown": lFoundation, "uilang/uilangtest": lFoundation,
	"stagedir": lFoundation, "webauthn": lFoundation, "webauthn/webauthntest": lFoundation,
	"domain/agentstate": lFoundation, "domain/authz": lFoundation,
	"domain/readiness": lFoundation, "domain/rpo": lFoundation, "domain/runstate": lFoundation,

	"accesspkg": lStorage, "backend": lStorage, "repo": lStorage, "storagecfg": lStorage,
	"vmspec": lEngine,

	"apfssnap": lEngine, "archiver": lEngine, "checker": lEngine,
	"diskimg": lEngine, "imaging": lEngine, "instantnfs": lEngine,
	"restorer": lEngine, "runinfo": lEngine,

	"hyperv": lWorkload, "m365": lWorkload, "mssql": lWorkload,
	"mysqldb": lWorkload, "pgsql": lWorkload, "pve": lWorkload,
	"linuxrecovery": lWorkload, "recovery": lWorkload, "sysbackup": lWorkload, "update": lWorkload,
	"vmfs": lWorkload, "vmware": lWorkload,

	"api": lProtocol, "anomaly": lProtocol, "jobopts": lProtocol,

	"agent": lService, "server": lService, "server/scheduler": lService, "server/retention": lService, "server/auditchain": lService, "server/approvals": lService, "server/report": lService, "server/core": lService, "server/restapi": lService, "server/web": lService, "server/runs": lService, "server/targets": lService,

	// Test helpers and end-to-end tests may reach across layers.
	"testutil": -1, "testutil/roottest": -1, "e2e": -1,
}

// forbidden lists imports that are never allowed even where the layer rule
// would permit them. Key and values are package paths relative to the module
// ("internal/x", "cmd/y"); a trailing "/" matches a whole subtree.
var forbidden = map[string][]string{
	// The two services never know each other: they talk through internal/api.
	"internal/agent":  {"internal/server"},
	"internal/server": {"internal/agent", "internal/recovery"},
	// The REST handlers reach the data only through the service core
	// (D-11): no server (except the core itself), repo or backend imports.
	// The core itself never imports the server package.
	"internal/server/restapi": {"internal/server", "internal/repo", "internal/backend", "internal/agent"},
	"internal/server/web":     {"internal/server", "internal/repo", "internal/backend", "internal/agent"},
	"internal/server/core":    {"internal/server", "internal/repo", "internal/backend", "internal/agent"},
	// The recovery system runs from a minimal Windows PE image: it only
	// gets the engine, never the services, the wire protocol or connectors.
	"internal/recovery": {"internal/agent", "internal/server", "internal/api",
		"internal/hyperv", "internal/vmware", "internal/pve", "internal/vmfs",
		"internal/m365", "internal/mssql", "internal/mysqldb", "internal/pgsql",
		"internal/sysbackup"},
	"cmd/backupzit-recovery": {"internal/agent", "internal/server", "internal/api",
		"internal/hyperv", "internal/vmware", "internal/pve", "internal/vmfs",
		"internal/m365", "internal/mssql", "internal/mysqldb", "internal/pgsql",
		"internal/sysbackup"},
	// The Linux recovery frontend is also standalone: it may use the Linux
	// system engine, but never a console, agent protocol or local IPC.
	"internal/linuxrecovery":       {"internal/agent", "internal/server", "internal/api", "internal/localipc"},
	"cmd/backupzit-recovery-linux": {"internal/agent", "internal/server", "internal/api", "internal/localipc"},
	// Each front end only talks to its own service.
	"cmd/backupzit-server": {"internal/agent"},
	"cmd/backupzit-agent":  {"internal/server"},
	"cmd/backupzit-repo":   {"internal/agent", "internal/server", "internal/api", "internal/repo", "internal/archiver"},
	"cmd/backupzit-tray":   {"internal/agent", "internal/server", "internal/repo", "internal/archiver", "internal/backend"},
}

// cmdAllowed is the ratchet for the cmd/* thinness rule (docs/ARCHITEKTUR.md):
// a cmd package may import only the module-internal packages listed here.
// The start values are the measured import sets of 2026-12-16 (no red
// baseline); every extraction that moves logic out of a cmd package must
// remove the entries it makes unused, and a new import fails TestLayering.
var cmdAllowed = map[string][]string{
	"cmd/backupzit-agent":            {"internal/accesspkg", "internal/agent", "internal/api", "internal/archiver", "internal/backend", "internal/checker", "internal/hardened", "internal/hyperv", "internal/imaging", "internal/imaging/ntfsresize", "internal/launchd", "internal/leftover", "internal/localipc", "internal/logfile", "internal/mssql", "internal/mysqldb", "internal/nbd", "internal/pgsql", "internal/pve", "internal/recovery", "internal/repo", "internal/restorer", "internal/sysbackup", "internal/trayhide", "internal/uilang", "internal/units", "internal/vmfs", "internal/vmware"},
	"cmd/backupzit-recovery":         {"internal/accesspkg", "internal/design", "internal/imaging", "internal/recovery", "internal/repo", "internal/uilang", "internal/units", "internal/winenc"},
	"cmd/backupzit-recovery-linux":   {"internal/accesspkg", "internal/linuxrecovery", "internal/recovery", "internal/repo", "internal/restorer", "internal/sysbackup", "internal/uilang", "internal/units"},
	"cmd/backupzit-recovery-journal": {"internal/recovery"},
	"cmd/backupzit-repo":             {"internal/hardened", "internal/tlsutil", "internal/update"},
	"cmd/backupzit-server":           {"internal/backend", "internal/logfile", "internal/netcfg", "internal/repo", "internal/server", "internal/tlsutil", "internal/update"},
	"cmd/backupzit-tray":             {"internal/api", "internal/localipc", "internal/macperm", "internal/trayhide", "internal/units"},
	// The icon generator imports no internal package at all.
	"cmd/backupzit-tray/icons": {},
}

func moduleRoot(t *testing.T) (root, module string) {
	t.Helper()
	root, err := filepath.Abs("../..")
	if err != nil {
		t.Fatal(err)
	}
	b, err := os.ReadFile(filepath.Join(root, "go.mod"))
	if err != nil {
		t.Fatal(err)
	}
	for _, l := range strings.Split(string(b), "\n") {
		if strings.HasPrefix(l, "module ") {
			return root, strings.TrimSpace(strings.TrimPrefix(l, "module "))
		}
	}
	t.Fatal("no module line in go.mod")
	return
}

// imports returns, per package directory (relative, slash separated), the
// module-internal packages it imports.
func imports(t *testing.T, root, module string) map[string]map[string]bool {
	t.Helper()
	deps := map[string]map[string]bool{}
	for _, top := range []string{"cmd", "internal"} {
		err := filepath.WalkDir(filepath.Join(root, top), func(p string, d os.DirEntry, err error) error {
			if err != nil || d.IsDir() || !strings.HasSuffix(p, ".go") || strings.HasSuffix(p, "_test.go") {
				return err
			}
			rel, _ := filepath.Rel(root, filepath.Dir(p))
			pkg := filepath.ToSlash(rel)
			if deps[pkg] == nil {
				deps[pkg] = map[string]bool{}
			}
			f, err := parser.ParseFile(token.NewFileSet(), p, nil, parser.ImportsOnly)
			if err != nil {
				return err
			}
			for _, im := range f.Imports {
				s := strings.Trim(im.Path.Value, `"`)
				if strings.HasPrefix(s, module+"/") {
					deps[pkg][strings.TrimPrefix(s, module+"/")] = true
				}
			}
			return nil
		})
		if err != nil {
			t.Fatal(err)
		}
	}
	return deps
}

func matches(rule, pkg string) bool {
	return pkg == rule || strings.HasPrefix(pkg, rule+"/")
}

func TestLayering(t *testing.T) {
	root, module := moduleRoot(t)
	deps := imports(t, root, module)
	var pkgs []string
	for p := range deps {
		pkgs = append(pkgs, p)
	}
	sort.Strings(pkgs)

	layer := func(pkg string) (int, bool) {
		if strings.HasPrefix(pkg, "cmd/") {
			return lFrontend, true
		}
		l, ok := layerOf[strings.TrimPrefix(pkg, "internal/")]
		return l, ok
	}

	for _, pkg := range pkgs {
		l, ok := layer(pkg)
		if !ok {
			t.Errorf("%s has no layer: add it to layerOf in internal/archtest and describe it in docs/ARCHITEKTUR.md", pkg)
			continue
		}
		if strings.HasPrefix(pkg, "cmd/") {
			allowed, ok := cmdAllowed[pkg]
			if !ok {
				t.Errorf("%s has no cmdAllowed entry: add its current internal imports to cmdAllowed in internal/archtest and describe it in docs/ARCHITEKTUR.md", pkg)
			} else {
				allow := make(map[string]bool, len(allowed))
				for _, a := range allowed {
					allow[a] = true
					if !deps[pkg][a] {
						t.Errorf("%s: cmdAllowed lists %s, but it is no longer imported: remove the entry (ratchet) (see docs/ARCHITEKTUR.md)", pkg, a)
					}
				}
				for dep := range deps[pkg] {
					if !allow[dep] {
						t.Errorf("%s must not import %s: not in cmdAllowed (cmd/* is wiring only); move the logic behind an already allowed package or extend cmdAllowed deliberately (see docs/ARCHITEKTUR.md)", pkg, dep)
					}
				}
			}
		}
		for dep := range deps[pkg] {
			if l >= 0 {
				if dl, ok := layer(dep); ok && dl > l {
					t.Errorf("%s (layer %d) imports %s (layer %d): a package may only import its own layer or below", pkg, l, dep, dl)
				}
			}
			for rule, bad := range forbidden {
				if !matches(rule, pkg) {
					continue
				}
				for _, b := range bad {
					// The one allowed server import of a handler package is
					// the service core itself (D-11).
					if (pkg == "internal/server/restapi" || pkg == "internal/server/web") && b == "internal/server" && dep == "internal/server/core" {
						continue
					}
					if matches(b, dep) {
						t.Errorf("%s must not import %s (see docs/ARCHITEKTUR.md)", pkg, dep)
					}
				}
			}
		}
	}
	for pkg := range cmdAllowed {
		if _, ok := deps[pkg]; !ok {
			t.Errorf("cmdAllowed lists %s, but %s has no non-test Go files", pkg, pkg)
		}
	}
	for p, l := range layerOf {
		if l < 0 { // test-only packages
			continue
		}
		if _, ok := deps["internal/"+p]; !ok {
			t.Errorf("layerOf lists %s, but internal/%s has no non-test Go files", p, p)
		}
	}
}

// TestFileSizeReport reports the largest non-test Go files. It is a report
// only and never fails: a hard size cap would break on every upstream sync
// (see docs/ARCHITEKTUR.md). The listing is visible with go test -v.
func TestFileSizeReport(t *testing.T) {
	root, _ := moduleRoot(t)
	type fileSize struct {
		path  string
		lines int
	}
	var sizes []fileSize
	for _, top := range []string{"cmd", "internal"} {
		err := filepath.WalkDir(filepath.Join(root, top), func(p string, d os.DirEntry, err error) error {
			if err != nil || d.IsDir() || !strings.HasSuffix(p, ".go") || strings.HasSuffix(p, "_test.go") {
				return err
			}
			b, err := os.ReadFile(p)
			if err != nil {
				return err
			}
			rel, _ := filepath.Rel(root, p)
			sizes = append(sizes, fileSize{filepath.ToSlash(rel), strings.Count(string(b), "\n")})
			return nil
		})
		if err != nil {
			t.Logf("file size report: walk %s: %v", top, err)
		}
	}
	sort.Slice(sizes, func(i, j int) bool {
		if sizes[i].lines != sizes[j].lines {
			return sizes[i].lines > sizes[j].lines
		}
		return sizes[i].path < sizes[j].path
	})
	top := min(len(sizes), 20)
	t.Logf("largest non-test Go files (report only, no size cap):")
	for _, s := range sizes[:top] {
		t.Logf("%6d %s", s.lines, s.path)
	}
}
