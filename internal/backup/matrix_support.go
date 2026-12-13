package backup

import (
	"context"

	"github.com/jackc/pgx/v5"
)

// Preserve consumed proofs even when the restored backup predates Matrix chat.
// The startup migration uses the same IF NOT EXISTS definition.
func prepareMatrixReplayCarry(ctx context.Context, tx pgx.Tx) error {
	_, err := tx.Exec(ctx, `CREATE TABLE IF NOT EXISTS support_matrix_used_proofs (
		proof_hash bytea PRIMARY KEY,
		used_at timestamptz NOT NULL DEFAULT now()
	)`)
	return err
}
