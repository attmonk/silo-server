package matrixchat

import (
	"context"
	"errors"
	"strconv"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
)

type Actor struct {
	UserID    int
	ProfileID string
	SessionID string
}

type Link struct {
	BindingID      string
	UserID         int
	ProfileID      string
	PINRevision    int64
	ConfigRevision string
	MatrixUserID   string
	RoomID         string
	Pending        bool
}

type Store struct{ pool *pgxpool.Pool }

func (s *Store) beginLink(ctx context.Context, a Actor, revision, challenge string) error {
	tx, err := s.actorTransaction(ctx, a)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	_, err = tx.Exec(ctx, `INSERT INTO support_matrix_link_challenges
		(user_id,profile_id,session_hash,config_revision,challenge_hash,expires_at)
		VALUES ($1,$2,$3,$4,$5,now()+interval '5 minutes')
		ON CONFLICT (user_id,profile_id) DO UPDATE SET session_hash=EXCLUDED.session_hash,
		config_revision=EXCLUDED.config_revision,challenge_hash=EXCLUDED.challenge_hash,expires_at=EXCLUDED.expires_at`,
		a.UserID, a.ProfileID, digest(a.SessionID), revision, digest(challenge))
	if err != nil {
		return err
	}
	return tx.Commit(ctx)
}

func (s *Store) actorTransaction(ctx context.Context, a Actor) (pgx.Tx, error) {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return nil, err
	}
	err = lockActor(ctx, tx, a)
	if err != nil {
		_ = tx.Rollback(ctx)
		return nil, err
	}
	return tx, nil
}

func lockActor(ctx context.Context, tx pgx.Tx, actor Actor) error {
	_, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtextextended($1,0))`, "support-matrix:"+strconv.Itoa(actor.UserID)+":"+actor.ProfileID)
	return err
}

func (s *Store) checkChallenge(ctx context.Context, a Actor, revision, challenge string) error {
	var valid bool
	err := s.pool.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM support_matrix_link_challenges
		WHERE user_id=$1 AND profile_id=$2 AND session_hash=$3 AND config_revision=$4
		AND challenge_hash=$5 AND expires_at>now())`, a.UserID, a.ProfileID, digest(a.SessionID), revision, digest(challenge)).Scan(&valid)
	if err != nil {
		return err
	}
	if !valid {
		return ErrInvalidProof
	}
	return nil
}

type linkClaim struct {
	Actor             Actor
	ConfigRevision    string
	ChallengeHash     []byte
	MatrixUserID      string
	ProofHash         []byte
	PINRevision       int64
	OrphanedBindingID string
}

func (s *Store) completeLink(ctx context.Context, tx pgx.Tx, claim linkClaim) (*Link, error) {
	if err := lockActor(ctx, tx, claim.Actor); err != nil {
		return nil, err
	}
	a, revision, mxid := claim.Actor, claim.ConfigRevision, claim.MatrixUserID
	var locked int
	err := tx.QueryRow(ctx, `SELECT user_id FROM support_matrix_link_challenges WHERE
		user_id=$1 AND profile_id=$2 AND session_hash=$3 AND config_revision=$4 AND challenge_hash=$5
		AND expires_at>now() FOR UPDATE`, a.UserID, a.ProfileID, digest(a.SessionID), revision, claim.ChallengeHash).Scan(&locked)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, ErrInvalidProof
	}
	if err != nil {
		return nil, err
	}
	if _, err = tx.Exec(ctx, `INSERT INTO support_matrix_used_proofs (proof_hash) VALUES ($1)`, claim.ProofHash); err != nil {
		return nil, uniqueError(err, ErrInvalidProof)
	}
	_, err = tx.Exec(ctx, `DELETE FROM support_matrix_links WHERE (user_id=$1 AND profile_id=$2)
		OR (matrix_user_id=$3 AND config_revision<>$4) OR binding_id::text=$5`, a.UserID, a.ProfileID, mxid, revision, claim.OrphanedBindingID)
	if err != nil {
		return nil, err
	}
	link := &Link{BindingID: uuid.NewString(), UserID: a.UserID, ProfileID: a.ProfileID, PINRevision: claim.PINRevision, ConfigRevision: revision, MatrixUserID: mxid}
	_, err = tx.Exec(ctx, `INSERT INTO support_matrix_links
		(binding_id,user_id,profile_id,pin_revision,config_revision,matrix_user_id) VALUES ($1,$2,$3,$4,$5,$6)`,
		link.BindingID, a.UserID, a.ProfileID, claim.PINRevision, revision, mxid)
	if err != nil {
		return nil, uniqueError(err, ErrConflict)
	}
	if _, err = tx.Exec(ctx, `DELETE FROM support_matrix_link_challenges WHERE user_id=$1 AND profile_id=$2`, a.UserID, a.ProfileID); err != nil {
		return nil, err
	}
	return link, nil
}

