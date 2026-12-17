package matrixchat

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/Silo-Server/silo-server/internal/secret"
)

type NativeTurn struct {
	ID        string    `json:"id"`
	Message   string    `json:"message"`
	Reply     string    `json:"reply,omitempty"`
	Pending   bool      `json:"pending"`
	CreatedAt time.Time `json:"created_at"`
}
type NativeHistory struct {
	Available bool         `json:"available"`
	Turns     []NativeTurn `json:"turns"`
}
type nativeScope struct {
	Actor
	pin      int64
	revision string
	config   Config
}

func (s *Service) EnableNative(ctx context.Context, c *secret.Cipher) {
	s.cipher = c
	if ctx == nil || c == nil {
		return
	}
	go func() {
		tick := time.NewTicker(time.Hour)
		defer tick.Stop()
		for {
			_, _ = s.store.pool.Exec(ctx, "DELETE FROM support_native_turns WHERE created_at <= now()-interval '30 days'")
			select {
			case <-ctx.Done():
				return
			case <-tick.C:
			}
		}
	}()
}

func (s *Service) nativeScope(ctx context.Context, a Actor) (nativeScope, error) {
	var scope nativeScope
	if a.UserID <= 0 || a.ProfileID == "" || a.SessionID == "" || s.cipher == nil {
		return scope, ErrDenied
	}
	c, err := s.active(ctx)
	if err != nil {
		return scope, err
	}
	pin, err := s.authorize(ctx, a)
	if err != nil {
		return scope, err
	}
	var generation string
	err = s.store.pool.QueryRow(ctx, `SELECT n.generation::text FROM support_native_access n JOIN auth_sessions a ON a.user_id=n.user_id WHERE n.user_id=$1 AND a.id=$2 AND a.revoked_at IS NULL AND a.expires_at>now()`, a.UserID, a.SessionID).Scan(&generation)
	if errors.Is(err, pgx.ErrNoRows) {
		return scope, ErrDenied
	}
	if err != nil {
		return scope, ErrUnavailable
	}
	return nativeScope{a, pin, c.Revision + ":" + generation, c}, nil
}
func (n nativeScope) aad(id, kind string) string {
	return fmt.Sprintf("native-support:%d:%q:%d:%s:%s:%s", n.UserID, n.ProfileID, n.pin, n.revision, id, kind)
}

func (s *Service) NativeHistory(ctx context.Context, a Actor) (NativeHistory, error) {
	out := NativeHistory{Turns: []NativeTurn{}}
	n, err := s.nativeScope(ctx, a)
	if errors.Is(err, ErrDenied) {
		return out, nil
	}
	if err != nil {
		return out, err
	}
	rows, err := s.store.pool.Query(ctx, `SELECT id::text,prompt,coalesce(reply,''),created_at,
 reply IS NULL AND created_at>now()-interval '90 seconds' AND session_hash=$5
 FROM support_native_turns WHERE user_id=$1 AND profile_id=$2 AND revision=$3 AND pin_revision=$4
 AND created_at>now()-interval '30 days' ORDER BY created_at DESC LIMIT 100`, a.UserID, a.ProfileID, n.revision, n.pin, digest(a.SessionID))
	if err != nil {
		return out, ErrUnavailable
	}
	defer rows.Close()
	for rows.Next() {
		var t NativeTurn
		if err := rows.Scan(&t.ID, &t.Message, &t.Reply, &t.CreatedAt, &t.Pending); err != nil {
			return out, ErrUnavailable
		}
		t.Message, err = s.cipher.Decrypt(t.Message, n.aad(t.ID, "prompt"))
		if err != nil {
			return out, ErrUnavailable
		}
		if t.Reply != "" {
			t.Reply, err = s.cipher.Decrypt(t.Reply, n.aad(t.ID, "reply"))
			if err != nil {
				return out, ErrUnavailable
			}
		}
		out.Turns = append(out.Turns, t)
	}
	if rows.Err() != nil {
		return out, ErrUnavailable
	}
	out.Available = true
	return out, nil
}

func (s *Service) ClearNative(ctx context.Context, a Actor) error {
	if _, err := s.nativeScope(ctx, a); err != nil {
		return err
	}
	return s.deleteNative(ctx, a)
}
func (s *Service) deleteNative(ctx context.Context, a Actor) error {
	tx, err := s.store.actorTransaction(ctx, a)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	if _, err = tx.Exec(ctx, "DELETE FROM support_native_turns WHERE user_id=$1 AND profile_id=$2", a.UserID, a.ProfileID); err != nil {
		return err
	}
	return tx.Commit(ctx)
}

type nativeJob struct {
	ID           string `json:"id"`
	Conversation string `json:"conversation"`
	Revision     string `json:"revision"`
	Text         string `json:"text,omitempty"`
}

