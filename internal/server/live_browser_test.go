package server

import (
	"context"
	"encoding/json"
	"fmt"
	"html"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"testing"
	"time"
)

// browser finds an installed Chrome, Chromium or Edge. The tests below run
// app.js in it without a window; without a browser they are skipped.
func browser(t *testing.T) string {
	for _, n := range []string{"google-chrome", "google-chrome-stable", "chromium", "chromium-browser", "chrome", "msedge"} {
		if p, err := exec.LookPath(n); err == nil {
			return p
		}
	}
	for _, dir := range []string{os.Getenv("ProgramFiles"), os.Getenv("ProgramFiles(x86)")} {
		for _, n := range []string{`Google\Chrome\Application\chrome.exe`, `Microsoft\Edge\Application\msedge.exe`} {
			if p := filepath.Join(dir, n); dir != "" {
				if _, err := os.Stat(p); err == nil {
					return p
				}
			}
		}
	}
	t.Skip("no Chrome, Chromium or Edge on this computer")
	return ""
}

// liveSite serves /page as a console page with the real app.js. The driver
// script runs in the page and reports through done(object).
type liveSite struct {
	*httptest.Server
	mu    sync.Mutex
	asked int      // questions of the live view so far
	marks []string // how each request for /page was marked
}

func newLiveSite(t *testing.T, driver string, page func(w http.ResponseWriter, r *http.Request, asked int)) *liveSite {
	js, err := os.ReadFile("static/app.js")
	if err != nil {
		t.Fatal(err)
	}
	s := &liveSite{}
	mux := http.NewServeMux()
	mux.HandleFunc("/static/app.js", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/javascript")
		w.Write(js)
	})
	mux.HandleFunc("/driver.js", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/javascript")
		fmt.Fprintf(w, `function done(o) { var p = document.createElement("pre"); p.id = "result"; p.textContent = JSON.stringify(o); document.body.appendChild(p); }
function after(s, f) { setTimeout(f, s * 1000); }
%s`, driver)
	})
	mux.HandleFunc("/page", func(w http.ResponseWriter, r *http.Request) {
		s.mu.Lock()
		mark := ""
		if r.Header.Get(liveHeader) != "" {
			mark = "header"
			s.asked++
		}
		if c, err := r.Cookie(autoRefreshCookie); err == nil && c.Value != "" {
			mark += "cookie"
		}
		s.marks = append(s.marks, mark)
		n := s.asked
		s.mu.Unlock()
		page(w, r, n)
	})
	mux.HandleFunc("/other", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/html")
		fmt.Fprint(w, `<!doctype html><title>x</title><pre id="result">{"other":true}</pre>`)
	})
	s.Server = httptest.NewServer(mux)
	t.Cleanup(s.Close)
	return s
}

func livePage(w http.ResponseWriter, version, body string) {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	fmt.Fprintf(w, `<!doctype html><html><head><title>x</title><script src="/static/app.js?v=%s" defer></script><script src="/driver.js" defer></script></head>
<body><div id="live" role="status"></div><main id="main" tabindex="-1">%s<div style="height:3000px"></div></main></body></html>`, version, body)
}

var resultRE = regexp.MustCompile(`(?s)<pre id="result">(.*?)</pre>`)

// run opens /page and returns what the driver reported. The browser's clock
// runs ahead while nothing loads, so half a minute of waiting takes a moment.
func (s *liveSite) run(t *testing.T) map[string]any {
	bin := browser(t)
	dir, err := os.MkdirTemp("", "bz-live-")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(dir) // best effort: a helper process may still hold it for a moment
	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	defer cancel()
	out, err := exec.CommandContext(ctx, bin, "--headless=new", "--disable-gpu", "--no-sandbox", "--no-first-run", "--disable-extensions",
		"--disable-background-networking", "--user-data-dir="+dir, "--window-size=1000,700", "--virtual-time-budget=120000", "--dump-dom", s.URL+"/page").Output()
	if err != nil {
		t.Fatalf("browser: %v", err)
	}
	m := resultRE.FindSubmatch(out)
	if m == nil {
		t.Fatalf("the page reported nothing:\n%s", out)
	}
	var v map[string]any
	if err := json.Unmarshal([]byte(html.UnescapeString(string(m[1]))), &v); err != nil {
		t.Fatalf("%v: %s", err, m[1])
	}
	return v
}

