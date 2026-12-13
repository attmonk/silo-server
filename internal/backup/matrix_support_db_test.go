package backup

import (
	"crypto/sha256"
	"os"
	"strings"
	"testing"

	"github.com/Silo-Server/silo-server/internal/backup/backuptest"
)

func TestMatrixReplayLedgerSurvivesOlderSchemaRestoreDB(t *testing.T) {
	live, liveURL := backuptest.Database(t)
	restored, restoredURL := backuptest.Database(t)
	proof := sha256.Sum256([]byte("synthetic-consumed-matrix-proof"))
	if _, err := live.Exec(t.Context(), `INSERT INTO support_matrix_used_proofs(proof_hash) VALUES($1)`, proof[:]); err != nil {
		t.Fatal(err)
	}
	if _, err := restored.Exec(t.Context(), `DROP TABLE support_matrix_links,support_matrix_link_challenges,support_matrix_used_proofs`); err != nil {
		t.Fatal(err)
	}
	result, err := (PGLoader{}).CarryCredentials(t.Context(), restoredURL, liveURL, AppKeysKept)
	if err != nil {
		t.Fatal(err)
	}
	if result.Kept["support_matrix_used_proofs"] != 1 {
		t.Fatalf("consumed proof was not carried: %+v", result)
	}
	migration, err := os.ReadFile("../../migrations/sql/20261212054846_add_matrix_support_chat.sql")
	if err != nil {
		t.Fatal(err)
	}
	if _, err = restored.Exec(t.Context(), strings.Split(string(migration), "-- +goose Down")[0]); err != nil {
		t.Fatalf("startup migration after credential carry: %v", err)
	}
	var exists bool
	if err = restored.QueryRow(t.Context(), `SELECT EXISTS(SELECT 1 FROM support_matrix_used_proofs WHERE proof_hash=$1)`, proof[:]).Scan(&exists); err != nil || !exists {
		t.Fatalf("restore forgot proof: %v", err)
	}
}
