package server

import (
	"bytes"
	"encoding/json"
	"io"
	"mime/multipart"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"testing"

	"web-chat-docker/internal/config"
	"web-chat-docker/internal/db"
	"web-chat-docker/internal/hub"
)

type site struct {
	*testing.T
	url   string // with the base path
	http  *http.Client
	store *db.Store
	dir   string
}

func start(t *testing.T, change func(*config.Config)) *site {
	t.Helper()
	dir := t.TempDir()
	cfg := config.Config{DataDir: dir, Title: "Test <Chat>", AdminUser: "admin", MaxUploadMB: 1}
	if change != nil {
		change(&cfg)
	}
	store, err := db.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	secret, err := LoadSecret(cfg.SecretKey, dir)
	if err != nil {
		t.Fatal(err)
	}
	h := hub.New(store)
	server := httptest.NewServer(New(cfg, store, h, secret))
	t.Cleanup(func() { h.Close(); server.Close(); store.Close() })
	jar, _ := cookiejar.New(nil)
	return &site{t, server.URL + cfg.BasePath, &http.Client{
		Jar: jar, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}, store, dir}
}

type response struct {
	*http.Response
	body string
}

func (s *site) do(method, path string, body io.Reader, headers ...string) response {
	s.Helper()
	r, err := http.NewRequest(method, s.url+path, body)
	if err != nil {
		s.Fatal(err)
	}
	for i := 0; i < len(headers); i += 2 {
		r.Header.Set(headers[i], headers[i+1])
	}
	if user := r.Header.Get("Test-User"); user != "" {
		r.SetBasicAuth(user, r.Header.Get("Test-Password"))
	}
	resp, err := s.http.Do(r)
	if err != nil {
		s.Fatal(err)
	}
	defer resp.Body.Close()
	data, err := io.ReadAll(resp.Body)
	if err != nil {
		s.Fatal(err)
	}
	return response{resp, string(data)}
}

func (s *site) get(path string, headers ...string) response {
	return s.do("GET", path, nil, headers...)
}

func (s *site) post(path string, form url.Values, headers ...string) response {
	return s.do("POST", path, strings.NewReader(form.Encode()), append(headers, "Content-Type", "application/x-www-form-urlencoded")...)
}

func (s *site) want(r response, status int) response {
	s.Helper()
	if r.StatusCode != status {
		s.Fatalf("%s %s: got %d, want %d: %.300s", r.Request.Method, r.Request.URL, r.StatusCode, status, r.body)
	}
	return r
}

func (s *site) upload(name string, data []byte, headers ...string) response {
	s.Helper()
	var b bytes.Buffer
	m := multipart.NewWriter(&b)
	m.WriteField("other", "ignored")
	part, _ := m.CreateFormFile("file", name)
	part.Write(data)
	m.Close()
	return s.do("POST", "/api/uploads", &b, append(headers, "Content-Type", m.FormDataContentType())...)
}

func (s *site) file(r response) db.File {
	s.Helper()
	var f db.File
	if err := json.Unmarshal([]byte(s.want(r, 201).body), &f); err != nil {
		s.Fatal(err)
	}
	return f
}

var png = append([]byte("\x89PNG\r\n\x1a\n"), make([]byte, 100)...)

