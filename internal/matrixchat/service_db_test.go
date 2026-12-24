package matrixchat_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/Silo-Server/silo-server/internal/apiv2"
	"github.com/Silo-Server/silo-server/internal/matrixchat"
	"github.com/Silo-Server/silo-server/internal/serversettings"
)

func supportTestPool(t *testing.T) *pgxpool.Pool {
	t.Helper()
	dsn := os.Getenv("SILO_TEST_DATABASE_URL")
	if dsn == "" {
		t.Skip("SILO_TEST_DATABASE_URL is not set")
	}
	ctx := t.Context()
	admin, err := pgxpool.New(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(admin.Close)
	schema := "matrixchat_" + strings.ReplaceAll(uuid.NewString(), "-", "")
	quoted := pgx.Identifier{schema}.Sanitize()
	if _, err = admin.Exec(ctx, "CREATE SCHEMA "+quoted); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _, _ = admin.Exec(context.WithoutCancel(ctx), "DROP SCHEMA "+quoted+" CASCADE") })
	cfg, err := pgxpool.ParseConfig(dsn)
	if err != nil {
		t.Fatal(err)
	}
	cfg.ConnConfig.RuntimeParams["search_path"] = schema
	pool, err := pgxpool.NewWithConfig(ctx, cfg)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pool.Close)
	_, err = pool.Exec(ctx, `CREATE TABLE users (id integer PRIMARY KEY);
CREATE TABLE server_settings (key text PRIMARY KEY, value text NOT NULL, updated_at timestamptz DEFAULT now());
INSERT INTO users VALUES (1),(2);`)
	if err != nil {
		t.Fatal(err)
	}
	migration, err := os.ReadFile("../../migrations/sql/20261212054846_add_matrix_support_chat.sql")
	if err != nil {
		t.Fatal(err)
	}
	_, err = pool.Exec(ctx, strings.Split(string(migration), "-- +goose Down")[0])
	if err != nil {
		t.Fatal(err)
	}
	return pool
}

