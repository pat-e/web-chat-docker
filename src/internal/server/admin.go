package server

import (
	"fmt"
	"net/http"
	"net/url"

	"web-chat-docker/internal/db"
)

// admin protects the admin page: with its own password if there is one, else
// like the chat.
func (s *Server) admin(next http.HandlerFunc) http.HandlerFunc {
	if s.cfg.AdminPass == "" {
		return s.page(next)
	}
	return func(w http.ResponseWriter, r *http.Request) {
		user, password, given := r.BasicAuth()
		if given && s.tries.blocked(r) {
			http.Error(w, "Too many attempts. Please wait a few minutes.", http.StatusTooManyRequests)
			return
		}
		// Compare both, so the time does not tell which one is wrong.
		userOK, passwordOK := equal(user, s.cfg.AdminUser), equal(password, s.cfg.AdminPass)
		if !given || !userOK || !passwordOK {
			if given {
				s.tries.fail(r)
			}
			w.Header().Set("WWW-Authenticate", `Basic realm="Chat admin", charset="UTF-8"`)
			http.Error(w, "Please sign in.", http.StatusUnauthorized)
			return
		}
		next(w, r)
	}
}

type adminView struct {
	view
	Rooms         []db.RoomStats
	DMs           db.RoomStats
	Notice, Error string
	Open          bool // anybody can use this page
}

func (s *Server) showAdmin(w http.ResponseWriter, status int, notice, problem string) {
	v := adminView{view: s.view(), Notice: notice, Error: problem, Open: s.cfg.AdminPass == ""}
	var err error
	if v.Rooms, v.DMs, err = s.store.Stats(); err != nil {
		failWith(w, err)
		return
	}
	s.render(w, status, "admin.html", v)
}

// The page after an action names it in the query, so reloading does not repeat
// the action and no free text from a link shows up.
var notices = map[string]string{
	"created": "Created #%s.",
	"cleared": "Deleted all messages in #%s.",
	"deleted": "Deleted #%s.",
	"reset":   "The chat is back to its default rooms.%s",
}

func (s *Server) adminPage(w http.ResponseWriter, r *http.Request) {
	notice := ""
	if format, ok := notices[r.URL.Query().Get("done")]; ok {
		notice = fmt.Sprintf(format, r.URL.Query().Get("room"))
	}
	s.showAdmin(w, http.StatusOK, notice, "")
}

func (s *Server) adminDone(w http.ResponseWriter, r *http.Request, done, room string, err error) {
	if err != nil {
		status, message := explain(err)
		s.showAdmin(w, status, "", message)
		return
	}
	q := url.Values{"done": {done}}
	if room != "" {
		q.Set("room", room)
	}
	s.redirect(w, r, "/admin?"+q.Encode())
}

func (s *Server) adminCreate(w http.ResponseWriter, r *http.Request) {
	r.Body = http.MaxBytesReader(w, r.Body, 16<<10)
	name, err := s.hub.CreateRoom(r.PostFormValue("name"), r.PostFormValue("description"))
	s.adminDone(w, r, "created", name, err)
}

func (s *Server) adminClear(w http.ResponseWriter, r *http.Request) {
	name := r.PathValue("name")
	s.adminDone(w, r, "cleared", name, s.hub.ClearRoom(name))
}

func (s *Server) adminDelete(w http.ResponseWriter, r *http.Request) {
	name := r.PathValue("name")
	s.adminDone(w, r, "deleted", name, s.hub.DeleteRoom(name))
}

func (s *Server) adminReset(w http.ResponseWriter, r *http.Request) {
	s.adminDone(w, r, "reset", "", s.hub.Reset())
}
