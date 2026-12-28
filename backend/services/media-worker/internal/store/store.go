package store

import (
	"context"
	"errors"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

type Store struct{ DB *pgxpool.Pool }

func (s Store) Insert(ctx context.Context, key string, user int64, mime string, size int64) error {
	_, err := s.DB.Exec(ctx, "INSERT INTO media_objects(object_key,uploader_id,content_type,size_bytes) VALUES ($1,$2,$3,$4)", key, user, mime, size)
	return err
}

const stale = "NOT verified AND created_at < now() - interval '1 hour'"

func (s Store) Orphans(ctx context.Context, after string) ([]string, error) {
	rows, err := s.DB.Query(ctx, "SELECT object_key FROM media_objects WHERE "+stale+" AND object_key > $1 ORDER BY object_key LIMIT 100", after)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, pgx.RowTo[string])
}

// Resolve serializes verification, reaping and redelivery on one pending row.
// The callback performs any S3 deletion first so failures leave a retryable row.
func (s Store) Resolve(ctx context.Context, key string, orphanOnly bool, check func(string, time.Duration) (bool, error)) error {
	return pgx.BeginFunc(ctx, s.DB, func(tx pgx.Tx) error {
		predicate := "NOT verified"
		if orphanOnly {
			predicate = stale
		}
		var mime string
		var ageMS int64
		err := tx.QueryRow(ctx, "SELECT content_type, (extract(epoch FROM now()-created_at)*1000)::bigint FROM media_objects WHERE object_key=$1 AND "+predicate+" FOR UPDATE", key).Scan(&mime, &ageMS)
		if errors.Is(err, pgx.ErrNoRows) {
			return nil
		}
		if err != nil {
			return err
		}
		valid, err := check(mime, time.Duration(ageMS)*time.Millisecond)
		if err != nil {
			return err
		}
		query := "DELETE FROM media_objects WHERE object_key=$1"
		if valid {
			query = "UPDATE media_objects SET verified=TRUE WHERE object_key=$1"
		}
		_, err = tx.Exec(ctx, query, key)
		return err
	})
}
