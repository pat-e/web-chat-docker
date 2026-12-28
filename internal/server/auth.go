package server

import (
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"io/fs"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"
)

const (
	cookieName = "webchat_session"
	sessionAge = 365 * 24 * time.Hour
)

// LoadSecret returns the configured secret, or one that is created once and
// kept in dir.
func LoadSecret(configured, dir string) ([]byte, error) {
	if configured != "" {
		return []byte(configured), nil
	}
	path := filepath.Join(dir, ".secret")
	data, err := os.ReadFile(path)
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return nil, err
	}
	if secret := strings.TrimSpace(string(data)); len(secret) >= 32 {
		return []byte(secret), nil
	}
	random := make([]byte, 32)
	rand.Read(random)
	secret := hex.EncodeToString(random)
	// Start with a new file: WriteFile keeps the mode of an existing one.
	if err := os.Remove(path); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return nil, err
	}
	return []byte(secret), os.WriteFile(path, []byte(secret+"\n"), 0o600)
}

func equal(a, b string) bool {
	x, y := sha256.Sum256([]byte(a)), sha256.Sum256([]byte(b))
	return subtle.ConstantTimeCompare(x[:], y[:]) == 1
}

// sign covers the passphrase, so changing it signs everybody out.
func (s *Server) sign(expires string) string {
	mac := hmac.New(sha256.New, s.secret)
	mac.Write([]byte("session\x00" + expires + "\x00" + s.cfg.ChatPassword))
	return base64.RawURLEncoding.EncodeToString(mac.Sum(nil))
}

func (s *Server) signedIn(r *http.Request) bool {
	if s.cfg.ChatPassword == "" {
		return true
	}
	cookie, err := r.Cookie(cookieName)
	if err != nil {
		return false
	}
	expires, signature, _ := strings.Cut(cookie.Value, ".")
	if !hmac.Equal([]byte(signature), []byte(s.sign(expires))) {
		return false
	}
	at, err := strconv.ParseInt(expires, 10, 64)
	return err == nil && time.Now().Unix() < at
}

func (s *Server) setCookie(w http.ResponseWriter, r *http.Request, value string, age time.Duration) {
	c := &http.Cookie{
		Name: cookieName, Value: value, Path: s.cfg.BasePath + "/", MaxAge: int(age / time.Second),
		HttpOnly: true, SameSite: http.SameSiteLaxMode,
		Secure: r.TLS != nil || strings.EqualFold(r.Header.Get("X-Forwarded-Proto"), "https"),
	}
	if age <= 0 {
		c.MaxAge = -1
	}
	http.SetCookie(w, c)
}

// sameOrigin tells whether a request comes from a page of this app, and not
// from another website that the browser has open. Tools such as curl send none
// of these headers and are not a risk here.
func sameOrigin(r *http.Request) bool {
	// Only browsers that trust the connection (HTTPS or localhost) send this.
	switch r.Header.Get("Sec-Fetch-Site") {
	case "same-origin", "none":
		return true
	case "same-site", "cross-site":
		return false
	}
	source := r.Header.Get("Origin")
	if source == "" {
		source = r.Header.Get("Referer")
	}
	if source == "" {
		return true
	}
	u, err := url.Parse(source)
	if err != nil || u.Host == "" {
		return false // also "null"
	}
	// Another website cannot set X-Forwarded-Host without asking first.
	for _, host := range []string{r.Host, r.Header.Get("X-Forwarded-Host")} {
		if host == "" {
			continue
		}
		if strings.EqualFold(u.Host, host) {
			return true
		}
		// Some proxies leave out the port.
		if _, _, err := net.SplitHostPort(host); err != nil && strings.EqualFold(u.Hostname(), strings.Trim(host, "[]")) {
			return true
		}
	}
	return false
}

// limiter slows down guessing passwords.
type limiter struct {
	mu     sync.Mutex
	failed map[string][]time.Time
}

const (
	maxFailures   = 10
	failureWindow = 5 * time.Minute
)

func remote(r *http.Request) string {
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		return r.RemoteAddr
	}
	return host
}

func (l *limiter) recent(key string) []time.Time {
	list := l.failed[key]
	for len(list) > 0 && time.Since(list[0]) > failureWindow {
		list = list[1:]
	}
	if len(list) == 0 {
		delete(l.failed, key)
	} else {
		l.failed[key] = list
	}
	return list
}

func (l *limiter) blocked(r *http.Request) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	return len(l.recent(remote(r))) >= maxFailures
}

func (l *limiter) fail(r *http.Request) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if len(l.failed) > 1000 {
		for key := range l.failed {
			l.recent(key)
		}
	}
	key := remote(r)
	l.failed[key] = append(l.recent(key), time.Now())
}