func TestPages(t *testing.T) {
	s := start(t, nil)
	if r := s.want(s.get("/healthz"), 200); !strings.Contains(r.body, `"ok"`) {
		t.Fatal(r.body)
	}
	chat := s.want(s.get("/"), 200)
	admin := s.want(s.get("/admin"), 200)
	if strings.Contains(chat.body, "<Chat>") || !strings.Contains(chat.body, "Test &lt;Chat&gt;") {
		t.Fatal("the title is not escaped")
	}
	if p := chat.Header.Get("Content-Security-Policy"); !strings.Contains(p, "script-src 'self'") || strings.Contains(p, "unsafe") {
		t.Fatal(p)
	}
	// Everything a page loads must come from the binary.
	address := regexp.MustCompile(`(?:src|href|action)="([^"]*)"`)
	assets := map[string]bool{}
	for _, page := range []string{chat.body, admin.body} {
		for _, m := range address.FindAllStringSubmatch(page, -1) {
			if !strings.HasPrefix(m[1], "/") && !strings.HasPrefix(m[1], "#") || strings.HasPrefix(m[1], "//") {
				t.Errorf("external address %q", m[1])
			}
			if strings.Contains(m[1], "/static/") {
				assets[m[1]] = true
			}
		}
	}
	if len(assets) != 5 {
		t.Fatal(assets)
	}
	for path := range assets {
		r := s.want(s.get(path), 200)
		if !strings.Contains(r.Header.Get("Cache-Control"), "immutable") {
			t.Errorf("%s: %s", path, r.Header.Get("Cache-Control"))
		}
		for _, bad := range []string{"https://", "innerHTML", "@import", "url("} {
			if strings.Contains(r.body, bad) {
				t.Errorf("%s contains %s", path, bad)
			}
		}
	}
	s.want(s.get("/static/"), 404)
	s.want(s.get("/nope"), 404)
}

func TestBasePath(t *testing.T) {
	s := start(t, func(c *config.Config) { c.BasePath, c.ChatPassword = "/chat", "pw" })
	root := *s
	root.url = strings.TrimSuffix(s.url, "/chat")
	root.want(root.get("/healthz"), 200)
	s.want(s.get("/healthz"), 200)
	if to := s.want(s.get(""), 303).Header.Get("Location"); to != "/chat/" {
		t.Fatal(to)
	}
	if to := s.want(s.get("/"), 303).Header.Get("Location"); to != "/chat/login" {
		t.Fatal(to)
	}
	login := s.want(s.get("/login"), 200)
	if !strings.Contains(login.body, `action="/chat/login"`) || !strings.Contains(login.body, `href="/chat/static/style.css`) {
		t.Fatal(login.body)
	}
	r := s.want(s.post("/login", url.Values{"password": {"pw"}}), 303)
	if r.Header.Get("Location") != "/chat/" || r.Cookies()[0].Path != "/chat/" {
		t.Fatal(r.Header)
	}
	page := s.want(s.get("/"), 200)
	if !strings.Contains(page.body, `data-base="/chat"`) || strings.Contains(page.body, `src="/static`) || strings.Contains(page.body, `href="/admin`) {
		t.Fatal(page.body)
	}
	s.want(s.get("/api/rooms"), 200)
	s.want(s.get("/static/app.js"), 200)
	if to := s.want(s.post("/admin/rooms", url.Values{"name": {"Garden"}}), 303).Header.Get("Location"); to != "/chat/admin?done=created&room=garden" {
		t.Fatal(to)
	}
	f := s.file(s.upload("a.png", png))
	s.want(s.get("/"+f.Path), 200)
	s.dial("alex").expect("welcome")
	// The base path ends at a slash.
	root.want(root.get("/chatter"), 404)
	// A proxy that removes the base path.
	if r := root.want(root.get("/login"), 200); !strings.Contains(r.body, `action="/chat/login"`) {
		t.Fatal(r.body)
	}
}

