package web

import (
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/hex"
	"fmt"
	"net"
	"net/http"
	"net/netip"
	"strconv"
	"strings"
	"sync"
	"time"
)

const (
	sessionCookieName = "sb_session"
	sessionTTL        = 30 * 24 * time.Hour
	secretSettingKey  = "session_secret"
	loginFailLimit    = 5
	loginFailWindow   = time.Minute
	maxTrackedClients = 10000
	minSecretLen      = 32
	basicRealm        = `Basic realm="stackbridge"`
)

// SecretStore persists the session secret across restarts.
type SecretStore interface {
	Setting(ctx context.Context, key string) (string, error)
	SetSetting(ctx context.Context, key, value string) error
	// InitSetting stores value only if key is absent and returns the
	// persisted value, so racing first starts agree on one secret.
	InitSetting(ctx context.Context, key, value string) (string, error)
}

// Auth is the optional single-user login. A nil Auth, or one with an empty
// Password, leaves the server open.
type Auth struct {
	// Password is the single shared password.
	Password string
	// Secret signs the session cookies (32 random bytes).
	Secret []byte
	// Now returns the current time; nil means time.Now.
	Now func() time.Time
	// SecureCookies marks the session cookie Secure even on plain HTTP, for
	// use behind a TLS-terminating reverse proxy.
	SecureCookies bool

	mu    sync.Mutex
	fails map[string][]time.Time
	// lastSweep is when a full table was last swept of expired entries.
	lastSweep time.Time
}

// NewAuth returns an Auth for password. It loads the session secret from
// secrets, generating and storing a 32-byte one on first start.
func NewAuth(ctx context.Context, password string, secrets SecretStore) (*Auth, error) {
	a := &Auth{Password: password}
	hexSecret, err := secrets.Setting(ctx, secretSettingKey)
	if err != nil {
		return nil, fmt.Errorf("loading session secret: %w", err)
	}
	if b, err := hex.DecodeString(hexSecret); err == nil && len(b) == 32 {
		a.Secret = b
		return a, nil
	}
	b := make([]byte, 32)
	if _, err := rand.Read(b); err != nil {
		return nil, fmt.Errorf("generating session secret: %w", err)
	}
	// Another process may have stored a secret since the read above: keep
	// whatever won, not what this process generated.
	won, err := secrets.InitSetting(ctx, secretSettingKey, hex.EncodeToString(b))
	if err != nil {
		return nil, fmt.Errorf("storing session secret: %w", err)
	}
	if w, err := hex.DecodeString(won); err == nil && len(w) == 32 {
		a.Secret = w
		return a, nil
	}
	// The stored value is corrupt: replace it.
	if err := secrets.SetSetting(ctx, secretSettingKey, hex.EncodeToString(b)); err != nil {
		return nil, fmt.Errorf("storing session secret: %w", err)
	}
	a.Secret = b
	return a, nil
}

func (a *Auth) secureCookies() bool { return a != nil && a.SecureCookies }

func (a *Auth) enabled() bool { return a != nil && a.Password != "" }

func (a *Auth) now() time.Time {
	if a.Now != nil {
		return a.Now()
	}
	return time.Now()
}

// sign MACs expiry with a key derived from the secret and the password, so
// changing the password invalidates every existing session.
func (a *Auth) sign(expiry string) string {
	pw := sha256.Sum256([]byte(a.Password))
	k := hmac.New(sha256.New, a.Secret)
	k.Write(pw[:])
	m := hmac.New(sha256.New, k.Sum(nil))
	m.Write([]byte(expiry))
	return hex.EncodeToString(m.Sum(nil))
}

// newCookieValue returns a signed session value that expires after sessionTTL,
// or "" when the secret is too short to be safe.
func (a *Auth) newCookieValue() string {
	if len(a.Secret) < minSecretLen {
		return ""
	}
	exp := strconv.FormatInt(a.now().Add(sessionTTL).Unix(), 10)
	return base64.RawURLEncoding.EncodeToString([]byte(exp)) + "." + a.sign(exp)
}

