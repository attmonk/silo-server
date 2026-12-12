package matrixchat

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
	"strings"
	"time"
)

const ConfigKey = "support.matrix.config"

var (
	ErrUnavailable   = errors.New("matrix support chat is unavailable")
	ErrInvalidProof  = errors.New("invalid Matrix identity proof")
	ErrDenied        = errors.New("matrix support access denied")
	ErrConflict      = errors.New("matrix support binding conflicts with existing state")
	ErrInvalidConfig = errors.New("invalid Matrix support configuration")
)

type Config struct {
	Enabled            bool   `json:"enabled"`
	HomeserverURL      string `json:"homeserver_url"`
	ServerName         string `json:"server_name"`
	BotUserID          string `json:"bot_user_id"`
	ElementURL         string `json:"element_url"`
	WorkerURL          string `json:"worker_url"`
	WorkerKey          string `json:"worker_key"`
	AdmissionKey       string `json:"admission_key"`
	Revision           string `json:"revision"`
	IssuedWorkerKey    string `json:"-"`
	IssuedAdmissionKey string `json:"-"`
}

type Settings interface {
	Get(context.Context, string) (string, error)
	UpdateValueAtomic(context.Context, string, func(string) (string, error)) error
}

func loadConfig(ctx context.Context, settings Settings) (Config, error) {
	var c Config
	value, err := settings.Get(ctx, ConfigKey)
	if err != nil {
		return c, ErrUnavailable
	}
	if value == "" {
		return c, nil
	}
	if json.Unmarshal([]byte(value), &c) != nil {
		return Config{}, ErrUnavailable
	}
	return c, nil
}

func (c Config) validate() error {
	if !c.Enabled && c.HomeserverURL == "" {
		return nil
	}
	for _, origin := range []string{c.HomeserverURL, c.WorkerURL, c.ElementURL} {
		u, err := url.Parse(origin)
		if err != nil || u.Scheme != "https" || u.Hostname() == "" || u.User != nil || origin != "https://"+u.Host {
			return ErrInvalidConfig
		}
	}
	u, err := url.Parse("https://" + c.ServerName)
	if err != nil || u.Host != c.ServerName || u.User != nil || u.Path != "" || u.RawQuery != "" || u.Fragment != "" || !validUserID(c.BotUserID, c.ServerName) {
		return ErrInvalidConfig
	}
	if len(c.WorkerKey) < 32 || len(c.AdmissionKey) < 32 || c.WorkerKey == c.AdmissionKey {
		return ErrInvalidConfig
	}
	return nil
}

func validUserID(value, server string) bool {
	if len(value) < 4 || len(value) > 255 || !strings.HasPrefix(value, "@") || strings.ContainsAny(value, " \t\r\n?#") {
		return false
	}
	local, domain, ok := strings.Cut(value[1:], ":")
	if !ok || local == "" || domain != server {
		return false
	}
	for _, character := range local {
		if character >= 'a' && character <= 'z' || character >= '0' && character <= '9' || strings.ContainsRune("._=-/+", character) {
			continue
		}
		return false
	}
	return true
}

func randomToken() string {
	return rand.Text() + rand.Text()
}

func digest(value string) []byte {
	sum := sha256.Sum256([]byte(value))
	return sum[:]
}

func equalSecret(given, expected string) bool {
	return expected != "" && subtle.ConstantTimeCompare(digest(given), digest(expected)) == 1
}

func boundedHTTPClient(client *http.Client) *http.Client {
	if client == nil {
		client = http.DefaultClient
	}
	bounded := *client
	bounded.Timeout = 10 * time.Second
	bounded.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	return &bounded
}