func liveRow(id int, status string) string {
	mark := "data-autorefresh"
	if status != "running" {
		mark = fmt.Sprintf(`data-live-say="Backup #%d: %s"`, id, status)
	}
	return fmt.Sprintf(`<tr data-key="run-%d" %s><td><a href="/runs/%d" id="a%d">%d</a></td><td><span class="badge %s">%s</span></td></tr>`, id, mark, id, id, id, status, status)
}

// While runs are going on, only what changed is replaced: the focus, the
// scroll position, open details and typed text stay, and a screen reader
// hears the end of each run, not the steps before. After an error the next
// question waits longer; when nothing runs any more, the questions end.
func TestLiveViewKeepsThePlace(t *testing.T) {
	body := func(rows, note string) string {
		return `<div data-live="runs">` + note + `<div class="panel"><details id="d"><summary>more</summary><input name="n" id="n" value="old"></details>
<div data-live="runtable"><table><tbody>
` + rows + `
</tbody></table></div><noscript><a href="">Refresh</a></noscript></div></div>`
	}
	s := newLiveSite(t, `
var times = [], spoken = [], ask = window.fetch;
window.fetch = function (u, o) { times.push(Math.round(performance.now() / 1000)); return ask.call(window, u, o); };
document.addEventListener("DOMContentLoaded", function () {
  var q = function (s) { return document.querySelector(s); };
  new MutationObserver(function () { spoken.push(q("#live").textContent); }).observe(q("#live"), { childList: true });
  q("#d").open = true; q("#n").value = "typed"; q("#a2").focus({ preventScroll: true }); window.scrollTo(0, 200);
  // What is in view, below the rows: it stays where it is on the screen.
  var seen = q("#main").lastElementChild, top = seen.getBoundingClientRect().top;
  var row = q("[data-key=run-2]"), link = q("#a2");
  after(60, function () {
    done({ rows: Array.prototype.map.call(document.querySelectorAll("tr"), function (r) { return r.textContent; }).join(" "),
      sameRow: row === q("[data-key=run-2]"), focus: document.activeElement === link, moved: Math.round(seen.getBoundingClientRect().top - top),
      open: q("#d").open, typed: q("#n").value, spoken: spoken, times: times, note: !!q(".callout") });
  });
});`, func(w http.ResponseWriter, _ *http.Request, asked int) {
		switch asked {
		case 0:
			livePage(w, "1", body(liveRow(2, "running")+"\n"+liveRow(1, "success"), ""))
		case 1:
			livePage(w, "1", body(liveRow(3, "running")+"\n"+liveRow(2, "running")+"\n"+liveRow(1, "success"), `<div class="callout">two</div>`))
		case 2:
			http.Error(w, "restarting", http.StatusServiceUnavailable)
		case 3:
			livePage(w, "1", body(liveRow(3, "running")+"\n"+liveRow(2, "failed"), ""))
		default:
			livePage(w, "1", body(liveRow(3, "success")+"\n"+liveRow(2, "failed"), ""))
		}
	})
	v := s.run(t)
	if v["rows"] != "3success 2failed" || v["note"] != false {
		t.Errorf("content after the last answer: %v", v)
	}
	if v["sameRow"] != true || v["focus"] != true || v["moved"] != 0.0 || v["open"] != true || v["typed"] != "typed" {
		t.Errorf("the place was lost: %v", v)
	}
	if got := fmt.Sprint(v["spoken"]); got != "[Backup #2: failed Backup #3: success]" {
		t.Errorf("spoken: %s", got)
	}
	times, _ := v["times"].([]any)
	if len(times) != 4 {
		t.Fatalf("questions at %v, want four", times)
	}
	gap := func(i int) float64 { return times[i].(float64) - times[i-1].(float64) }
	if gap(1) < 4 || gap(1) > 7 || gap(2) < 9 || gap(2) > 12 || gap(3) < 4 || gap(3) > 7 {
		t.Errorf("questions at %v, want 5 s apart and 10 s after the error", times)
	}
	if got := strings.Join(s.marks, ","); got != ",header,header,header,header" {
		t.Errorf("marks of the requests: %q", got)
	}
}