func TestChatPassword(t *testing.T) {
	s := start(t, func(c *config.Config) { c.ChatPassword = "our flat" })
	if to := s.want(s.get("/"), 303).Header.Get("Location"); to != "/login" {
		t.Fatal(to)
	}
	s.want(s.get("/admin"), 303)
	s.want(s.post("/admin/reset", nil), 303)
	for _, path := range []string{"/api/rooms", "/api/messages?room=home", "/api/session", "/ws", "/uploads/" + strings.Repeat("0", 32) + ".png"} {
		s.want(s.get(path), 401)
	}
	s.want(s.upload("a.png", png), 401)
	s.want(s.get("/healthz"), 200)
	s.want(s.get("/static/style.css"), 200)
	if r := s.want(s.post("/login", url.Values{"password": {"wrong"}}), 401); len(r.Cookies()) != 0 {
		t.Fatal(r.Cookies())
	}
	s.want(s.post("/login", url.Values{"password": {"our flat"}}, "Origin", "http://evil.example"), 403)

	r := s.want(s.post("/login", url.Values{"password": {"our flat"}}, "X-Forwarded-Proto", "https"), 303)
	if c := r.Cookies()[0]; !c.HttpOnly || c.SameSite != http.SameSiteLaxMode || !c.Secure || c.MaxAge < 86400 {
		t.Fatalf("%+v", c)
	}
	cookie := s.want(s.post("/login", url.Values{"password": {"our flat"}}), 303).Cookies()[0]
	if cookie.Secure {
		t.Fatal("a secure cookie does not work without HTTPS")
	}
	s.want(s.get("/"), 200)
	s.want(s.get("/api/rooms"), 200)
	s.want(s.get("/admin"), 200)
	s.want(s.get("/login"), 303)
	s.dial("alex").expect("welcome")

	// Forged cookies.
	expires, signature, _ := strings.Cut(cookie.Value, ".")
	s.http.Jar = nil
	for _, value := range []string{"", ".", expires, expires + ".", "9" + expires + "." + signature, "0." + signature, expires + "." + signature + "x"} {
		s.want(s.get("/api/rooms", "Cookie", cookieName+"="+value), 401)
	}
	s.want(s.get("/api/rooms", "Cookie", cookieName+"="+cookie.Value), 200)
	if c := s.want(s.post("/logout", nil), 303).Cookies()[0]; c.MaxAge >= 0 || c.Value != "" {
		t.Fatalf("%+v", c)
	}
}

func TestSignOut(t *testing.T) {
	color := regexp.MustCompile(`<body [^>]*data-suggested-color="([0-7])"`)
	for name, c := range map[string]struct{ base, password string }{
		"open":            {"", ""},
		"passphrase":      {"", "pw"},
		"below base path": {"/chat", "pw"},
	} {
		t.Run(name, func(t *testing.T) {
			s := start(t, func(cfg *config.Config) { cfg.BasePath, cfg.ChatPassword = c.base, c.password })
			if c.password != "" {
				s.want(s.post("/login", url.Values{"password": {c.password}}), 303)
			}
			page := s.want(s.get("/"), 200)
			if !strings.Contains(page.body, `<form id="logout" method="post" action="`+c.base+`/logout">`) {
				t.Error("there is no way to sign out")
			}
			if !color.MatchString(page.body) {
				t.Error("there is no suggested color")
			}
			r := s.want(s.post("/logout", nil), 303)
			if to := r.Header.Get("Location"); to != c.base+"/" {
				t.Error(to)
			}
			if list := r.Cookies(); len(list) != 1 || list[0].Name != cookieName || list[0].Value != "" || list[0].MaxAge >= 0 || list[0].Path != c.base+"/" {
				t.Error(list)
			}
			// The cookie jar has dropped the session.
			if c.password == "" {
				s.want(s.get("/"), 200)
			} else if to := s.want(s.get("/"), 303).Header.Get("Location"); to != c.base+"/login" {
				t.Error(to)
			}
		})
	}
}

func TestSuggestedColor(t *testing.T) {
	s := start(t, nil)
	for i := range db.Colors - 1 {
		u, _ := db.NewUser("user"+strconv.Itoa(i), i)
		if err := s.store.SaveUser(u); err != nil {
			t.Fatal(err)
		}
	}
	if page := s.want(s.get("/"), 200); !strings.Contains(page.body, `data-suggested-color="7"`) {
		t.Fatal("did not suggest the only free color")
	}
}

