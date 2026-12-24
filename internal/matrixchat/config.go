package matrixchat

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"golang.org/x/net/idna"
)

const ConfigKey = "support.matrix.config"

var (
	ErrUnavailable    = errors.New("matrix support chat is unavailable")
	ErrInvalidProof   = errors.New("invalid Matrix identity proof")
	ErrDenied         = errors.New("matrix support access denied")
	ErrConflict       = errors.New("matrix support binding conflicts with existing state")
	ErrInvalidConfig  = errors.New("invalid Matrix support configuration")
	ErrProfileMissing = errors.New("matrix support profile no longer exists")
)

type Config struct {
	AccessMode         string `json:"access_mode,omitempty"`
	Users              string `json:"user_ids,omitempty"`
	Groups             string `json:"group_ids,omitempty"`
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
	UpdateAtomicInTransaction(context.Context, func(map[string]string, pgx.Tx) (map[string]string, error)) error
}

func loadConfig(ctx context.Context, settings Settings) (Config, error) {
	var c Config
	value, err := settings.Get(ctx, ConfigKey)
	if err != nil {
		return c, ErrUnavailable
	}
	return decodeConfig(value)
}

func decodeConfig(value string) (Config, error) {
	var config Config
	if value != "" && json.Unmarshal([]byte(value), &config) != nil {
		return Config{}, ErrUnavailable
	}
	config = config.withDefaults()
	return config, nil
}

func (c Config) validate() error {
	if err := c.validateAccess(); err != nil {
		return err
	}
	if !c.Enabled && c.HomeserverURL == "" {
		return nil
	}
	for _, origin := range []string{c.HomeserverURL, c.WorkerURL, c.ElementURL} {
		canonical, err := canonicalOrigin(origin)
		if err != nil || origin == "" || origin != canonical {
			return ErrInvalidConfig
		}
	}
	u, err := url.Parse("https://" + c.ServerName)
	if err != nil || u.Host != c.ServerName || u.User != nil || u.Path != "" || u.RawQuery != "" || u.Fragment != "" || !validUserID(c.BotUserID, c.ServerName) {
		return ErrInvalidConfig
	}
	if !validServiceKey(c.WorkerKey) || !validServiceKey(c.AdmissionKey) || c.WorkerKey == c.AdmissionKey {
		return ErrInvalidConfig
	}
	return nil
}

func canonicalOrigin(value string) (string, error) {
	if value == "" {
		return "", nil
	}
	u, err := url.Parse(value)
	if err != nil || u.Scheme != "https" || u.Hostname() == "" || u.User != nil || u.Path != "" && u.Path != "/" || u.RawQuery != "" || u.ForceQuery || u.Fragment != "" || strings.Contains(value, "#") {
		return "", ErrInvalidConfig
	}
	var host string
	if address, parseErr := netip.ParseAddr(u.Hostname()); parseErr == nil {
		host = address.String()
		if address.Is6() {
			host = "[" + host + "]"
		}
	} else {
		host, err = idna.Lookup.ToASCII(u.Hostname())
		if err != nil {
			return "", ErrInvalidConfig
		}
		host = strings.ToLower(host)
	}
	if port := u.Port(); port != "" {
		number, parseErr := strconv.Atoi(port)
		if parseErr != nil || number < 1 || number > 65535 {
			return "", ErrInvalidConfig
		}
		if number != 443 {
			host = net.JoinHostPort(strings.Trim(host, "[]"), strconv.Itoa(number))
		}
	}
	return "https://" + host, nil
}

func validServiceKey(value string) bool {
	if len(value) < 32 || len(value) > 256 {
		return false
	}
	for _, character := range value {
		if character < '!' || character > '~' {
			return false
		}
	}
	return true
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
