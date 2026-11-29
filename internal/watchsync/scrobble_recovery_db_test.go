package watchsync

import (
	"errors"
	"testing"
	"time"
)

type recoveryPluginScrobbler struct{ scrobblerStub }

func (recoveryPluginScrobbler) usesHostPluginConfig() {}

// A stop whose upstream response was lost must keep its persisted watch time
// when the recovery sweep retries later, including after a service restart.
func TestSweepScrobbleKeepsPersistedWatchTimeDB(t *testing.T) {
	repo, conn, now := newSyncStateTestConnection(t)
	watchedAt := now.Add(-24 * time.Hour)
	event := ScrobbleEvent{
		PlaybackSessionID: "recover-original-time", MediaItemID: testMovieMediaID,
		ProviderItemKey: "tmdb:603", Kind: "movie", TMDBID: "603",
		HistoryID: "recover-original-history", PositionSeconds: 600,
		DurationSeconds: 1000, Completed: true, OccurredAt: watchedAt,
	}
	if err := repo.UpsertScrobbleSession(t.Context(), event, conn.ID, "stop"); err != nil {
		t.Fatal(err)
	}
	if err := repo.UpsertHistoryExports(t.Context(), []HistoryExport{{
		ConnectionID: conn.ID, HistoryID: event.HistoryID, MediaItemID: event.MediaItemID,
		WatchedAt: watchedAt, ProviderItemKey: event.ProviderItemKey, Status: historyExportStatusPending,
	}}); err != nil {
		t.Fatal(err)
	}
	for attempt := range 2 {
		events := make(chan ScrobbleEvent, 1)
		provider := scrobblerStub{stopEvents: events}
		if attempt == 0 {
			provider.stopErr = errors.New("response lost")
		}
		service := NewService(repo, registryWith(t, recoveryPluginScrobbler{provider}))
		service.now = func() time.Time { return now.Add(time.Duration(attempt) * 10 * time.Minute) }
		if err := service.SweepOpenScrobbles(t.Context()); err != nil {
			t.Fatal(err)
		}
		select {
		case received := <-events:
			if !received.OccurredAt.Equal(watchedAt) || received.HistoryID != event.HistoryID {
				t.Fatalf("attempt %d: occurred_at=%v, history=%q; want saved play at %v", attempt, received.OccurredAt, received.HistoryID, watchedAt)
			}
		default:
			t.Fatal("recovery did not dispatch the saved stop")
		}
	}
}
