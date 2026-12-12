package matrixchat

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestMatrixIdentityProofUsesApprovedServer(t *testing.T) {
	var calls int
	hs := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		if r.URL.Path != "/_matrix/federation/v1/openid/userinfo" || r.URL.Query().Get("access_token") != "synthetic-proof" {
			http.Error(w, "invalid proof", http.StatusUnauthorized)
			return
		}
		_, _ = w.Write([]byte(`{"sub":"@alice:example.test"}`))
	}))
	t.Cleanup(hs.Close)
	client := NewMatrixClient(hs.Client())
	config := Config{HomeserverURL: hs.URL, ServerName: "example.test"}
	identity, err := client.VerifyIdentity(t.Context(), config, "example.test", "synthetic-proof")
	if err != nil || identity != "@alice:example.test" {
		t.Fatalf("verified identity = %q, %v", identity, err)
	}
	_, err = client.VerifyIdentity(t.Context(), config, "attacker.example.test", "synthetic-proof")
	if !errors.Is(err, ErrInvalidProof) || calls != 1 {
		t.Fatalf("unapproved server contacted: calls=%d, error=%v", calls, err)
	}
}

func TestMatrixIdentityProofRejectsRedirectAndForeignSubject(t *testing.T) {
	var leaked bool
	target := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { leaked = true }))
	t.Cleanup(target.Close)
	mode := "redirect"
	hs := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if mode == "redirect" {
			http.Redirect(w, r, target.URL, http.StatusFound)
			return
		}
		_, _ = w.Write([]byte(`{"sub":"@alice:foreign.test"}`))
	}))
	t.Cleanup(hs.Close)
	client := NewMatrixClient(hs.Client())
	config := Config{HomeserverURL: hs.URL, ServerName: "example.test"}
	for _, name := range []string{"redirect", "foreign subject"} {
		mode = name
		_, err := client.VerifyIdentity(t.Context(), config, "example.test", "synthetic-proof")
		if err == nil || leaked {
			t.Fatalf("accepted %s or leaked credentials: error=%v, leaked=%v", name, err, leaked)
		}
	}
}
