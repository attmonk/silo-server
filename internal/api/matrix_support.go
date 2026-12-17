package api

import (
	"context"
	"net/http"

	"github.com/Silo-Server/silo-server/internal/auth"
	"github.com/Silo-Server/silo-server/internal/matrixchat"
	"github.com/Silo-Server/silo-server/internal/serversettings"
)

func newMatrixSupportService(deps *Dependencies, settings serversettings.SettingsStore, users *auth.UserRepository) *matrixchat.Service {
	atomicSettings, ok := settings.(matrixchat.Settings)
	if !ok || deps.DB == nil || deps.SecretCipher == nil || deps.UserStoreProvider == nil {
		return nil
	}
	svc := matrixchat.NewService(deps.DB, atomicSettings, http.DefaultClient, func(ctx context.Context, actor matrixchat.Actor) (int64, error) {
		user, err := users.GetByID(ctx, actor.UserID)
		if err != nil {
			return 0, err
		}
		if user == nil || !user.Enabled || actor.ProfileID == "" {
			return 0, matrixchat.ErrDenied
		}
		store, err := deps.UserStoreProvider.ForUser(ctx, actor.UserID)
		if err != nil {
			return 0, err
		}
		profile, err := store.GetProfile(ctx, actor.ProfileID)
		if err != nil {
			return 0, err
		}
		if profile == nil {
			return 0, matrixchat.ErrProfileMissing
		}
		return profile.PINRevision, nil
	})
	if svc.PersistPilot(context.Background()) != nil {
		return nil
	}
	svc.EnableNative(deps.AppContext, deps.SecretCipher)
	return svc
}