func TestCookieDependsOnPassphrase(t *testing.T) {
	a := &Server{cfg: config.Config{ChatPassword: "a"}, secret: []byte("s")}
	b := &Server{cfg: config.Config{ChatPassword: "b"}, secret: []byte("s")}
	if a.sign("1") == b.sign("1") {
		t.Fatal("a new passphrase does not sign people out")
	}
	r := httptest.NewRequest("GET", "/", nil)
	r.AddCookie(&http.Cookie{Name: cookieName, Value: "1." + a.sign("1")})
	if a.signedIn(r) {
		t.Fatal("accepted an expired cookie")
	}
}

func TestLoginLimit(t *testing.T) {
	s := start(t, func(c *config.Config) { c.ChatPassword, c.AdminPass = "a", "b" })
	for range maxFailures {
		s.want(s.post("/login", url.Values{"password": {"wrong"}}), 401)
	}
	s.want(s.post("/login", url.Values{"password": {"a"}}), 429)
	s.want(s.get("/admin", "Test-User", "admin", "Test-Password", "b"), 429)
}

func TestAdminPassword(t *testing.T) {
	s := start(t, func(c *config.Config) { c.AdminUser, c.AdminPass = "boss", "pässword" })
	r := s.want(s.get("/admin"), 401)
	if !strings.HasPrefix(r.Header.Get("WWW-Authenticate"), "Basic ") {
		t.Fatal(r.Header)
	}
	s.want(s.get("/admin", "Test-User", "boss", "Test-Password", "no"), 401)
	s.want(s.get("/admin", "Test-User", "admin", "Test-Password", "pässword"), 401)
	s.want(s.post("/admin/reset", nil), 401)
	s.want(s.get("/admin", "Test-User", "boss", "Test-Password", "pässword"), 200)
	s.want(s.get("/"), 200) // the chat stays open
}

func TestAdmin(t *testing.T) {
	s := start(t, nil)
	r := s.want(s.post("/admin/rooms", url.Values{"name": {"garden"}, "description": {"<b>plants</b>"}}), 303)
	page := s.want(s.get(r.Header.Get("Location")), 200)
	if !strings.Contains(page.body, "Created #garden.") || strings.Contains(page.body, "<b>plants") {
		t.Fatal(page.body)
	}
	if r := s.want(s.post("/admin/rooms", url.Values{"name": {"garden"}}), 400); !strings.Contains(r.body, "already exists") {
		t.Fatal(r.body)
	}
	if r := s.want(s.post("/admin/rooms", url.Values{"name": {`"><script>`}}), 400); strings.Contains(r.body, `"><script>`) {
		t.Fatal(r.body)
	}
	f := s.file(s.upload("a.png", png))
	alex, _ := db.NewUser("Alex", 0)
	if _, _, err := s.store.AddMessage(db.NewMessage{Conv: db.RoomConv("garden"), From: alex, UploadID: f.ID}); err != nil {
		t.Fatal(err)
	}
	if page := s.get("/admin"); !strings.Contains(page.body, "1 message · 1 file · 108 B") {
		t.Fatal(page.body)
	}
	s.want(s.post("/admin/rooms/garden/clear", nil), 303)
	s.want(s.get("/"+f.Path), 404)
	for _, name := range []string{"home", "shopping", "random"} {
		s.want(s.post("/admin/rooms/"+name+"/delete", nil), 303)
	}
	s.want(s.post("/admin/rooms/garden/delete", nil), 400)
	s.want(s.post("/admin/rooms/nope/clear", nil), 400)
	s.want(s.get("/admin/reset"), 405) // only POST
	s.want(s.post("/admin/reset", nil), 303)
	var rooms []struct{ Name string }
	if err := json.Unmarshal([]byte(s.get("/api/rooms").body), &rooms); err != nil || len(rooms) != 3 || rooms[0].Name != "home" {
		t.Fatal(rooms, err)
	}
}