func (s *Service) beginNative(ctx context.Context, n nativeScope, job *nativeJob) error {
	tx, err := s.store.actorTransaction(ctx, n.Actor)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	var busy bool
	err = tx.QueryRow(ctx, `SELECT EXISTS(SELECT FROM support_native_turns WHERE user_id=$1 AND profile_id=$2
 AND reply IS NULL AND created_at>now()-interval '90 seconds') OR
 (SELECT count(*) FROM support_native_turns WHERE user_id=$1 AND created_at>now()-interval '1 minute')>=6`, n.UserID, n.ProfileID).Scan(&busy)
	if err != nil {
		return err
	}
	if busy {
		return ErrNativeBusy
	}
	err = tx.QueryRow(ctx, `SELECT conversation::text FROM support_native_turns WHERE user_id=$1 AND profile_id=$2
 AND revision=$3 AND pin_revision=$4 AND created_at>now()-interval '30 days' ORDER BY created_at DESC LIMIT 1`, n.UserID, n.ProfileID, n.revision, n.pin).Scan(&job.Conversation)
	if errors.Is(err, pgx.ErrNoRows) {
		job.Conversation = uuid.NewString()
	} else if err != nil {
		return err
	}
	ciphertext, err := s.cipher.Encrypt(job.Text, n.aad(job.ID, "prompt"))
	if err != nil {
		return err
	}
	tag, err := tx.Exec(ctx, `INSERT INTO support_native_turns(id,user_id,profile_id,session_hash,revision,pin_revision,conversation,prompt) VALUES($1,$2,$3,$4,$5,$6,$7,$8) ON CONFLICT DO NOTHING`, job.ID, n.UserID, n.ProfileID, digest(n.SessionID), n.revision, n.pin, job.Conversation, ciphertext)
	if err != nil {
		return err
	}
	if tag.RowsAffected() != 1 {
		return ErrNativeBusy
	}
	return tx.Commit(ctx)
}

var ErrNativeBusy = errors.New("native support request already in progress")

func (s *Service) NativeMessage(ctx context.Context, a Actor, id, text string, poll bool) (NativeHistory, error) {
	var empty NativeHistory
	if parsed, err := uuid.Parse(id); err != nil || parsed.String() != id || parsed.Version() != 4 {
		return empty, ErrDenied
	}
	n, err := s.nativeScope(ctx, a)
	if err != nil {
		return empty, err
	}
	job := nativeJob{ID: id, Revision: n.config.Revision}
	if !poll {
		job.Text = strings.TrimSpace(text)
		if job.Text == "" || utf8.RuneCountInString(job.Text) > 2000 {
			return empty, ErrDenied
		}
		if err = s.beginNative(ctx, n, &job); err != nil {
			return empty, err
		}
	}
	err = s.store.pool.QueryRow(ctx, `SELECT conversation::text FROM support_native_turns WHERE id=$1 AND user_id=$2 AND profile_id=$3 AND revision=$4 AND pin_revision=$5 AND session_hash=$6 AND created_at>now()-interval '90 seconds' AND reply IS NULL`, id, a.UserID, a.ProfileID, n.revision, n.pin, digest(a.SessionID)).Scan(&job.Conversation)
	if errors.Is(err, pgx.ErrNoRows) {
		return s.NativeHistory(ctx, a)
	}
	if err != nil {
		return empty, ErrUnavailable
	}
	data, err := json.Marshal(job)
	if err != nil {
		return empty, ErrUnavailable
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, n.config.WorkerURL+"/native-chat", bytes.NewReader(data))
	if err != nil {
		return empty, ErrUnavailable
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-Silo-Support-Worker-Key", n.config.WorkerKey)
	resp, err := s.http.Do(req)
	if err != nil {
		return empty, ErrUnavailable
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode == http.StatusAccepted {
		return s.NativeHistory(ctx, a)
	}
	var result struct {
		Reply string `json:"reply"`
	}
	if resp.StatusCode != http.StatusOK || json.NewDecoder(io.LimitReader(resp.Body, 32768)).Decode(&result) != nil || strings.TrimSpace(result.Reply) == "" || utf8.RuneCountInString(result.Reply) > 4000 {
		return empty, ErrUnavailable
	}
	fresh, err := s.nativeScope(ctx, a)
	if err != nil || fresh.revision != n.revision || fresh.pin != n.pin {
		return empty, ErrDenied
	}
	reply, err := s.cipher.Encrypt(result.Reply, n.aad(id, "reply"))
	if err != nil {
		return empty, ErrUnavailable
	}
	_, err = s.store.pool.Exec(ctx, `UPDATE support_native_turns SET reply=$1 WHERE id=$2 AND conversation=$3 AND reply IS NULL AND created_at>now()-interval '90 seconds'`, reply, id, job.Conversation)
	if err != nil {
		return empty, ErrUnavailable
	}
	return s.NativeHistory(ctx, a)
}
