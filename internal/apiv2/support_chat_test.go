package apiv2

import (
	"net/http"
	"testing"
)

func TestSupportChatRequiresPersonalVerifiedProfile(t *testing.T) {
	h := NewHandler(pilotDeps(nil, nil))
	for _, path := range []string{"/support-chat/connection", "/support-chat/link-challenges", "/support-chat/room"} {
		method := http.MethodPost
		if path == "/support-chat/connection" {
			method = http.MethodGet
		}
		rec := do(t, h, method, Prefix+path, "", nil)
		requireProblem(t, rec, TypeAuthenticationRequired)
		rec = do(t, h, method, Prefix+path, "", with(bearer(memberToken), "X-Profile-Id", "p-locked"))
		if rec.Code != http.StatusForbidden {
			t.Fatalf("locked profile %s: %d", path, rec.Code)
		}
	}
}
