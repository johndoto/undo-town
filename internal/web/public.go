package web

import (
	"fmt"
	"io"
	"math"
	"net/http"
	"net/netip"
	"strconv"
	"strings"
	"sync"
	"time"
)

// Public mode is for running the town on the open internet, as the public demo
// (see Dockerfile.demo and the README). It is off unless PUBLIC_MODE says so,
// and then everything behaves as it always did: answering only on localhost,
// with /metrics, every disaster and no limits.
//
// Switched on, the town answers any host name, because a website sits in front
// of it, and these rules keep one visitor from spoiling it for everybody else
// or from making a small machine fall over:
//
//   - Cross-origin POSTs are still refused, exactly as in local mode.
//   - /metrics isn't served. It is for the person running the town.
//   - A disaster, undo or restore may change at most MaxRows rows.
//   - Every POST is rate-limited, per visitor and for everybody together.
//   - Requests have a size limit, for the URL, the headers and the body.
//   - Only so many live streams may be open, and a stream is closed after
//     StreamIdle. The page opens a new one at once if somebody is using it,
//     and otherwise waits until somebody does.
//   - The page isn't told how to reach psql: nobody outside can.
//
// No endpoint runs SQL from the caller in either mode: the disasters are
// presets picked by id, and undo and restore only take record numbers, table
// names they look up in the history, and key values that are sent as
// parameters.
type Public struct {
	On bool
	// BehindProxy says that a proxy we trust (Cloudflare) is in front and puts
	// the visitor's address in CF-Connecting-IP. Without it that header is
	// ignored, since anybody can send it.
	BehindProxy bool

	MaxRows    int           // most rows one disaster, undo or restore may change
	MaxStreams int64         // live streams open at once, for everybody
	StreamIdle time.Duration // a live stream is closed after this long
	IdlePause  time.Duration // the townsfolk doze off after this long with no stream open (0: never). See idle.go.
	PerClient  Rate          // POSTs from one visitor
	Overall    Rate          // POSTs from everybody together
	MaxBody    int64         // bytes in a request body. The page never sends one.
	MaxURL     int           // bytes in the path and query
	MaxHeader  int           // bytes in the request headers (see newServer)
}

// Rate lets Burst requests through at once, and then one every Every.
type Rate struct {
	Burst int
	Every time.Duration
}

// PublicDefaults are the limits of the public demo. A visitor can strike a
// disaster and undo it every few seconds; together, visitors can do about
// as much as a quarter of a CPU keeps up with (see bench/results/demo.md).
// 2,000 rows is several times the whole town, and as many as the live
// stream sends in one piece.
func PublicDefaults() Public {
	return Public{
		On:         true,
		MaxRows:    maxChanges,
		MaxStreams: 50,
		StreamIdle: 10 * time.Minute,
		IdlePause:  time.Minute,
		PerClient:  Rate{Burst: 8, Every: 2 * time.Second},
		Overall:    Rate{Burst: 30, Every: 250 * time.Millisecond},
		MaxBody:    1 << 10,
		MaxURL:     2 << 10,
		MaxHeader:  8 << 10,
	}
}

// PublicFromEnv reads PUBLIC_MODE and BEHIND_PROXY, which take the usual true
// and false words (1, true, 0, false...). Unset means false. In public mode,
// STREAM_IDLE (such as 10m) may say how long a live stream lasts, and
// IDLE_PAUSE (such as 1m, or 0 for never) how long the townsfolk go on with no
// page open before they doze off.
func PublicFromEnv(getenv func(string) string) (Public, error) {
	flag := func(name string) (bool, error) {
		v := strings.TrimSpace(getenv(name))
		if v == "" {
			return false, nil
		}
		b, err := strconv.ParseBool(v)
		if err != nil {
			return false, fmt.Errorf("%s should be true or false, not %q", name, v)
		}
		return b, nil
	}
	on, err := flag("PUBLIC_MODE")
	if err != nil {
		return Public{}, err
	}
	behind, err := flag("BEHIND_PROXY")
	if err != nil {
		return Public{}, err
	}
	if !on {
		return Public{BehindProxy: behind}, nil
	}
	p := PublicDefaults()
	p.BehindProxy = behind
	if v := strings.TrimSpace(getenv("STREAM_IDLE")); v != "" {
		d, err := time.ParseDuration(v)
		if err != nil || d < time.Second {
			return Public{}, fmt.Errorf("STREAM_IDLE should be a time such as 10m or 30s, not %q", v)
		}
		p.StreamIdle = d
	}
	if v := strings.TrimSpace(getenv("IDLE_PAUSE")); v != "" {
		d, err := time.ParseDuration(v)
		if v == "0" {
			d, err = 0, nil
		}
		if err != nil || d < 0 || (d > 0 && d < time.Second) {
			return Public{}, fmt.Errorf("IDLE_PAUSE should be a time such as 1m or 20s, or 0 for never, not %q", v)
		}
		p.IdlePause = d
	}
	return p, nil
}