// validCookie reports whether v is a correctly signed, unexpired session value.
func (a *Auth) validCookie(v string) bool {
	if len(a.Secret) < minSecretLen {
		return false
	}
	enc, sig, ok := strings.Cut(v, ".")
	if !ok {
		return false
	}
	raw, err := base64.RawURLEncoding.DecodeString(enc)
	if err != nil {
		return false
	}
	exp := string(raw)
	if !hmac.Equal([]byte(sig), []byte(a.sign(exp))) {
		return false
	}
	unix, err := strconv.ParseInt(exp, 10, 64)
	return err == nil && a.now().Before(time.Unix(unix, 0))
}

// checkPassword compares in constant time, on digests so lengths do not leak.
func (a *Auth) checkPassword(p string) bool {
	x, y := sha256.Sum256([]byte(p)), sha256.Sum256([]byte(a.Password))
	return subtle.ConstantTimeCompare(x[:], y[:]) == 1
}

// attempt runs check (a password comparison, microseconds long) under the
// limiter lock, so concurrent guesses cannot exceed the limit and valid
// credentials are never throttled. It reports false and does not call check
// when the client is over the limit or the table is full. A failed check is
// recorded; a successful one clears the client's counter.
func (a *Auth) attempt(key string, check func() bool) (ok, limited bool) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.fails == nil {
		a.fails = map[string][]time.Time{}
	}
	if len(a.fails) >= maxTrackedClients {
		if now := a.now(); now.Sub(a.lastSweep) > loginFailWindow/4 {
			a.lastSweep = now
			cutoff := now.Add(-loginFailWindow)
			for k, ts := range a.fails {
				if !ts[len(ts)-1].After(cutoff) { // attempts are chronological
					delete(a.fails, k)
				}
			}
		}
		if _, known := a.fails[key]; len(a.fails) >= maxTrackedClients && !known {
			return false, true
		}
	}
	recent := a.recent(key)
	if len(recent) >= loginFailLimit {
		return false, true
	}
	if check() {
		delete(a.fails, key)
		return true, false
	}
	a.fails[key] = append(recent, a.now())
	return false, false
}

// recent returns the attempts of key inside the window, dropping older ones.
// The caller holds a.mu.
func (a *Auth) recent(key string) []time.Time {
	cutoff := a.now().Add(-loginFailWindow)
	kept := a.fails[key][:0]
	for _, t := range a.fails[key] {
		if t.After(cutoff) {
			kept = append(kept, t)
		}
	}
	if len(kept) == 0 {
		delete(a.fails, key)
		return nil
	}
	a.fails[key] = kept
	return kept
}

// clientKey is the limiter key of the peer: its host, with IPv6 addresses
// reduced to their /64 prefix. Forwarding headers are not trusted.
func clientKey(r *http.Request) string {
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		host = r.RemoteAddr
	}
	addr, err := netip.ParseAddr(host)
	if err != nil {
		return host
	}
	addr = addr.WithZone("").Unmap()
	if addr.Is4() {
		return addr.String()
	}
	prefix, _ := addr.Prefix(64)
	return prefix.String()
}

// authStatus is the outcome of checking a request's credentials.
type authStatus int

const (
	authDenied authStatus = iota
	authOK
	authLimited
)

// authorized checks r for a valid cookie or, for the API, valid Basic
// credentials. Basic attempts go through the login limiter.
func (a *Auth) authorized(r *http.Request) authStatus {
	if c, err := r.Cookie(sessionCookieName); err == nil && a.validCookie(c.Value) {
		return authOK
	}
	if !strings.HasPrefix(r.URL.Path, "/api/") {
		return authDenied
	}
	_, pass, ok := r.BasicAuth()
	if !ok {
		return authDenied
	}
	ok, limited := a.attempt(clientKey(r), func() bool { return a.checkPassword(pass) })
	switch {
	case ok:
		return authOK
	case limited:
		return authLimited
	}
	return authDenied
}

func isPublic(p string) bool {
	return p == "/healthz" || p == "/login" || strings.HasPrefix(p, "/static/")
}