func TestOtherWebsites(t *testing.T) {
	s := start(t, nil)
	host := strings.TrimPrefix(s.url, "http://")
	for _, c := range []struct {
		headers []string
		ok      bool
	}{
		{nil, true},
		{[]string{"Origin", s.url}, true},
		{[]string{"Referer", s.url + "/admin"}, true},
		{[]string{"Origin", "https://chat.example", "X-Forwarded-Host", "chat.example"}, true},
		{[]string{"Origin", "https://chat.example", "Sec-Fetch-Site", "same-origin"}, true},
		{[]string{"Origin", "http://evil.example"}, false},
		{[]string{"Origin", "null"}, false},
		{[]string{"Referer", "http://evil.example/" + host}, false},
		{[]string{"Origin", "http://" + host + ".evil.example"}, false},
		{[]string{"Origin", "http://127.0.0.1:1"}, false},
		{[]string{"Sec-Fetch-Site", "cross-site"}, false},
		{[]string{"Sec-Fetch-Site", "same-site", "Origin", s.url}, false},
	} {
		status := 403
		if c.ok {
			status = 303
		}
		s.want(s.post("/admin/reset", nil, c.headers...), status)
		status = 403
		if c.ok {
			status = 101
		}
		if got := s.upgrade(c.headers...); got != status {
			t.Errorf("WebSocket with %v: got %d, want %d", c.headers, got, status)
		}
	}
	s.want(s.upload("a.png", png, "Origin", "http://evil.example"), 403)
	r := httptest.NewRequest("POST", "http://nas/", nil) // a proxy that drops the port
	r.Header.Set("Origin", "http://nas:8080")
	if !sameOrigin(r) {
		t.Error("rejected a proxy that drops the port")
	}
}

func TestUploadHeaders(t *testing.T) {
	s := start(t, nil)
	for _, c := range []struct{ name, data, kind, disposition string }{
		{"a.png", string(png), "image/png", "inline"},
		{"a.jpg", "\xff\xd8\xff\xe0 jpeg", "image/jpeg", "inline"},
		{"a.svg", "<svg onload='alert(1)'></svg>", "application/octet-stream", "attachment"},
		{"a.html", "<script>alert(1)</script>", "application/octet-stream", "attachment"},
		{"a.png", "<script>alert(1)</script>", "application/octet-stream", "attachment"},
		{"a.js", "alert(1)", "application/octet-stream", "attachment"},
		{"a.pdf", "%PDF-1.4", "application/octet-stream", "attachment"},
		{"a.zip", "PK\x03\x04", "application/octet-stream", "attachment"},
	} {
		f := s.file(s.upload(c.name, []byte(c.data)))
		r := s.want(s.get("/"+f.Path), 200)
		h := r.Header
		if h.Get("Content-Type") != c.kind || !strings.HasPrefix(h.Get("Content-Disposition"), c.disposition+";") ||
			h.Get("X-Content-Type-Options") != "nosniff" || !strings.Contains(h.Get("Content-Security-Policy"), "sandbox") || r.body != c.data {
			t.Errorf("%s: %v", c.name, h)
		}
	}
	f := s.file(s.upload(`../x/Fo"to ü.png`, png))
	r := s.want(s.get("/"+f.Path+"?download"), 200)
	if d := r.Header.Get("Content-Disposition"); !strings.HasPrefix(d, "attachment; filename*=utf-8''") || !strings.HasSuffix(d, "%C3%BC.png") {
		t.Error(d)
	}
	if r := s.want(s.get("/"+f.Path, "Range", "bytes=0-3"), 206); r.body != "\x89PNG" {
		t.Errorf("%q", r.body)
	}
}

func TestUploadLimits(t *testing.T) {
	s := start(t, nil)
	full := bytes.Repeat([]byte("x"), 1<<20)
	s.file(s.upload("full.txt", full))
	s.want(s.upload("over.txt", append(full, 'x')), 413)
	s.want(s.upload("empty.txt", nil), 400)
	s.want(s.do("POST", "/api/uploads", strings.NewReader("x")), 400)
	s.want(s.do("POST", "/api/uploads", strings.NewReader("--b\r\n"), "Content-Type", "multipart/form-data; boundary=b"), 400)
	s.want(s.do("POST", "/api/uploads", strings.NewReader("--b--\r\n"), "Content-Type", "multipart/form-data; boundary=b"), 400)
	entries, err := os.ReadDir(filepath.Join(s.dir, "uploads"))
	if err != nil || len(entries) != 1 {
		t.Fatal(entries, err)
	}
}

