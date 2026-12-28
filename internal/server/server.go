// Package server answers the HTTP requests of the chat.
package server

import (
	"encoding/json"
	"errors"
	"io"
	"io/fs"
	"log/slog"
	"mime"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/gorilla/websocket"

	"web-chat-docker/internal/config"
	"web-chat-docker/internal/db"
	"web-chat-docker/internal/hub"
	"web-chat-docker/internal/web"
)

const (
	pagePolicy = "default-src 'none'; script-src 'self'; style-src 'self'; img-src 'self' blob: data:; media-src 'self' blob:; " +
		"connect-src 'self' ws: wss:; form-action 'self'; base-uri 'none'; frame-ancestors 'self'"
	uploadPolicy = "default-src 'none'; img-src 'self'; media-src 'self'; style-src 'unsafe-inline'; sandbox"
)

type Server struct {
	cfg    config.Config
	store  *db.Store
	hub    *hub.Hub
	secret []byte
	tries  limiter
	inner  http.Handler
	outer  http.Handler // the same below the base path
}

func New(cfg config.Config, store *db.Store, h *hub.Hub, secret []byte) *Server {
	s := &Server{cfg: cfg, store: store, hub: h, secret: secret, tries: limiter{failed: map[string][]time.Time{}}}
	mux := http.NewServeMux()
	mux.HandleFunc("GET /healthz", s.health)
	mux.Handle("GET /static/", http.StripPrefix("/static", web.Static()))
	mux.HandleFunc("GET /login", s.loginPage)
	mux.HandleFunc("POST /login", s.login)
	mux.HandleFunc("POST /logout", s.logout)

	mux.HandleFunc("GET /{$}", s.page(s.chat))
	mux.HandleFunc("GET /ws", s.api(s.websocket))
	mux.HandleFunc("GET /api/session", s.api(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusNoContent) }))
	mux.HandleFunc("GET /api/rooms", s.api(s.rooms))
	mux.HandleFunc("GET /api/messages", s.api(s.messages))
	mux.HandleFunc("POST /api/uploads", s.api(s.upload))
	mux.HandleFunc("GET /uploads/{file}", s.api(s.file))

	mux.HandleFunc("GET /admin", s.admin(s.adminPage))
	mux.HandleFunc("GET /admin/{$}", s.admin(func(w http.ResponseWriter, r *http.Request) { s.redirect(w, r, "/admin") }))
	mux.HandleFunc("POST /admin/rooms", s.admin(s.adminCreate))
	mux.HandleFunc("POST /admin/rooms/{name}/clear", s.admin(s.adminClear))
	mux.HandleFunc("POST /admin/rooms/{name}/delete", s.admin(s.adminDelete))
	mux.HandleFunc("POST /admin/reset", s.admin(s.adminReset))
	s.inner = mux
	s.outer = http.StripPrefix(cfg.BasePath, mux)
	return s
}

// ServeHTTP accepts paths with and without the base path, because some proxies
// remove it. The health check of the image does not know it either.
func (s *Server) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	h := w.Header()
	h.Set("X-Content-Type-Options", "nosniff")
	h.Set("Referrer-Policy", "same-origin")
	h.Set("Content-Security-Policy", pagePolicy)
	h.Set("Cache-Control", "no-store")
	if r.Method != http.MethodGet && r.Method != http.MethodHead && !sameOrigin(r) {
		fail(w, http.StatusForbidden, "This request came from another website.")
		return
	}
	base := s.cfg.BasePath
	switch {
	case base != "" && r.URL.Path == base:
		s.redirect(w, r, "/")
	case base != "" && strings.HasPrefix(r.URL.Path, base+"/"):
		s.outer.ServeHTTP(w, r)
	default:
		s.inner.ServeHTTP(w, r)
	}
}

func (s *Server) redirect(w http.ResponseWriter, r *http.Request, path string) {
	http.Redirect(w, r, s.cfg.BasePath+path, http.StatusSeeOther)
}