func TestVerifiedRoomAdmissionAndRevocationDB(t *testing.T) { //nolint:funlen,gocyclo // one ordered scenario with a fake worker
	pool := supportTestPool(t)
	var request matrixchat.RoomRequest
	var workerKey string
	hs := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/room-bindings" { //nolint:nestif // the fake worker checks each enrollment field in turn
			workerKey = r.Header.Get("X-Silo-Support-Worker-Key")
			var raw json.RawMessage
			if err := json.NewDecoder(r.Body).Decode(&raw); err != nil {
				t.Error(err)
			}
			var proof matrixchat.Enrollment
			if json.Unmarshal(raw, &proof) == nil && proof.Operation == "verify-device" {
				if proof.Sender != "@alice:example.test" || proof.RoomID != "!room:example.test" || proof.BindingID != request.BindingID || proof.Device != "BROWSER" {
					t.Error("unexpected identity")
				}
				w.WriteHeader(204)
				return
			}
			if err := json.Unmarshal(raw, &request); err != nil {
				t.Error(err)
			}
			w.WriteHeader(http.StatusAccepted)
			return
		}
		_, _ = w.Write([]byte(`{"sub":"@alice:example.test"}`))
	}))
	t.Cleanup(hs.Close)
	revision := int64(7)
	svc := matrixchat.NewService(pool, serversettings.NewServerSettingsRepo(pool), hs.Client(), func(_ context.Context, a matrixchat.Actor) (int64, error) {
		if a.UserID != 1 || a.ProfileID != "alice" {
			return 0, matrixchat.ErrDenied
		}
		return revision, nil
	})
	cfg, err := svc.Configure(t.Context(), matrixchat.Config{Enabled: true, HomeserverURL: hs.URL, ServerName: "example.test", BotUserID: "@support:example.test", ElementURL: hs.URL, WorkerURL: hs.URL})
	if err != nil {
		t.Fatal(err)
	}
	actor := matrixchat.Actor{UserID: 1, ProfileID: "alice", SessionID: "login-alice"}
	challenge, err := svc.BeginLink(t.Context(), actor)
	if err != nil {
		t.Fatal(err)
	}
	wrongSession := actor
	wrongSession.SessionID = "another-login"
	_, err = svc.CompleteLink(t.Context(), wrongSession, challenge.Challenge, "example.test", "proof-a")
	if !errors.Is(err, matrixchat.ErrInvalidProof) {
		t.Fatalf("cross-session challenge: %v", err)
	}
	link, err := svc.CompleteLink(t.Context(), actor, challenge.Challenge, "example.test", "proof-a")
	if err != nil || link.MatrixUserID != "@alice:example.test" {
		t.Fatalf("link: %+v %v", link, err)
	}
	_, err = svc.RequestRoom(t.Context(), actor)
	if err != nil || request.BindingID != link.BindingID || workerKey != cfg.WorkerKey || len(request.Challenge) < 32 {
		t.Fatalf("worker bootstrap: %+v %v", request, err)
	}
	callback := matrixchat.RoomCompletion{BindingID: request.BindingID, Challenge: request.Challenge, RoomID: "!room:example.test"}
	router := apiv2.NewHandler(apiv2.Dependencies{MatrixSupport: svc})
	t.Run("pending room requires current authorization", func(t *testing.T) { assertRoomBootstrap(t, router, cfg.AdmissionKey, request, true, "") })
	receipt := callSupportWorker(t, router, "/room-bindings/complete", cfg.AdmissionKey, callback)
	if receipt.Code != http.StatusNoContent {
		t.Fatalf("room callback: %d %s", receipt.Code, receipt.Body.String())
	}
	t.Run("completed room is reconciled", func(t *testing.T) { assertRoomBootstrap(t, router, cfg.AdmissionKey, request, true, callback.RoomID) })
	if err := svc.CompleteRoom(t.Context(), cfg.AdmissionKey, callback); err != nil {
		t.Fatalf("callback replay: %v", err)
	}
	t.Run("Enrollment requires a live profile and binding", func(t *testing.T) {
		enroll := func(id string) error {
			return svc.EnrollDevice(t.Context(), actor, id, "BROWSER", strings.Repeat("a", 43), strings.Repeat("b", 43))
		}
		if !errors.Is(enroll(uuid.NewString()), matrixchat.ErrDenied) {
			t.Fatal("accepted different binding")
		}
		if err := enroll(link.BindingID); err != nil {
			t.Fatal(err)
		}
		if _, err := pool.Exec(t.Context(), "ALTER TABLE users ADD enabled boolean DEFAULT true, ADD access_group_id integer DEFAULT 14"); err != nil {
			t.Fatal(err)
		}
		restricted := cfg
		restricted.AccessMode = "selected"
		restricted.Groups = "14"
		if _, err := svc.Configure(t.Context(), restricted); err != nil {
			t.Fatal(err)
		}
		if err := enroll(link.BindingID); err != nil {
			t.Fatal(err)
		}
		if _, err := pool.Exec(t.Context(), "UPDATE users SET access_group_id=NULL"); err != nil {
			t.Fatal(err)
		}
		if !errors.Is(enroll(link.BindingID), matrixchat.ErrDenied) {
			t.Fatal("enrolled after group removal")
		}
		cfg.AccessMode = "all"
		if _, err := svc.Configure(t.Context(), cfg); err != nil {
			t.Fatal(err)
		}
	})
	bad := callback
	bad.RoomID = "!different:example.test"
	if err := svc.CompleteRoom(t.Context(), cfg.AdmissionKey, bad); !errors.Is(err, matrixchat.ErrConflict) {
		t.Fatalf("room replaced: %v", err)
	}
	input := matrixchat.AdmissionRequest{Sender: link.MatrixUserID, Bot: cfg.BotUserID, RoomID: callback.RoomID}
	if _, err = svc.Admit(t.Context(), "wrong-worker-key", input); !errors.Is(err, matrixchat.ErrDenied) {
		t.Fatalf("invalid service identity: %v", err)
	}
	receipt = callSupportWorker(t, router, "/admission", cfg.AdmissionKey, input)
	var admission matrixchat.Admission
	if receipt.Code != http.StatusOK {
		t.Fatalf("admission: %d %s", receipt.Code, receipt.Body.String())
	}
	if err = json.Unmarshal(receipt.Body.Bytes(), &admission); err != nil {
		t.Fatal(err)
	}
	if !admission.Admitted || admission.BindingID != link.BindingID {
		t.Fatalf("admission: %+v", admission)
	}
	input.Sender = "@other:example.test"
	admission, err = svc.Admit(t.Context(), cfg.AdmissionKey, input)
	if err != nil || admission.Admitted {
		t.Fatal("foreign sender admitted")
	}
	input.Sender = link.MatrixUserID
	revision++
	admission, err = svc.Admit(t.Context(), cfg.AdmissionKey, input)
	if err != nil || admission.Admitted {
		t.Fatal("changed profile authority admitted")
	}
	revision--
	assertSupportRevocation(t, svc, actor, cfg.AdmissionKey, callback, input)
	t.Run("unlinked bootstrap is revoked", func(t *testing.T) { assertRoomBootstrap(t, router, cfg.AdmissionKey, request, false, "") })
}