// The button that had the focus is gone with the end of the run: the focus
// goes on at the content, not at the top of the page.
func TestLiveViewFocusAfterTheButton(t *testing.T) {
	s := newLiveSite(t, `
document.addEventListener("DOMContentLoaded", function () {
  document.querySelector("#stop").focus();
  after(20, function () { done({ focus: document.activeElement.id, stop: !!document.querySelector("#stop") }); });
});`, func(w http.ResponseWriter, _ *http.Request, asked int) {
		if asked == 0 {
			livePage(w, "1", `<div data-live="run"><form method="post"><button id="stop">Stop</button></form><div class="panel" data-autorefresh>running</div></div>`)
			return
		}
		livePage(w, "1", `<div data-live="run"><div class="panel">success</div></div>`)
	})
	if v := s.run(t); v["focus"] != "main" || v["stop"] != false {
		t.Errorf("%v", v)
	}
}

// A tab in the background asks nothing and asks at once when it is shown.
func TestLiveViewRestsInTheBackground(t *testing.T) {
	s := newLiveSite(t, `
var n = 0, hidden = true, ask = window.fetch;
window.fetch = function (u, o) { n++; return ask.call(window, u, o); };
Object.defineProperty(document, "hidden", { get: function () { return hidden; } });
document.addEventListener("DOMContentLoaded", function () {
  after(40, function () {
    var before = n;
    hidden = false; document.dispatchEvent(new Event("visibilitychange"));
    after(1, function () { done({ before: before, after: n }); });
  });
});`, func(w http.ResponseWriter, _ *http.Request, _ int) {
		livePage(w, "1", `<div data-live="run"><div class="panel" data-autorefresh>running</div></div>`)
	})
	if v := s.run(t); v["before"] != 0.0 || v["after"] != 1.0 {
		t.Errorf("questions in the background and after: %v", v)
	}
}

// When another page answers (the sign-in page, the result of a test) or the
// console has a new version, the browser goes there once, marked as
// automatic.
func TestLiveViewGoesOn(t *testing.T) {
	for name, answer := range map[string]func(w http.ResponseWriter, r *http.Request){
		"redirect": func(w http.ResponseWriter, r *http.Request) { http.Redirect(w, r, "/other", http.StatusSeeOther) },
		"gone":     func(w http.ResponseWriter, r *http.Request) { http.NotFound(w, r) },
		"version": func(w http.ResponseWriter, _ *http.Request) {
			livePage(w, "2", `<div data-live="run"><div class="panel" data-autorefresh>running</div></div>`)
		},
	} {
		t.Run(name, func(t *testing.T) {
			s := newLiveSite(t, "", func(w http.ResponseWriter, r *http.Request, asked int) {
				switch {
				case asked == 0:
					livePage(w, "1", `<div data-live="run"><div class="panel" data-autorefresh>running</div></div>`)
				case r.Header.Get(liveHeader) != "":
					answer(w, r)
				default:
					http.Redirect(w, r, "/other", http.StatusSeeOther)
				}
			})
			if v := s.run(t); v["other"] != true {
				t.Errorf("%v", v)
			}
			if got := strings.Join(s.marks, ","); got != ",header,cookie" {
				t.Errorf("marks of the requests: %q", got)
			}
		})
	}
}