// middleware enforces the login on every route except the public ones.
func (a *Auth) middleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !a.enabled() || isPublic(r.URL.Path) || isCalendarFeed(r) {
			next.ServeHTTP(w, r)
			return
		}
		st := a.authorized(r)
		if st == authOK {
			next.ServeHTTP(w, r)
			return
		}
		switch {
		case st == authLimited:
			w.Header().Set("Retry-After", strconv.Itoa(int(loginFailWindow.Seconds())))
			writeJSON(w, http.StatusTooManyRequests, map[string]string{"error": "too many failed attempts"})
		case strings.HasPrefix(r.URL.Path, "/api/"):
			w.Header().Set("WWW-Authenticate", basicRealm)
			writeJSON(w, http.StatusUnauthorized, map[string]string{"error": "authentication required"})
		case isHX(r):
			w.Header().Set("HX-Redirect", "/login")
			http.Error(w, "authentication required", http.StatusUnauthorized)
		default:
			http.Redirect(w, r, "/login", http.StatusSeeOther)
		}
	})
}

type loginView struct {
	base
	Error string
}

func (s *server) loginPage(w http.ResponseWriter, r *http.Request) {
	if !s.opts.Auth.enabled() {
		http.Redirect(w, r, "/", http.StatusSeeOther)
		return
	}
	s.drawLogin(w, r, http.StatusOK, "")
}

func (s *server) drawLogin(w http.ResponseWriter, r *http.Request, status int, msg string) {
	b := s.base("Log in")
	b.Bare = true
	s.draw(w, r, status, "login", loginView{base: b, Error: msg})
}

func (s *server) loginSubmit(w http.ResponseWriter, r *http.Request) {
	a := s.opts.Auth
	if !a.enabled() {
		http.Redirect(w, r, "/", http.StatusSeeOther)
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, maxBody)
	if err := r.ParseForm(); err != nil {
		s.fail(w, r, fmt.Errorf("%w: unreadable form", errBadRequest))
		return
	}
	pass := r.PostFormValue("password")
	ok, limited := a.attempt(clientKey(r), func() bool { return a.checkPassword(pass) })
	if limited {
		w.Header().Set("Retry-After", strconv.Itoa(int(loginFailWindow.Seconds())))
		s.drawLogin(w, r, http.StatusTooManyRequests, "Too many failed attempts. Try again in a minute.")
		return
	}
	if !ok {
		s.drawLogin(w, r, http.StatusUnauthorized, "Incorrect password.")
		return
	}
	value := a.newCookieValue()
	if value == "" {
		s.fail(w, r, fmt.Errorf("session secret too short"))
		return
	}
	http.SetCookie(w, &http.Cookie{
		Name: sessionCookieName, Value: value, Path: "/",
		MaxAge: int(sessionTTL.Seconds()), HttpOnly: true, SameSite: http.SameSiteLaxMode,
		Secure: r.TLS != nil || a.SecureCookies,
	})
	http.Redirect(w, r, "/", http.StatusSeeOther)
}

func (s *server) logout(w http.ResponseWriter, r *http.Request) {
	http.SetCookie(w, &http.Cookie{
		Name: sessionCookieName, Value: "", Path: "/", MaxAge: -1,
		HttpOnly: true, SameSite: http.SameSiteLaxMode, Secure: r.TLS != nil || s.opts.Auth.secureCookies(),
	})
	http.Redirect(w, r, "/login", http.StatusSeeOther)
}

const csp = "default-src 'self'; script-src 'self'; style-src 'self'; img-src 'self' data:; frame-ancestors 'none'; base-uri 'self'; form-action 'self'"

// securityHeaders sets the hardening headers on every response.
func securityHeaders(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h := w.Header()
		h.Set("Content-Security-Policy", csp)
		h.Set("X-Content-Type-Options", "nosniff")
		h.Set("Referrer-Policy", "no-referrer")
		h.Set("X-Frame-Options", "DENY")
		next.ServeHTTP(w, r)
	})
}

// emptyFragment answers 200 with no body, so htmx clears its target.
func (s *server) emptyFragment(w http.ResponseWriter, _ *http.Request) {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
}
