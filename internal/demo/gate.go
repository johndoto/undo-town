// Package demo runs the whole town in one container: Postgres, the recorder and
// the townsfolk as child processes under a small supervisor, behind a front door
// (the gate) that answers from the first moment, long before the town is live.
//
// Docker Compose doesn't need any of this. It is for Dockerfile.demo, where one
// image has to start by itself on a small machine and say when it is ready.
package demo

import (
	"fmt"
	"io"
	"net/http"
	"net/http/httputil"
	"net/url"
	"sync"
)

// Gate is the front door. Until the supervisor says the town is live it answers
// every request itself: 503 on /healthz with the reason, and a small "waking
// up" page everywhere else. After that it hands requests to the recorder.
type Gate struct {
	proxy *httputil.ReverseProxy

	mu    sync.Mutex
	ready bool
	why   string
}

// NewGate makes a gate in front of the recorder's page at backend.
func NewGate(backend *url.URL) *Gate {
	g := &Gate{why: "starting"}
	g.proxy = &httputil.ReverseProxy{
		Rewrite: func(r *httputil.ProxyRequest) {
			r.SetURL(backend)
			// The recorder only answers its own host names (127.0.0.1 and
			// localhost), so it must see the one the visitor asked for.
			r.Out.Host = r.In.Host
			r.SetXForwarded()
		},
		// Live streams are flushed as they come anyway (text/event-stream);
		// this keeps everything else from waiting in a buffer too.
		FlushInterval: -1,
		ErrorHandler: func(w http.ResponseWriter, r *http.Request, err error) {
			waking(w, "The recorder isn't answering just now.")
		},
	}
	return g
}

// SetReady tells the gate whether the town is live, and if not, why not.
func (g *Gate) SetReady(ok bool, why string) {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.ready, g.why = ok, why
}

func (g *Gate) state() (bool, string) {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.ready, g.why
}

func (g *Gate) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	ready, why := g.state()
	if r.URL.Path == "/healthz" {
		w.Header().Set("Content-Type", "text/plain; charset=utf-8")
		w.Header().Set("Cache-Control", "no-store")
		if !ready {
			w.WriteHeader(http.StatusServiceUnavailable)
			fmt.Fprintln(w, "not yet:", why)
			return
		}
		io.WriteString(w, "ok: the town is live\n")
		return
	}
	if !ready {
		waking(w, "")
		return
	}
	g.proxy.ServeHTTP(w, r)
}

// waking is the page a visitor sees while the town starts. It asks the browser
// to try again by itself.
func waking(w http.ResponseWriter, detail string) {
	h := w.Header()
	h.Set("Content-Type", "text/html; charset=utf-8")
	h.Set("Cache-Control", "no-store")
	h.Set("Retry-After", "1")
	h.Set("Content-Security-Policy", "default-src 'none'; style-src 'unsafe-inline'; frame-ancestors 'none'")
	w.WriteHeader(http.StatusServiceUnavailable)
	fmt.Fprintf(w, wakingPage, detail)
}

const wakingPage = `<!doctype html>
<html lang="en"><head><meta charset="utf-8"><meta http-equiv="refresh" content="1">
<meta name="viewport" content="width=device-width, initial-scale=1">
<title>Undo Town is waking up</title>
<style>
body { margin: 0; min-height: 100vh; display: grid; place-items: center; background: #33273a; color: #fbf3df;
  font: 18px/1.4 ui-rounded, "Segoe UI", system-ui, sans-serif; text-align: center; }
p { margin: .4em; } small { color: #cdbccb; font-size: 15px; }
</style></head>
<body><div><p>Undo Town is waking up&hellip;</p><p><small>The townsfolk are putting the kettle on. This page tries again by itself. %s</small></p></div></body></html>
`
