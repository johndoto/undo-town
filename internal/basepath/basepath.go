// Package basepath lets the town live under a path such as /undo-town/ on a
// bigger website, as well as at /.
//
// Only the server knows the base. The pages ask for everything with relative
// URLs ("api/state", not "/api/state"), so the browser puts the base in front
// by itself: from /undo-town/ the page's "api/state" is /undo-town/api/state.
// The server takes the base off again before it looks for a route, so the
// routes stay the same as at /.
package basepath

import (
	"fmt"
	"net/http"
	"net/url"
	"strings"
)

// Parse reads a base path such as /undo-town/ (BASE_PATH). Empty means /. A
// missing first or last slash is added. Only plain names may be in it (letters,
// digits and - . _ ~), because the base is compared as it is sent, unescaped.
func Parse(v string) (string, error) {
	v = strings.TrimSpace(v)
	if v == "" || v == "/" {
		return "/", nil
	}
	name := strings.Trim(v, "/")
	for _, part := range strings.Split(name, "/") {
		if part == "" || part == "." || part == ".." || strings.Trim(part, "abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789-._~") != "" {
			return "", fmt.Errorf("BASE_PATH should be a path such as /undo-town/, made of letters, digits and - . _ ~, not %q", v)
		}
	}
	return "/" + name + "/", nil
}

// Under serves h under base (from Parse): base is taken off the path, so h
// sees /api/state for /undo-town/api/state. Paths outside the base are 404.
// The base without its last slash is sent on to the base, with a relative
// redirect, so it comes out right behind any proxy.
func Under(base string, h http.Handler) http.Handler {
	if base == "/" {
		return h
	}
	bare := strings.TrimSuffix(base, "/")
	last := bare[strings.LastIndex(bare, "/")+1:]
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		path := r.URL.Path
		if path == bare {
			to := last + "/"
			if r.URL.RawQuery != "" {
				to += "?" + r.URL.RawQuery
			}
			w.Header().Set("Location", to)
			w.WriteHeader(http.StatusPermanentRedirect)
			return
		}
		rest, ok := strings.CutPrefix(path, bare)
		if !ok || !strings.HasPrefix(rest, "/") {
			http.NotFound(w, r)
			return
		}
		r2 := new(http.Request)
		*r2 = *r
		r2.URL = new(url.URL)
		*r2.URL = *r.URL
		r2.URL.Path = rest
		// The base has nothing to escape (see Parse), so the escaped path
		// starts with it too.
		r2.URL.RawPath = strings.TrimPrefix(r.URL.RawPath, bare)
		h.ServeHTTP(w, r2)
	})
}