func fail(w http.ResponseWriter, status int, message string) {
	reply(w, status, map[string]string{"error": message})
}

func reply(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	json.NewEncoder(w).Encode(v)
}

// explain maps an error to a status and a text for the user.
func explain(err error) (int, string) {
	var text db.Error
	switch {
	case errors.Is(err, db.ErrNotFound):
		return http.StatusNotFound, err.Error()
	case errors.Is(err, db.ErrTooLarge):
		return http.StatusRequestEntityTooLarge, err.Error()
	case errors.As(err, &text):
		return http.StatusBadRequest, text.Error()
	}
	slog.Error("Cannot handle a request", "error", err)
	return http.StatusInternalServerError, "Something went wrong on the server."
}

func failWith(w http.ResponseWriter, err error) {
	status, message := explain(err)
	fail(w, status, message)
}

// page protects a page with the household passphrase.
func (s *Server) page(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if !s.signedIn(r) {
			s.redirect(w, r, "/login")
			return
		}
		next(w, r)
	}
}

// api is like page, for requests that a script makes.
func (s *Server) api(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if !s.signedIn(r) {
			fail(w, http.StatusUnauthorized, "Please sign in.")
			return
		}
		next(w, r)
	}
}

func (s *Server) health(w http.ResponseWriter, r *http.Request) {
	if err := s.store.Ping(r.Context()); err != nil {
		slog.Error("Health check failed", "error", err)
		fail(w, http.StatusServiceUnavailable, "The database is not available.")
		return
	}
	reply(w, http.StatusOK, map[string]string{"status": "ok"})
}

// page data shared by all templates.
type view struct {
	Base, Title, Version string
}

func (s *Server) view() view { return view{s.cfg.BasePath, s.cfg.Title, web.Version} }

func (s *Server) render(w http.ResponseWriter, status int, name string, data any) {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.WriteHeader(status)
	if err := web.Templates.ExecuteTemplate(w, name, data); err != nil {
		slog.Error("Cannot render a page", "page", name, "error", err)
	}
}

func (s *Server) chat(w http.ResponseWriter, _ *http.Request) {
	color, err := s.store.SuggestColor()
	if err != nil {
		slog.Error("Cannot suggest a color", "error", err)
		color = 0
	}
	s.render(w, http.StatusOK, "chat.html", struct {
		view
		MaxUploadMB    int64
		MaxText        int
		MaxName        int
		Colors         []struct{}
		Emojis         []string
		SuggestedColor int
	}{s.view(), s.cfg.MaxUploadMB, db.MaxText, db.MaxName, make([]struct{}, db.Colors), db.Emojis, color})
}

type loginView struct {
	view
	Error string
}

func (s *Server) loginPage(w http.ResponseWriter, r *http.Request) {
	if s.signedIn(r) {
		s.redirect(w, r, "/")
		return
	}
	s.render(w, http.StatusOK, "login.html", loginView{view: s.view()})
}

func (s *Server) login(w http.ResponseWriter, r *http.Request) {
	if s.cfg.ChatPassword == "" {
		s.redirect(w, r, "/")
		return
	}
	if s.tries.blocked(r) {
		s.render(w, http.StatusTooManyRequests, "login.html", loginView{s.view(), "Too many attempts. Please wait a few minutes."})
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, 16<<10)
	if !equal(r.PostFormValue("password"), s.cfg.ChatPassword) {
		s.tries.fail(r)
		s.render(w, http.StatusUnauthorized, "login.html", loginView{s.view(), "That passphrase is not correct."})
		return
	}
	expires := strconv.FormatInt(time.Now().Add(sessionAge).Unix(), 10)
	s.setCookie(w, r, expires+"."+s.sign(expires), sessionAge)
	s.redirect(w, r, "/")
}

func (s *Server) logout(w http.ResponseWriter, r *http.Request) {
	s.setCookie(w, r, "", 0)
	s.redirect(w, r, "/")
}

