package handlers

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/Silo-Server/silo-server/internal/matrixchat"
	"github.com/Silo-Server/silo-server/internal/serversettings"
	"github.com/Silo-Server/silo-server/internal/userstore"
	"github.com/Silo-Server/silo-server/internal/userstore/pgstore"
)

func TestProfileDeletionReleasesMatrixIdentityDB(t *testing.T) {
	d := newProfileAuditDB(t)
	settings := serversettings.NewServerSettingsRepo(d.pool)
	previous, err := settings.Get(t.Context(), matrixchat.ConfigKey)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if previous == "" {
			_, _ = d.pool.Exec(context.WithoutCancel(t.Context()), `DELETE FROM server_settings WHERE key=$1`, matrixchat.ConfigKey)
			return
		}
		_ = settings.Set(context.WithoutCancel(t.Context()), matrixchat.ConfigKey, previous)
	})
	parent := d.create("", ProfileCreateRequest{Name: "Parent"})
	member := d.create(parent.ID, ProfileCreateRequest{Name: "Member"})
	hs := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write([]byte(`{"sub":"@person:example.test"}`)) }))
	t.Cleanup(hs.Close)
	provider := pgstore.NewPostgresProvider(d.pool)
	svc := matrixchat.NewService(d.pool, settings, hs.Client(), func(ctx context.Context, a matrixchat.Actor) (int64, error) {
		store, err := provider.ForUser(ctx, a.UserID)
		if err != nil {
			return 0, err
		}
		profile, err := store.GetProfile(ctx, a.ProfileID)
		if err != nil {
			return 0, err
		}
		if profile == nil {
			return 0, matrixchat.ErrProfileMissing
		}
		return profile.PINRevision, nil
	})
	d.h.MatrixSupportPurger = svc
	_, err = svc.Configure(t.Context(), matrixchat.Config{Enabled: true, HomeserverURL: hs.URL, ServerName: "example.test", BotUserID: "@support:example.test", WorkerURL: hs.URL, ElementURL: hs.URL})
	if err != nil {
		t.Fatal(err)
	}
	link := func(profileID, proof string) *matrixchat.Link {
		t.Helper()
		a := matrixchat.Actor{UserID: d.account, ProfileID: profileID, SessionID: "test-" + profileID}
		challenge, err := svc.BeginLink(t.Context(), a)
		if err != nil {
			t.Fatal(err)
		}
		result, err := svc.CompleteLink(t.Context(), a, challenge.Challenge, "example.test", proof)
		if err != nil {
			t.Fatal(err)
		}
		return result
	}
	old := link(member.ID, "proof-before-removal-"+member.ID)
	err = d.h.DeleteProfile(d.request(http.MethodDelete, "/api/v2/profiles/{id}", "/api/v2/profiles/"+member.ID), ProfileDeleteCommand{UserID: d.account, ProfileID: member.ID, ActiveProfileID: parent.ID, VerifyProfile: func(*userstore.Profile) error { return nil }})
	if err != nil {
		t.Fatal(err)
	}
	current := link(parent.ID, "proof-after-removal-"+parent.ID)
	if current.BindingID == old.BindingID || current.MatrixUserID != old.MatrixUserID {
		t.Fatal("removed profile's identity did not receive a new binding")
	}
}