func TestMatrixIdentityClaimConcurrencyDB(t *testing.T) {
	pool := supportTestPool(t)
	hs := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write([]byte(`{"sub":"@shared:example.test"}`)) }))
	t.Cleanup(hs.Close)
	svc := matrixchat.NewService(pool, serversettings.NewServerSettingsRepo(pool), hs.Client(), func(context.Context, matrixchat.Actor) (int64, error) { return 0, nil })
	_, err := svc.Configure(t.Context(), matrixchat.Config{Enabled: true, HomeserverURL: hs.URL, ServerName: "example.test", BotUserID: "@support:example.test", ElementURL: hs.URL, WorkerURL: hs.URL})
	if err != nil {
		t.Fatal(err)
	}
	actors := []matrixchat.Actor{{UserID: 1, ProfileID: "one", SessionID: "session-one"}, {UserID: 2, ProfileID: "two", SessionID: "session-two"}}
	challenges := make([]matrixchat.Challenge, 2)
	for i, a := range actors {
		challenges[i], err = svc.BeginLink(t.Context(), a)
		if err != nil {
			t.Fatal(err)
		}
	}
	var wg sync.WaitGroup
	errorsByActor := make([]error, 2)
	for i, a := range actors {
		wg.Go(func() {
			_, errorsByActor[i] = svc.CompleteLink(t.Context(), a, challenges[i].Challenge, "example.test", a.SessionID+"-proof")
		})
	}
	wg.Wait()
	var winners, conflicts int
	for _, err := range errorsByActor {
		if err == nil {
			winners++
		} else if errors.Is(err, matrixchat.ErrConflict) {
			conflicts++
		} else {
			t.Fatal(err)
		}
	}
	if winners != 1 || conflicts != 1 {
		t.Fatalf("identity claims: winners=%d conflicts=%d", winners, conflicts)
	}
	challenge, err := svc.BeginLink(t.Context(), actors[0])
	if err != nil {
		t.Fatal(err)
	}
	_, err = pool.Exec(t.Context(), `UPDATE support_matrix_link_challenges SET expires_at=now()-interval '1 second'`)
	if err != nil {
		t.Fatal(err)
	}
	_, err = svc.CompleteLink(t.Context(), actors[0], challenge.Challenge, "example.test", "expired-proof")
	if !errors.Is(err, matrixchat.ErrInvalidProof) {
		t.Fatalf("expired identity challenge: %v", err)
	}
}

func assertSupportRevocation(t *testing.T, svc *matrixchat.Service, actor matrixchat.Actor, key string, callback matrixchat.RoomCompletion, input matrixchat.AdmissionRequest) {
	t.Helper()
	var err error
	if err = svc.Unlink(t.Context(), actor); err != nil {
		t.Fatal(err)
	}
	admission, err := svc.Admit(t.Context(), key, input)
	if err != nil || admission.Admitted {
		t.Fatal("unlinked sender admitted")
	}
	if err = svc.CompleteRoom(t.Context(), key, callback); !errors.Is(err, matrixchat.ErrDenied) {
		t.Fatalf("callback resurrected link: %v", err)
	}
	challenge, err := svc.BeginLink(t.Context(), actor)
	if err != nil {
		t.Fatal(err)
	}
	_, err = svc.CompleteLink(t.Context(), actor, challenge.Challenge, "example.test", "proof-a")
	if !errors.Is(err, matrixchat.ErrInvalidProof) {
		t.Fatalf("reused identity proof: %v", err)
	}
}

func callSupportWorker(t *testing.T, handler http.Handler, path, key string, body any) *httptest.ResponseRecorder {
	t.Helper()
	data, err := json.Marshal(body)
	if err != nil {
		t.Fatal(err)
	}
	req := httptest.NewRequest(http.MethodPost, apiv2.Prefix+"/support-chat"+path, bytes.NewReader(data))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-Silo-Support-Key", key)
	receipt := httptest.NewRecorder()
	handler.ServeHTTP(receipt, req)
	if receipt.Header().Get("Cache-Control") != "no-store" {
		t.Fatal("worker decision was cacheable")
	}
	return receipt
}

func assertRoomBootstrap(t *testing.T, handler http.Handler, key string, request matrixchat.RoomRequest, allowed bool, roomID string) {
	t.Helper()
	receipt := callSupportWorker(t, handler, "/room-bindings/check", key, map[string]string{"binding_id": request.BindingID, "challenge": request.Challenge})
	if receipt.Code != http.StatusOK {
		t.Fatalf("bootstrap authorization: %d %s", receipt.Code, receipt.Body.String())
	}
	var result struct {
		Allowed      bool            `json:"allowed"`
		BindingID    string          `json:"binding_id"`
		MatrixUserID string          `json:"matrix_user_id"`
		RoomID       json.RawMessage `json:"room_id"`
	}
	if err := json.Unmarshal(receipt.Body.Bytes(), &result); err != nil {
		t.Fatal(err)
	}
	if result.Allowed != allowed {
		t.Fatalf("bootstrap allowed=%v, expected %v", result.Allowed, allowed)
	}
	if allowed && (result.BindingID != request.BindingID || result.MatrixUserID != request.MatrixUserID) {
		t.Fatal("bootstrap identity mismatch")
	}
	if roomID == "" {
		if len(result.RoomID) != 0 {
			t.Fatal("pending or denied bootstrap exposed a room")
		}
		return
	}
	var got string
	if err := json.Unmarshal(result.RoomID, &got); err != nil || got != roomID {
		t.Fatalf("canonical receipt: %q %v", got, err)
	}
}
