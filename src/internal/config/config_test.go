package config

import "testing"

func env(m map[string]string) func(string) string { return func(k string) string { return m[k] } }

func TestDefaults(t *testing.T) {
	c, err := load(env(nil))
	if err != nil {
		t.Fatal(err)
	}
	want := Config{Host: "0.0.0.0", Port: 5000, DataDir: "/data", Title: "Home Chat", AdminUser: "admin", MaxUploadMB: 25}
	if c != want {
		t.Fatalf("got %+v, want %+v", c, want)
	}
	if c.MaxUploadBytes() != 25*1024*1024 {
		t.Fatal(c.MaxUploadBytes())
	}
}

func TestBasePath(t *testing.T) {
	for in, want := range map[string]string{"": "", "/": "", "/chat": "/chat", "chat/": "/chat", "/a/b/": "/a/b"} {
		if c, err := load(env(map[string]string{"BASE_PATH": in})); err != nil || c.BasePath != want {
			t.Errorf("%q: got %q, %v", in, c.BasePath, err)
		}
	}
	for _, in := range []string{"/a b", "/a/../b", "/..", "//x//y", `/"><script>`} {
		if c, err := load(env(map[string]string{"BASE_PATH": in})); err == nil {
			t.Errorf("%q was accepted as %q", in, c.BasePath)
		}
	}
}

func TestInvalidNumbers(t *testing.T) {
	for _, m := range []map[string]string{{"PORT": "0"}, {"PORT": "70000"}, {"PORT": "x"}, {"MAX_UPLOAD_MB": "0"}, {"MAX_UPLOAD_MB": "-3"}, {"MAX_UPLOAD_MB": "1.5"}} {
		if _, err := load(env(m)); err == nil {
			t.Errorf("%v was accepted", m)
		}
	}
}
