package matrixchat

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"
)

type Authorize func(context.Context, Actor) (pinRevision int64, err error)

type Service struct {
	settings  Settings
	store     *Store
	matrix    *MatrixClient
	http      *http.Client
	authorize Authorize
}

func NewService(pool *pgxpool.Pool, settings Settings, client *http.Client, authorize Authorize) *Service {
	return &Service{settings: settings, store: &Store{pool: pool}, matrix: NewMatrixClient(client), http: boundedHTTPClient(client), authorize: authorize}
}

func (s *Service) Configuration(ctx context.Context) (Config, error) {
	return loadConfig(ctx, s.settings)
}

func (s *Service) Configure(ctx context.Context, config Config) (Config, error) {
	err := s.settings.UpdateValueAtomic(ctx, ConfigKey, func(value string) (string, error) {
		var previous Config
		if value != "" && json.Unmarshal([]byte(value), &previous) != nil {
			return "", ErrUnavailable
		}
		if config.WorkerKey == "" {
			config.WorkerKey = previous.WorkerKey
		}
		if config.AdmissionKey == "" {
			config.AdmissionKey = previous.AdmissionKey
		}
		if config.WorkerKey == "" {
			config.WorkerKey = randomToken()
			config.IssuedWorkerKey = config.WorkerKey
		}
		if config.AdmissionKey == "" {
			config.AdmissionKey = randomToken()
			config.IssuedAdmissionKey = config.AdmissionKey
		}
		config.HomeserverURL = strings.TrimRight(config.HomeserverURL, "/")
		config.WorkerURL = strings.TrimRight(config.WorkerURL, "/")
		config.ElementURL = strings.TrimRight(config.ElementURL, "/")
		if err := config.validate(); err != nil {
			return "", err
		}
		config.Revision = previous.Revision
		if config.Revision == "" || config.HomeserverURL != previous.HomeserverURL || config.ServerName != previous.ServerName || config.BotUserID != previous.BotUserID || config.WorkerURL != previous.WorkerURL {
			config.Revision = uuid.NewString()
		}
		data, err := json.Marshal(config)
		return string(data), err
	})
	return config, err
}

func (s *Service) active(ctx context.Context) (Config, error) {
	config, err := s.Configuration(ctx)
	if err != nil || !config.Enabled || config.Revision == "" || config.validate() != nil {
		return Config{}, ErrUnavailable
	}
	return config, nil
}

func (s *Service) Enabled(ctx context.Context) (bool, error) {
	config, err := s.Configuration(ctx)
	if err != nil {
		return false, err
	}
	return config.Enabled && config.Revision != "" && config.validate() == nil, nil
}

type Challenge struct {
	Challenge string `json:"challenge"`
	ExpiresIn int    `json:"expires_in"`
}

func (s *Service) BeginLink(ctx context.Context, a Actor) (Challenge, error) {
	config, err := s.active(ctx)
	if err != nil {
		return Challenge{}, err
	}
	if a.SessionID == "" {
		return Challenge{}, ErrDenied
	}
	if _, err = s.authorize(ctx, a); err != nil {
		return Challenge{}, err
	}
	challenge := Challenge{Challenge: randomToken(), ExpiresIn: 300}
	if err = s.store.beginLink(ctx, a, config.Revision, challenge.Challenge); err != nil {
		return Challenge{}, err
	}
	return challenge, nil
}

func (s *Service) CompleteLink(ctx context.Context, a Actor, challenge, server, token string) (*Link, error) {
	config, err := s.active(ctx)
	if err != nil {
		return nil, err
	}
	if a.SessionID == "" {
		return nil, ErrDenied
	}
	pinRevision, err := s.authorize(ctx, a)
	if err != nil {
		return nil, err
	}
	if err = s.store.checkChallenge(ctx, a, config.Revision, challenge); err != nil {
		return nil, err
	}
	mxid, err := s.matrix.VerifyIdentity(ctx, config, server, token)
	if err != nil {
		return nil, err
	}
	return s.store.completeLink(ctx, a, config.Revision, challenge, mxid, server+"\x00"+token, pinRevision)
}

func (s *Service) Connection(ctx context.Context, a Actor) (Config, *Link, error) {
	config, err := s.active(ctx)
	if err != nil {
		return Config{}, nil, err
	}
	pinRevision, err := s.authorize(ctx, a)
	if err != nil {
		return Config{}, nil, err
	}
	link, err := s.store.connection(ctx, a)
	if err != nil {
		return Config{}, nil, err
	}
	if link != nil && (link.ConfigRevision != config.Revision || link.PINRevision != pinRevision) {
		link = nil
	}
	return config, link, nil
}

func (s *Service) Unlink(ctx context.Context, a Actor) error {
	if _, err := s.authorize(ctx, a); err != nil {
		return err
	}
	return s.store.unlink(ctx, a)
}

type RoomRequest struct {
	BindingID    string    `json:"binding_id"`
	MatrixUserID string    `json:"matrix_user_id"`
	Challenge    string    `json:"challenge"`
	ExpiresAt    time.Time `json:"expires_at"`
}

