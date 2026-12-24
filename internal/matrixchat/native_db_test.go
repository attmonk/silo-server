package matrixchat_test

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"

	"github.com/google/uuid"

	"github.com/Silo-Server/silo-server/internal/matrixchat"
	"github.com/Silo-Server/silo-server/internal/secret"
	"github.com/Silo-Server/silo-server/internal/serversettings"
)

func TestNativeSupportDB(t *testing.T) { //nolint:gocyclo // one ordered scenario against a shared database
	ctx := t.Context()
	pool := supportTestPool(t)
	migration, err := os.ReadFile("../../migrations/sql/20261217071108_add_native_support.sql")
	if err != nil {
		t.Fatal(err)
	}
	_, err = pool.Exec(ctx, strings.Split(string(migration), "-- +goose Down")[0]+`
 CREATE TABLE auth_sessions(id text PRIMARY KEY,user_id integer,revoked_at timestamptz,expires_at timestamptz);
 INSERT INTO auth_sessions VALUES('login',1,null,now()+interval '1 hour'),('other',2,null,now()+interval '1 hour');
 INSERT INTO support_native_access(user_id) VALUES (1);`)
	if err != nil {
		t.Fatal(err)
	}
	var key string
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var job map[string]string
		if r.URL.Path != "/native-chat" || r.Header.Get("X-Silo-Support-Worker-Key") != key || json.NewDecoder(r.Body).Decode(&job) != nil || job["conversation"] == "" || job["revision"] == "" {
			t.Error("bad worker request")
			w.WriteHeader(403)
			return
		}
		if job["text"] != "" {
			w.WriteHeader(202)
			return
		}
		_, _ = w.Write([]byte(`{"reply":"fixture answer"}`))
	}))
	defer server.Close()
	svc := matrixchat.NewService(pool, serversettings.NewServerSettingsRepo(pool), server.Client(), func(context.Context, matrixchat.Actor) (int64, error) { return 1, nil })
	cipher, err := secret.New(make([]byte, 32))
	if err != nil {
		t.Fatal(err)
	}
	svc.EnableNative(ctx, cipher)
	cfg, err := svc.Configure(ctx, matrixchat.Config{Enabled: true, HomeserverURL: server.URL, ServerName: "example.test", BotUserID: "@support:example.test", ElementURL: server.URL, WorkerURL: server.URL})
	if err != nil {
		t.Fatal(err)
	}
	key = cfg.WorkerKey
	a := matrixchat.Actor{UserID: 1, ProfileID: "A", SessionID: "login"}
	id := uuid.NewString()
	h, err := svc.NativeMessage(ctx, a, id, "fixture question", false)
	if err != nil || len(h.Turns) != 1 || !h.Turns[0].Pending {
		t.Fatal("submit", err)
	}
	if _, err = svc.NativeMessage(ctx, a, id, "repeat", false); err == nil {
		t.Fatal("duplicate")
	}
	for _, other := range []matrixchat.Actor{{UserID: 1, ProfileID: "B", SessionID: "login"}, {UserID: 2, ProfileID: "A", SessionID: "other"}} {
		h, err = svc.NativeHistory(ctx, other)
		if err != nil || len(h.Turns) != 0 || h.Available != (other.UserID == 1) {
			t.Fatal("scope", err)
		}
	}
	h, err = svc.NativeMessage(ctx, a, id, "", true)
	if err != nil || len(h.Turns) != 1 || h.Turns[0].Reply != "fixture answer" {
		t.Fatal("reply", err)
	}
	var p, r string
	err = pool.QueryRow(ctx, "select prompt,reply from support_native_turns").Scan(&p, &r)
	if err != nil || !secret.IsEncrypted(p) || !secret.IsEncrypted(r) {
		t.Fatal("unencrypted", err)
	}
	if _, err = pool.Exec(ctx, "update support_native_turns set created_at=now()-interval '31 days'"); err != nil {
		t.Fatal(err)
	}
	h, err = svc.NativeHistory(ctx, a)
	if err != nil || len(h.Turns) != 0 {
		t.Fatal("expired history", err)
	}
	id = uuid.NewString()
	if _, err = svc.NativeMessage(ctx, a, id, "another", false); err != nil {
		t.Fatal(err)
	}
	if err = svc.ClearNative(ctx, a); err != nil {
		t.Fatal(err)
	}
	h, err = svc.NativeMessage(ctx, a, id, "", true)
	if err != nil || len(h.Turns) != 0 {
		t.Fatal("late reply", err)
	}
	if _, err = pool.Exec(ctx, "update auth_sessions set revoked_at=now()"); err != nil {
		t.Fatal(err)
	}
	if _, err = svc.NativeMessage(ctx, a, uuid.NewString(), "new", false); err == nil {
		t.Fatal("revoked")
	}
}
