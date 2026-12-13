package apiv2

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	mediacatalog "github.com/Silo-Server/silo-server/internal/catalog"
	"github.com/Silo-Server/silo-server/internal/matrixchat"
	"github.com/Silo-Server/silo-server/internal/secret"
)

func supportChatAdminTestServer(t *testing.T) (http.Handler, *pgxpool.Pool) {
	t.Helper()
	dsn := os.Getenv("SILO_TEST_DATABASE_URL")
	if dsn == "" {
		t.Skip("SILO_TEST_DATABASE_URL is not set")
	}
	admin, err := pgxpool.New(t.Context(), dsn)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(admin.Close)
	schema := "supportadmin_" + strings.ReplaceAll(uuid.NewString(), "-", "")
	quoted := pgx.Identifier{schema}.Sanitize()
	if _, err = admin.Exec(t.Context(), "CREATE SCHEMA "+quoted); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _, _ = admin.Exec(context.WithoutCancel(t.Context()), "DROP SCHEMA "+quoted+" CASCADE") })
	config, err := pgxpool.ParseConfig(dsn)
	if err != nil {
		t.Fatal(err)
	}
	config.ConnConfig.RuntimeParams["search_path"] = schema
	pool, err := pgxpool.NewWithConfig(t.Context(), config)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pool.Close)
	if _, err = pool.Exec(t.Context(), `CREATE TABLE server_settings (key text PRIMARY KEY,value text NOT NULL,updated_at timestamptz DEFAULT now())`); err != nil {
		t.Fatal(err)
	}
	deps := pilotDeps(nil, nil)
	key := make([]byte, 32)
	if _, err = rand.Read(key); err != nil {
		t.Fatal(err)
	}
	cipher, err := secret.New(key)
	if err != nil {
		t.Fatal(err)
	}
	settings := mediacatalog.NewEncryptedSettingsRepo(mediacatalog.NewServerSettingsRepo(pool), cipher)
	deps.MatrixSupport = matrixchat.NewService(pool, settings, nil, nil)
	return NewHandler(deps), pool
}

func TestSupportChatAdminSetupAndWorkerConfigurationDB(t *testing.T) {
	h, pool := supportChatAdminTestServer(t)
	path := Prefix + "/admin/support-chat/configuration"
	read := do(t, h, http.MethodGet, path, "", bearer(adminToken))
	if read.Code != 200 || read.Header().Get("ETag") == "" {
		t.Fatalf("read: %d %s", read.Code, read.Body.String())
	}
	body := `{"enabled":false,"homeserver_url":"https://MATRIX.other.test:443/","server_name":"people.other.test","bot_user_id":"@help:people.other.test","element_url":"https://chat.other.test","worker_url":"https://agent.other.test"}`
	requireProblem(t, do(t, h, http.MethodPut, path, body, bearer(adminToken)), TypePreconditionRequired)
	requireProblem(t, do(t, h, http.MethodPut, path, body, with(bearer(memberToken), "If-Match", read.Header().Get("ETag"))), TypePermissionDenied)
	invalidKey := strings.TrimSuffix(body, "}") + `,"admission_key":"` + strings.Repeat("\u2603", 32) + `"}`
	requireProblem(t, do(t, h, http.MethodPut, path, invalidKey, with(bearer(adminToken), "If-Match", read.Header().Get("ETag"))), TypeValidationFailed)
	saved := do(t, h, http.MethodPut, path, body, with(bearer(adminToken), "If-Match", read.Header().Get("ETag")))
	if saved.Code != 200 {
		t.Fatalf("save: %d %s", saved.Code, saved.Body.String())
	}
	var result AdminSupportChatSaved
	if err := json.Unmarshal(saved.Body.Bytes(), &result); err != nil {
		t.Fatal(err)
	}
	if len(result.IssuedWorkerKey) < 32 || len(result.IssuedAdmissionKey) < 32 || result.IssuedWorkerKey == result.IssuedAdmissionKey {
		t.Fatal("distinct credentials were not generated")
	}
	var stored string
	if err := pool.QueryRow(t.Context(), "SELECT value FROM server_settings WHERE key=$1", matrixchat.ConfigKey).Scan(&stored); err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(stored, "enc:v1:") || strings.Contains(stored, result.IssuedWorkerKey) || strings.Contains(stored, result.IssuedAdmissionKey) {
		t.Fatal("configuration credentials were not encrypted at rest")
	}
	current := do(t, h, http.MethodGet, path, "", bearer(adminToken))
	if strings.Contains(current.Body.String(), result.IssuedWorkerKey) || strings.Contains(current.Body.String(), result.IssuedAdmissionKey) {
		t.Fatal("saved credentials disclosed by read")
	}
	requireProblem(t, do(t, h, http.MethodPut, path, strings.ReplaceAll(body, "@help:", "@changed:"), with(bearer(adminToken), "If-Match", read.Header().Get("ETag"))), TypePreconditionFailed)
	check := func(key string) *httptest.ResponseRecorder {
		t.Helper()
		r := do(t, h, http.MethodGet, Prefix+"/support-chat/worker-configuration", "", map[string]string{"X-Silo-Support-Key": key})
		if r.Header().Get("Cache-Control") != "no-store" {
			t.Fatal("worker configuration was cacheable")
		}
		return r
	}
	requireProblem(t, check(""), TypePermissionDenied)
	requireProblem(t, check(result.IssuedWorkerKey), TypePermissionDenied)
	worker := check(result.IssuedAdmissionKey)
	if worker.Code != 200 {
		t.Fatalf("worker: %d %s", worker.Code, worker.Body.String())
	}
	var public SupportChatWorkerConfiguration
	if err := json.Unmarshal(worker.Body.Bytes(), &public); err != nil {
		t.Fatal(err)
	}
	if public.Enabled || public.Revision == "" || public.HomeserverURL != "https://matrix.other.test" || public.ServerName != "people.other.test" || public.BotUserID != "@help:people.other.test" || public.ElementURL != "https://chat.other.test" {
		t.Fatalf("disabled public settings incomplete: %+v", public)
	}
	if strings.Contains(worker.Body.String(), result.IssuedWorkerKey) || strings.Contains(worker.Body.String(), result.IssuedAdmissionKey) || strings.Contains(worker.Body.String(), "agent.other.test") {
		t.Fatal("worker configuration exposed extra settings")
	}
	enabled := do(t, h, http.MethodPut, path, strings.Replace(body, `"enabled":false`, `"enabled":true`, 1), with(bearer(adminToken), "If-Match", current.Header().Get("ETag")))
	if enabled.Code != 200 {
		t.Fatalf("enable: %d %s", enabled.Code, enabled.Body.String())
	}
	if !strings.Contains(check(result.IssuedAdmissionKey).Body.String(), `"enabled":true`) {
		t.Fatal("worker did not read the current enable state")
	}
}