const linkColumns = `binding_id::text,user_id,profile_id,pin_revision,config_revision,matrix_user_id,coalesce(room_id,''),
	(room_id IS NULL AND room_challenge_expires_at>now())`

func scanLink(row pgx.Row) (*Link, error) {
	var link Link
	var pending *bool
	err := row.Scan(&link.BindingID, &link.UserID, &link.ProfileID, &link.PINRevision, &link.ConfigRevision, &link.MatrixUserID, &link.RoomID, &pending)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	link.Pending = pending != nil && *pending
	return &link, nil
}

func (s *Store) connection(ctx context.Context, a Actor) (*Link, error) {
	return scanLink(s.pool.QueryRow(ctx, `SELECT `+linkColumns+` FROM support_matrix_links WHERE user_id=$1 AND profile_id=$2`, a.UserID, a.ProfileID))
}

func (s *Store) byRoom(ctx context.Context, sender, room, revision string) (*Link, error) {
	return scanLink(s.pool.QueryRow(ctx, `SELECT `+linkColumns+` FROM support_matrix_links WHERE matrix_user_id=$1 AND room_id=$2 AND config_revision=$3`, sender, room, revision))
}

func (s *Store) byIdentity(ctx context.Context, mxid string) (*Link, error) {
	return scanLink(s.pool.QueryRow(ctx, `SELECT `+linkColumns+` FROM support_matrix_links WHERE matrix_user_id=$1`, mxid))
}

func (s *Store) roomAuthority(ctx context.Context, bindingID, challenge, revision string) (*Link, error) {
	return scanLink(s.pool.QueryRow(ctx, `SELECT `+linkColumns+` FROM support_matrix_links
		WHERE binding_id=$1 AND room_challenge_hash=$2 AND config_revision=$3
		AND (room_id IS NOT NULL OR room_challenge_expires_at>now())`, bindingID, digest(challenge), revision))
}

func (s *Store) unlink(ctx context.Context, a Actor) error {
	tx, err := s.actorTransaction(ctx, a)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	for _, table := range []string{"support_matrix_links", "support_matrix_link_challenges"} {
		if _, err = tx.Exec(ctx, `DELETE FROM `+table+` WHERE user_id=$1 AND profile_id=$2`, a.UserID, a.ProfileID); err != nil {
			return err
		}
	}
	return tx.Commit(ctx)
}

func (s *Store) requestRoom(ctx context.Context, a Actor, revision string) (*RoomRequest, error) {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return nil, err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	link, err := scanLink(tx.QueryRow(ctx, `SELECT `+linkColumns+` FROM support_matrix_links WHERE user_id=$1 AND profile_id=$2 FOR UPDATE`, a.UserID, a.ProfileID))
	if err != nil {
		return nil, err
	}
	if link == nil || link.ConfigRevision != revision {
		return nil, ErrDenied
	}
	if link.RoomID != "" || link.Pending {
		return nil, nil
	}
	request := &RoomRequest{BindingID: link.BindingID, MatrixUserID: link.MatrixUserID, Challenge: randomToken()}
	err = tx.QueryRow(ctx, `UPDATE support_matrix_links SET room_challenge_hash=$1,
		room_challenge_expires_at=now()+interval '5 minutes' WHERE binding_id=$2 RETURNING room_challenge_expires_at`,
		digest(request.Challenge), link.BindingID).Scan(&request.ExpiresAt)
	if err != nil {
		return nil, err
	}
	if err = tx.Commit(ctx); err != nil {
		return nil, err
	}
	request.ExpiresAt = request.ExpiresAt.UTC()
	return request, nil
}

func (s *Store) completeRoom(ctx context.Context, revision string, completion RoomCompletion) error {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	var existing string
	var valid bool
	err = tx.QueryRow(ctx, `SELECT coalesce(room_id,''),room_challenge_expires_at>now() FROM support_matrix_links
		WHERE binding_id=$1 AND config_revision=$2 AND room_challenge_hash=$3 FOR UPDATE`,
		completion.BindingID, revision, digest(completion.Challenge)).Scan(&existing, &valid)
	if errors.Is(err, pgx.ErrNoRows) {
		return ErrDenied
	}
	if err != nil {
		return err
	}
	if existing != "" {
		if existing != completion.RoomID {
			return ErrConflict
		}
		return nil
	}
	if !valid {
		return ErrDenied
	}
	_, err = tx.Exec(ctx, `UPDATE support_matrix_links SET room_id=$1 WHERE binding_id=$2`, completion.RoomID, completion.BindingID)
	if err != nil {
		return uniqueError(err, ErrConflict)
	}
	return tx.Commit(ctx)
}

func uniqueError(err, errorOnConflict error) error {
	var pgerr *pgconn.PgError
	if errors.As(err, &pgerr) && pgerr.Code == "23505" {
		return errorOnConflict
	}
	return err
}
