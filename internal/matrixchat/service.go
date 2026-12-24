package matrixchat

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/Silo-Server/silo-server/internal/secret"
)

type Authorize func(context.Context, Actor) (pinRevision int64, err error)

type Service struct {
	cipher    *secret.Cipher
	settings  Settings
	store     *Store
	matrix    *MatrixClient
	http      *http.Client
	authorize Authorize
	profile   Authorize
}

func NewService(pool *pgxpool.Pool, settings Settings, client *http.Client, authorize Authorize) *Service {
	svc := &Service{profile: authorize, settings: settings, store: &Store{pool: pool}, matrix: NewMatrixClient(client), http: boundedHTTPClient(client)}
	svc.authorize = func(ctx context.Context, a Actor) (int64, error) {
		c, err := loadConfig(ctx, settings)
		if err != nil {
			return 0, err
		}
		if !svc.allowed(ctx, c, a.UserID, "") {
			return 0, ErrDenied
		}
		return authorize(ctx, a)
	}
	return svc
}

func (s *Service) Configuration(ctx context.Context) (Config, error) {
	return loadConfig(ctx, s.settings)
}

func (s *Service) Configure(ctx context.Context, config Config) (Config, error) {
	return s.ConfigureGuarded(ctx, config, nil)
}

func (s *Service) ConfigureGuarded(ctx context.Context, config Config, guard func(Config) error) (Config, error) {
	config.IssuedWorkerKey, config.IssuedAdmissionKey = "", ""
	err := s.settings.UpdateAtomicInTransaction(ctx, func(values map[string]string, tx pgx.Tx) (map[string]string, error) {
		if tx == nil {
			return nil, ErrUnavailable
		}
		previous, err := decodeConfig(values[ConfigKey])
		if err != nil {
			return nil, err
		}
		if guard != nil {
			if err := guard(previous); err != nil {
				return nil, err
			}
		}
		if config.AccessMode == "" {
			config.AccessMode, config.Users, config.Groups = previous.AccessMode, previous.Users, previous.Groups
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
		for _, origin := range []*string{&config.HomeserverURL, &config.WorkerURL, &config.ElementURL} {
			*origin, err = canonicalOrigin(*origin)
			if err != nil {
				return nil, err
			}
		}
		if err := config.validate(); err != nil {
			return nil, err
		}
		config.Revision = previous.Revision
		if config.Revision == "" || config.HomeserverURL != previous.HomeserverURL || config.ServerName != previous.ServerName || config.BotUserID != previous.BotUserID || config.WorkerURL != previous.WorkerURL {
			config.Revision = uuid.NewString()
		}
		data, err := json.Marshal(config)
		return map[string]string{ConfigKey: string(data)}, err
	})
	return config, err
}

func (s *Service) WorkerConfiguration(ctx context.Context, key string) (Config, error) {
	config, err := s.Configuration(ctx)
	if err != nil {
		return Config{}, err
	}
	if !equalSecret(key, config.AdmissionKey) {
		return Config{}, ErrDenied
	}
	if err := config.validate(); err != nil {
		return Config{}, ErrUnavailable
	}
	config.WorkerKey, config.AdmissionKey = "", ""
	return config, nil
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
	if !s.allowed(ctx, config, a.UserID, mxid) {
		return nil, ErrDenied
	}
	currentPIN, err := s.authorize(ctx, a)
	if err != nil {
		return nil, err
	}
	if currentPIN != pinRevision {
		return nil, ErrDenied
	}
	orphaned, err := s.orphanedIdentity(ctx, a, config.Revision, mxid)
	if err != nil {
		return nil, err
	}
	claim := linkClaim{Actor: a, ConfigRevision: config.Revision, ChallengeHash: digest(challenge), MatrixUserID: mxid, ProofHash: digest(server + "\x00" + token), PINRevision: pinRevision, OrphanedBindingID: orphaned}
	var linked *Link
	err = s.settings.UpdateAtomicInTransaction(ctx, func(values map[string]string, tx pgx.Tx) (map[string]string, error) {
		if tx == nil {
			return nil, ErrUnavailable
		}
		current, readErr := decodeConfig(values[ConfigKey])
		if readErr != nil || !current.Enabled || current.Revision != config.Revision || current.AccessMode != config.AccessMode || current.Users != config.Users || current.Groups != config.Groups {
			return nil, ErrUnavailable
		}
		var linkErr error
		linked, linkErr = s.store.completeLink(ctx, tx, claim)
		return nil, linkErr
	})
	return linked, err
}

func (s *Service) orphanedIdentity(ctx context.Context, actor Actor, revision, mxid string) (string, error) {
	owner, err := s.store.byIdentity(ctx, mxid)
	if err != nil || owner == nil {
		return "", err
	}
	if owner.ConfigRevision != revision || owner.UserID == actor.UserID && owner.ProfileID == actor.ProfileID {
		return "", nil
	}
	_, err = s.profile(ctx, Actor{UserID: owner.UserID, ProfileID: owner.ProfileID})
	if errors.Is(err, ErrProfileMissing) {
		return owner.BindingID, nil
	}
	if errors.Is(err, ErrDenied) {
		return "", nil
	}
	return "", err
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
	if link != nil && (!s.allowed(ctx, config, a.UserID, link.MatrixUserID) || link.ConfigRevision != config.Revision || link.PINRevision != pinRevision) {
		link = nil
	}
	return config, link, nil
}

func (s *Service) Unlink(ctx context.Context, a Actor) error {
	if _, err := s.profile(ctx, a); err != nil {
		return err
	}
	return s.store.unlink(ctx, a)
}

func (s *Service) PurgeProfile(ctx context.Context, userID int, profileID string) error {
	a := Actor{UserID: userID, ProfileID: profileID}
	if s.cipher != nil {
		if err := s.deleteNative(ctx, a); err != nil {
			return err
		}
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
	if link == nil || !s.allowed(ctx, config, link.UserID, link.MatrixUserID) {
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
	if link == nil || !s.allowed(ctx, config, link.UserID, link.MatrixUserID) {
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

// EnrollDevice exchanges public fingerprints over the independent Silo-to-worker
// channel. The browser never receives service credentials or signing secrets.
type Enrollment struct {
	Operation string `json:"operation"`
	BindingID string `json:"binding_id"`
	RoomID    string `json:"room_id"`
	Sender    string `json:"sender"`
	Device    string `json:"device"`
	Master    string `json:"master"`
	BotMaster string `json:"bot_master"`
}

func (s *Service) EnrollDevice(ctx context.Context, a Actor, binding, device, master, botMaster string) error {
	config, link, err := s.Connection(ctx, a)
	if err != nil {
		return err
	}
	if a.SessionID == "" || link == nil || link.BindingID != binding || link.RoomID == "" || device == "" || master == botMaster {
		return ErrDenied
	}
	proof := Enrollment{"verify-device", binding, link.RoomID, link.MatrixUserID, device, master, botMaster}
	data, _ := json.Marshal(proof) // a struct of strings always encodes
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, config.WorkerURL+"/room-bindings", bytes.NewReader(data))
	if err != nil {
		return ErrUnavailable
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-Silo-Support-Worker-Key", config.WorkerKey)
	resp, err := s.http.Do(req)
	if err != nil {
		return ErrUnavailable
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode == http.StatusForbidden {
		return ErrDenied
	}
	if resp.StatusCode != http.StatusNoContent {
		return ErrUnavailable
	}
	_, fresh, err := s.Connection(ctx, a)
	if err != nil || fresh == nil || fresh.BindingID != binding || fresh.RoomID != link.RoomID {
		return ErrDenied
	}
	return nil
}

// PersistPilot snapshots the original restricted audience before a later
// upgrade can remove the pilot build flag. Never replace an admin selection.
func (s *Service) PersistPilot(ctx context.Context) error {
	if pilotPair == "" {
		return nil
	}
	return s.settings.UpdateAtomicInTransaction(ctx, func(values map[string]string, tx pgx.Tx) (map[string]string, error) {
		raw := values[ConfigKey]
		var c Config
		if raw == "" {
			return nil, nil
		}
		if json.Unmarshal([]byte(raw), &c) != nil {
			return nil, ErrUnavailable
		}
		if c.AccessMode != "" {
			return nil, nil
		}
		c = c.withDefaults()
		if c.validateAccess() != nil {
			return nil, ErrInvalidConfig
		}
		data, err := json.Marshal(c)
		return map[string]string{ConfigKey: string(data)}, err
	})
}
