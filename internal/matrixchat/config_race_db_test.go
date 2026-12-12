package matrixchat_test

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"

	"github.com/Silo-Server/silo-server/internal/matrixchat"
	"github.com/Silo-Server/silo-server/internal/serversettings"
)

func TestInFlightIdentityProofCannotReplaceNewConfigurationDB(t *testing.T) {
	pool := supportTestPool(t)
	entered, release := make(chan struct{}), make(chan struct{})
	unblock := sync.OnceFunc(func() { close(release) })
	defer unblock()
	hs := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Get("access_token") == "old-proof" {
			close(entered)
			<-release
		}
		_, _ = w.Write([]byte(`{"sub":"@person:example.test"}`))
	}))
	t.Cleanup(hs.Close)
	svc := matrixchat.NewService(pool, serversettings.NewServerSettingsRepo(pool), hs.Client(), func(context.Context, matrixchat.Actor) (int64, error) { return 0, nil })
	config, err := svc.Configure(t.Context(), matrixchat.Config{Enabled: true, HomeserverURL: hs.URL, ServerName: "example.test", BotUserID: "@support:example.test", WorkerURL: hs.URL, ElementURL: hs.URL})
	if err != nil {
		t.Fatal(err)
	}
	oldActor := matrixchat.Actor{UserID: 1, ProfileID: "old", SessionID: "session-old"}
	challenge, err := svc.BeginLink(t.Context(), oldActor)
	if err != nil {
		t.Fatal(err)
	}
	finished := make(chan error, 1)
	go func() {
		_, err := svc.CompleteLink(t.Context(), oldActor, challenge.Challenge, "example.test", "old-proof")
		finished <- err
	}()
	<-entered
	config.BotUserID = "@replacement:example.test"
	if _, err = svc.Configure(t.Context(), config); err != nil {
		t.Fatal(err)
	}
	newActor := matrixchat.Actor{UserID: 2, ProfileID: "current", SessionID: "session-new"}
	currentChallenge, err := svc.BeginLink(t.Context(), newActor)
	if err != nil {
		t.Fatal(err)
	}
	want, err := svc.CompleteLink(t.Context(), newActor, currentChallenge.Challenge, "example.test", "new-proof")
	if err != nil {
		t.Fatal(err)
	}
	unblock()
	if err = <-finished; !errors.Is(err, matrixchat.ErrUnavailable) {
		t.Fatalf("stale configuration committed: %v", err)
	}
	_, got, err := svc.Connection(t.Context(), newActor)
	if err != nil || got == nil || got.BindingID != want.BindingID {
		t.Fatalf("new binding was displaced: %+v %v", got, err)
	}
}