func (s *Server) websocket(w http.ResponseWriter, r *http.Request) {
	upgrader := websocket.Upgrader{CheckOrigin: sameOrigin}
	conn, err := upgrader.Upgrade(w, r, nil)
	if err != nil {
		return // Upgrade has answered
	}
	s.hub.Serve(conn)
}

func (s *Server) rooms(w http.ResponseWriter, _ *http.Request) {
	rooms, err := s.store.Rooms("")
	if err != nil {
		failWith(w, err)
		return
	}
	type room struct {
		Name        string `json:"name"`
		Description string `json:"description"`
	}
	list := make([]room, len(rooms))
	for i, r := range rooms {
		list[i] = room{r.Name, r.Description}
	}
	reply(w, http.StatusOK, list)
}

// messages reads ?room=home, or ?user=Alex&dm=Sam. Like everywhere in the chat,
// the name is taken on trust.
func (s *Server) messages(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	conv := db.RoomConv(q.Get("room"))
	if conv.Room == "" {
		var err error
		if conv, err = db.DMConv(q.Get("user"), q.Get("dm")); err != nil {
			failWith(w, err)
			return
		}
	}
	query := db.Query{Search: q.Get("q")}
	var err error
	if v := q.Get("before"); v != "" {
		if query.Before, err = strconv.ParseInt(v, 10, 64); err != nil || query.Before < 1 {
			fail(w, http.StatusBadRequest, "Invalid value for before.")
			return
		}
	}
	if v := q.Get("limit"); v != "" {
		if query.Limit, err = strconv.Atoi(v); err != nil || query.Limit < 1 {
			fail(w, http.StatusBadRequest, "Invalid value for limit.")
			return
		}
	}
	list, more, err := s.store.Messages(conv, query)
	if err != nil {
		failWith(w, err)
		return
	}
	reply(w, http.StatusOK, map[string]any{"messages": list, "more": more})
}

func (s *Server) upload(w http.ResponseWriter, r *http.Request) {
	limit := s.cfg.MaxUploadBytes()
	// Leave room for the multipart headers.
	r.Body = http.MaxBytesReader(w, r.Body, limit+64<<10)
	parts, err := r.MultipartReader()
	if err != nil {
		fail(w, http.StatusBadRequest, "Expected a file upload.")
		return
	}
	for {
		part, err := parts.NextPart()
		if errors.Is(err, io.EOF) {
			fail(w, http.StatusBadRequest, "The file is missing.")
			return
		}
		if err == nil && part.FormName() != "file" {
			continue
		}
		var f db.File
		if err == nil {
			f, err = s.store.SaveUpload(part, part.FileName(), limit)
		}
		var tooLarge *http.MaxBytesError
		var pathErr *fs.PathError
		switch {
		case err == nil:
			reply(w, http.StatusCreated, f)
		case errors.As(err, &tooLarge):
			failWith(w, db.ErrTooLarge)
		case errors.As(err, new(db.Error)), errors.As(err, &pathErr):
			failWith(w, err)
		default:
			slog.Warn("An upload stopped", "error", err)
			fail(w, http.StatusBadRequest, "The upload did not finish.")
		}
		return
	}
}

func (s *Server) file(w http.ResponseWriter, r *http.Request) {
	h, f, err := s.store.OpenUpload(r.PathValue("file"))
	if err != nil {
		failWith(w, err)
		return
	}
	defer h.Close()
	info, err := h.Stat()
	if err != nil {
		failWith(w, err)
		return
	}
	disposition, mimeType := "attachment", "application/octet-stream"
	if db.Inline(f.Mime) {
		mimeType = f.Mime
		if !r.URL.Query().Has("download") {
			disposition = "inline"
		}
	}
	header := w.Header()
	header.Set("Content-Type", mimeType)
	header.Set("Content-Disposition", mime.FormatMediaType(disposition, map[string]string{"filename": f.Name}))
	header.Set("Content-Security-Policy", uploadPolicy)
	header.Set("Cache-Control", "private, max-age=86400")
	http.ServeContent(w, r, "", info.ModTime(), h)
}