func (s *Service) RequestRoom(ctx context.Context, a Actor) (*Link, error) {
	config, link, err := s.Connection(ctx, a)
	if err != nil {
		return nil, err
	}
	if link == nil {
		return nil, ErrDenied
	}
	request, err := s.store.requestRoom(ctx, a, config.Revision)
	if err != nil {
		return nil, err
	}
	if request != nil {
		if err = s.dispatchRoom(ctx, config, request); err != nil {
			return nil, err
		}
	}
	return s.store.connection(ctx, a)
}

func (s *Service) dispatchRoom(ctx context.Context, config Config, request *RoomRequest) error {
	data, err := json.Marshal(request)
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, config.WorkerURL+"/room-bindings", bytes.NewReader(data))
	if err != nil {
		return ErrUnavailable
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-Silo-Support-Worker-Key", config.WorkerKey)
	response, err := s.http.Do(req)
	if err != nil {
		return ErrUnavailable
	}
	defer func() { _ = response.Body.Close() }()
	_, _ = io.Copy(io.Discard, io.LimitReader(response.Body, 8192))
	if response.StatusCode != http.StatusAccepted {
		return ErrUnavailable
	}
	return nil
}

type RoomCompletion struct {
	BindingID string `json:"binding_id"`
	Challenge string `json:"challenge"`
	RoomID    string `json:"room_id"`
}

type RoomAuthorization struct {
	Allowed      bool   `json:"allowed"`
	BindingID    string `json:"binding_id,omitempty"`
	MatrixUserID string `json:"matrix_user_id,omitempty"`
	RoomID       string `json:"room_id,omitempty"`
}

func (s *Service) CheckRoom(ctx context.Context, key, bindingID, challenge string) (RoomAuthorization, error) {
	config, err := s.active(ctx)
	if err != nil {
		return RoomAuthorization{}, err
	}
	if !equalSecret(key, config.AdmissionKey) {
		return RoomAuthorization{}, ErrDenied
	}
	if _, err = uuid.Parse(bindingID); err != nil || len(challenge) < 32 || len(challenge) > 128 {
		return RoomAuthorization{}, ErrDenied
	}
	link, err := s.store.roomAuthority(ctx, bindingID, challenge, config.Revision)
	if err != nil {
		return RoomAuthorization{}, err
	}
	if link == nil {
		return RoomAuthorization{}, nil
	}
	revision, err := s.authorize(ctx, Actor{UserID: link.UserID, ProfileID: link.ProfileID})
	if err != nil {
		return RoomAuthorization{}, err
	}
	if revision != link.PINRevision {
		return RoomAuthorization{}, nil
	}
	return RoomAuthorization{Allowed: true, BindingID: link.BindingID, MatrixUserID: link.MatrixUserID, RoomID: link.RoomID}, nil
}

func (s *Service) CompleteRoom(ctx context.Context, key string, completion RoomCompletion) error {
	config, err := s.active(ctx)
	if err != nil {
		return err
	}
	if !equalSecret(key, config.AdmissionKey) {
		return ErrDenied
	}
	if _, err = uuid.Parse(completion.BindingID); err != nil || len(completion.Challenge) < 32 || len(completion.Challenge) > 128 || len(completion.RoomID) < 2 || len(completion.RoomID) > 255 || !strings.HasPrefix(completion.RoomID, "!") || strings.ContainsAny(completion.RoomID, " \t\r\n/?#") {
		return ErrDenied
	}
	permission, err := s.CheckRoom(ctx, key, completion.BindingID, completion.Challenge)
	if err != nil {
		return err
	}
	if !permission.Allowed {
		return ErrDenied
	}
	return s.store.completeRoom(ctx, config.Revision, completion)
}

type AdmissionRequest struct {
	Sender string `json:"sender"`
	Bot    string `json:"bot"`
	RoomID string `json:"room_id"`
}

type Admission struct {
	Admitted  bool   `json:"admitted"`
	BindingID string `json:"binding_id,omitempty"`
}

func (s *Service) Admit(ctx context.Context, key string, request AdmissionRequest) (Admission, error) {
	config, err := s.Configuration(ctx)
	if err != nil {
		return Admission{}, err
	}
	if !equalSecret(key, config.AdmissionKey) {
		return Admission{}, ErrDenied
	}
	if !config.Enabled || request.Bot != config.BotUserID {
		return Admission{}, nil
	}
	if err = config.validate(); err != nil {
		return Admission{}, err
	}
	link, err := s.store.byRoom(ctx, request.Sender, request.RoomID, config.Revision)
	if err != nil {
		return Admission{}, err
	}
	if link == nil {
		return Admission{}, nil
	}
	revision, err := s.authorize(ctx, Actor{UserID: link.UserID, ProfileID: link.ProfileID})
	if err != nil {
		return Admission{}, err
	}
	if revision != link.PINRevision {
		return Admission{}, nil
	}
	return Admission{Admitted: true, BindingID: link.BindingID}, nil
}