func TestPathTraversal(t *testing.T) {
	s := start(t, nil)
	for _, path := range []string{"/uploads/..%2fchat.db", "/uploads/%2e%2e%2f.secret", "/uploads/..%5cchat.db", "/uploads/chat.db", "/uploads/", "/uploads/.",
		"/static/..%2f..%2ftemplates/chat.html", "/static/%2e%2e/web.go"} {
		r := s.get(path)
		if r.StatusCode == 200 || strings.Contains(r.body, "SQLite") {
			t.Errorf("%s: %d", path, r.StatusCode)
		}
	}
}

func TestMessagesAPI(t *testing.T) {
	s := start(t, nil)
	alex, _ := db.NewUser("Alex", 0)
	sam, _ := db.NewUser("Sam", 0)
	for _, u := range []db.User{alex, sam} {
		if err := s.store.SaveUser(u); err != nil {
			t.Fatal(err)
		}
	}
	for _, text := range []string{"milk", "bread", "more milk"} {
		if _, _, err := s.store.AddMessage(db.NewMessage{Conv: db.RoomConv("shopping"), From: alex, Text: text}); err != nil {
			t.Fatal(err)
		}
	}
	direct, _ := db.DMConv("alex", "sam")
	if _, _, err := s.store.AddMessage(db.NewMessage{Conv: direct, From: alex, Text: "psst"}); err != nil {
		t.Fatal(err)
	}
	for query, want := range map[string]string{
		"room=shopping":                  "milk,bread,more milk",
		"room=shopping&q=MILK":           "milk,more milk",
		"room=shopping&limit=1":          "more milk+",
		"room=shopping&limit=1&before=3": "bread+",
		"room=home":                      "",
		"user=Sam&dm=ALEX":               "psst",
		"user=Alex&dm=Sam&q=ps":          "psst",
		"user=Kim&dm=Alex":               "",
	} {
		var page struct {
			Messages []db.Message
			More     bool
		}
		r := s.want(s.get("/api/messages?"+query), 200)
		if err := json.Unmarshal([]byte(r.body), &page); err != nil {
			t.Fatal(err)
		}
		var list []string
		for _, m := range page.Messages {
			list = append(list, m.Text)
		}
		got := strings.Join(list, ",")
		if page.More {
			got += "+"
		}
		if got != want {
			t.Errorf("%s: got %q, want %q", query, got, want)
		}
	}
	for _, query := range []string{"", "room=nope", "dm=Sam", "user=Sam&dm=Sam", "room=home&before=x", "room=home&limit=-1"} {
		s.want(s.get("/api/messages?"+query), 400)
	}
}

func TestSecret(t *testing.T) {
	dir := t.TempDir()
	if s, err := LoadSecret("mine", dir); err != nil || string(s) != "mine" {
		t.Fatal(s, err)
	}
	path := filepath.Join(dir, ".secret")
	if _, err := os.Stat(path); err == nil {
		t.Fatal("saved a configured secret")
	}
	a, err := LoadSecret("", dir)
	if err != nil || len(a) != 64 {
		t.Fatal(len(a), err)
	}
	if info, err := os.Stat(path); err != nil || info.Mode().Perm() != 0o600 {
		t.Fatal(info.Mode(), err)
	}
	if b, err := LoadSecret("", dir); err != nil || !bytes.Equal(a, b) {
		t.Fatal("the secret changed", err)
	}
	if err := os.WriteFile(path, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	if c, err := LoadSecret("", dir); err != nil || len(c) != 64 {
		t.Fatal("kept an empty secret", err)
	}
	if info, _ := os.Stat(path); info.Mode().Perm() != 0o600 {
		t.Fatal(info.Mode())
	}
}