// client names the visitor a request came from, for the rate limits.
//
// Behind a trusted proxy that is CF-Connecting-IP. Otherwise it is the address
// the request came from, unless that is this machine: then it came through the
// demo's front door (internal/demo), which says in X-Forwarded-For who it was
// passing on. It sets that header itself and drops whatever the visitor sent,
// and the last address in it is the one it saw. IPv6 visitors are counted by
// their /64, which is what one household or server usually gets.
func (p Public) client(r *http.Request) string {
	if p.BehindProxy {
		if a, err := netip.ParseAddr(strings.TrimSpace(r.Header.Get("CF-Connecting-IP"))); err == nil {
			return addrKey(a)
		}
	}
	peer, err := netip.ParseAddrPort(r.RemoteAddr)
	if err != nil {
		return r.RemoteAddr
	}
	if peer.Addr().IsLoopback() {
		if list := r.Header.Values("X-Forwarded-For"); len(list) > 0 {
			hops := strings.Split(list[len(list)-1], ",")
			if a, err := netip.ParseAddr(strings.TrimSpace(hops[len(hops)-1])); err == nil {
				return addrKey(a)
			}
		}
	}
	return addrKey(peer.Addr())
}

func addrKey(a netip.Addr) string {
	a = a.Unmap().WithZone("")
	if a.Is6() {
		p, _ := a.Prefix(64)
		return p.String()
	}
	return a.String()
}

// limiter is two token buckets: one per visitor, and one for everybody.
type limiter struct {
	per, all Rate
	now      func() time.Time
	most     int // visitors remembered at once

	mu      sync.Mutex
	clients map[string]*bucket
	overall bucket
}

type bucket struct {
	tokens float64
	at     time.Time
}

func newLimiter(per, all Rate) *limiter {
	return &limiter{per: per, all: all, now: time.Now, most: 10000, clients: map[string]*bucket{}}
}

func (b *bucket) fill(r Rate, now time.Time) {
	if b.at.IsZero() {
		b.tokens = float64(r.Burst)
	} else if now.After(b.at) {
		b.tokens = math.Min(float64(r.Burst), b.tokens+float64(now.Sub(b.at))/float64(r.Every))
	}
	b.at = now
}

// wait is how long until the bucket has a whole token.
func (b *bucket) wait(r Rate) time.Duration {
	if b.tokens >= 1 {
		return 0
	}
	return time.Duration((1 - b.tokens) * float64(r.Every))
}

// allow takes a token from the visitor's bucket and from everybody's. If either
// is empty it takes none, and says how long to wait and whose bucket it was.
func (l *limiter) allow(client string) (wait time.Duration, everybody bool) {
	l.mu.Lock()
	defer l.mu.Unlock()
	now := l.now()
	c := l.clients[client]
	if c == nil {
		if len(l.clients) >= l.most {
			l.forget(now)
		}
		if len(l.clients) >= l.most {
			return l.per.Every, true // so many visitors at once is everybody's problem
		}
		c = &bucket{}
		l.clients[client] = c
	}
	c.fill(l.per, now)
	l.overall.fill(l.all, now)
	if w := c.wait(l.per); w > 0 {
		return w, false
	}
	if w := l.overall.wait(l.all); w > 0 {
		return w, true
	}
	c.tokens--
	l.overall.tokens--
	return 0, false
}

// forget drops the visitors whose buckets are full again: they would start
// with a full one anyway.
func (l *limiter) forget(now time.Time) {
	for k, b := range l.clients {
		if b.fill(l.per, now); b.tokens >= float64(l.per.Burst) {
			delete(l.clients, k)
		}
	}
}

// limited answers 429 to a POST (or any request that isn't GET or HEAD) over
// the limits. The page shows the answer's text as it is.
func (p Public) limited(l *limiter, next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodGet || r.Method == http.MethodHead {
			next.ServeHTTP(w, r)
			return
		}
		wait, everybody := l.allow(p.client(r))
		if wait <= 0 {
			next.ServeHTTP(w, r)
			return
		}
		secs := int(math.Ceil(wait.Seconds()))
		w.Header().Set("Retry-After", strconv.Itoa(secs))
		msg := fmt.Sprintf("Easy there! The town needs a moment to recover. Try again in %s.", seconds(secs))
		if everybody {
			msg = fmt.Sprintf("Lots of visitors are doing things to the town right now. Try again in %s.", seconds(secs))
		}
		http.Error(w, msg, http.StatusTooManyRequests)
	})
}

func seconds(n int) string {
	if n == 1 {
		return "a second"
	}
	return fmt.Sprintf("%d seconds", n)
}

// sized refuses requests that are bigger than the page ever sends: 414 for a
// long URL, 413 for a body. (Headers are limited by the server, see newServer.)
func (p Public) sized(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if len(r.RequestURI) > p.MaxURL {
			http.Error(w, "That address is far too long.", http.StatusRequestURITooLong)
			return
		}
		if r.ContentLength > p.MaxBody {
			http.Error(w, "That request is far too big.", http.StatusRequestEntityTooLarge)
			return
		}
		if r.Body != nil && r.Body != http.NoBody {
			// The length may not be given up front. Read what there is, up to the limit.
			r.Body = http.MaxBytesReader(w, r.Body, p.MaxBody)
			if _, err := io.Copy(io.Discard, r.Body); err != nil {
				http.Error(w, "That request is far too big.", http.StatusRequestEntityTooLarge)
				return
			}
			r.Body = http.NoBody
		}
		next.ServeHTTP(w, r)
	})
}

// anyHost is localOnly's twin for public mode: a website sits in front of the
// town, under a name of its own, so any host name is fine. The rest of the
// cross-origin protection stays, because it doesn't depend on the name.
func anyHost(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		safeHeaders(w)
		next.ServeHTTP(w, r)
	})
}

func safeHeaders(w http.ResponseWriter) {
	w.Header().Set("Content-Security-Policy", "default-src 'self'; img-src 'self' data:; frame-ancestors 'none'")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Cache-Control", "no-cache")
}
