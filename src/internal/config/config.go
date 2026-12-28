// Package config reads the settings of the chat server from the environment.
package config

import (
	"fmt"
	"os"
	"regexp"
	"strconv"
	"strings"
)

type Config struct {
	Host         string
	Port         int
	DataDir      string
	Title        string
	BasePath     string // "" or "/chat", never with a slash at the end
	ChatPassword string
	SecretKey    string
	AdminUser    string
	AdminPass    string
	MaxUploadMB  int64
}

// MaxUploadBytes is the largest accepted file.
func (c Config) MaxUploadBytes() int64 { return c.MaxUploadMB << 20 }

var basePath = regexp.MustCompile(`^(/[A-Za-z0-9._~-]+)*$`)

// Load reads the process environment.
func Load() (Config, error) { return load(os.Getenv) }

func load(getenv func(string) string) (Config, error) {
	// Compose files often pass empty values, so empty means default.
	text := func(name, def string) string {
		if v := strings.TrimSpace(getenv(name)); v != "" {
			return v
		}
		return def
	}
	number := func(name string, def, low, high int) (int, error) {
		v := text(name, strconv.Itoa(def))
		n, err := strconv.Atoi(v)
		if err != nil || n < low || n > high {
			return 0, fmt.Errorf("%s must be a number from %d to %d, got %q", name, low, high, v)
		}
		return n, nil
	}
	c := Config{
		Host:    text("HOST", "0.0.0.0"),
		DataDir: text("DATA_DIR", "/data"),
		Title:   text("APP_TITLE", "Home Chat"),
		// Passwords keep their spaces.
		ChatPassword: getenv("CHAT_PASSWORD"),
		SecretKey:    getenv("SECRET_KEY"),
		AdminUser:    text("ADMIN_USER", "admin"),
		AdminPass:    getenv("ADMIN_PASSWORD"),
	}
	var err error
	if c.Port, err = number("PORT", 5000, 1, 65535); err != nil {
		return c, err
	}
	mb, err := number("MAX_UPLOAD_MB", 25, 1, 100_000)
	if err != nil {
		return c, err
	}
	c.MaxUploadMB = int64(mb)
	if p := strings.Trim(text("BASE_PATH", ""), "/"); p != "" {
		c.BasePath = "/" + p
	}
	if !basePath.MatchString(c.BasePath) || strings.Contains(c.BasePath+"/", "/./") || strings.Contains(c.BasePath+"/", "/../") {
		return c, fmt.Errorf("BASE_PATH must look like /chat, got %q", c.BasePath)
	}
	return c, nil
}
