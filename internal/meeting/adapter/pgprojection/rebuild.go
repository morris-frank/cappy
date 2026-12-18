package pgprojection

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

// ShadowSchema is where Rebuild replays, beside Schema.
const ShadowSchema = Schema + "_next"

// rebuilt is every table a replay writes, parents before children: what
// Rebuild's cut-over copies. projection_pending and search_outbox are the
// active projection's own and kept; document and listing_state are the
// listing's, which replays by diff (ReplayDocuments), not here.
var rebuilt = []string{"meeting_document", "meeting_part", "meeting_participant", "meeting_override", "capture", "override_record", "projection_state", "projected_object"}

// Rebuild runs replay against a fresh shadow schema while the active one
// keeps serving and taking writes, then, holding the write lock, owes the
// search index each meeting whose currency the shadow changes and copies the
// shadow's tables over the active ones (copied, not renamed, so the active
// tables and the statements prepared on them stay). replay catches up on
// what the bucket gained meanwhile itself, by a reconcile on the shadow; a
// write between that and the cut-over is the next reconcile's on the
// active. The listing's meeting rows are re-stated for each meeting whose
// currency the cut-over changed. The shadow is dropped either way.
func (s *Store) Rebuild(ctx context.Context, replay func(context.Context, *Store) error) (err error) {
	if _, err := s.pool.Exec(ctx, "DROP SCHEMA IF EXISTS "+ShadowSchema+" CASCADE; CREATE SCHEMA "+ShadowSchema); err != nil {
		return fmt.Errorf("pgprojection: shadow schema: %w", err)
	}
	defer func() {
		if _, dropErr := s.pool.Exec(context.WithoutCancel(ctx), "DROP SCHEMA IF EXISTS "+ShadowSchema+" CASCADE"); dropErr != nil {
			err = errors.Join(err, fmt.Errorf("pgprojection: drop shadow schema: %w", dropErr))
		}
	}()
	files, err := migrationFiles()
	if err != nil {
		return err
	}
	if err := pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, "SET LOCAL search_path = "+ShadowSchema); err != nil {
			return err
		}
		for _, file := range files {
			if _, err := tx.Exec(ctx, file.sql); err != nil {
				return fmt.Errorf("migration %s: %w", file.name, err)
			}
		}
		return nil
	}); err != nil {
		return fmt.Errorf("pgprojection: shadow schema: %w", err)
	}
	config := s.pool.Config().Copy()
	config.ConnConfig.RuntimeParams["search_path"] = ShadowSchema
	pool, err := pgxpool.NewWithConfig(ctx, config)
	if err != nil {
		return err
	}
	defer pool.Close()
	if err := replay(ctx, &Store{pool: pool, lock: shadowWriteLock}); err != nil {
		return fmt.Errorf("pgprojection: shadow replay: %w", err)
	}
	pool.Close()
	return s.write(ctx, func(ctx context.Context, tx pgx.Tx) error {
		rows, err := tx.Query(ctx, `INSERT INTO search_outbox (locator, class, op)
			SELECT hash, 'meeting', 'delete' FROM meeting_document a WHERE state = 'current'
				AND NOT EXISTS (SELECT 1 FROM `+ShadowSchema+`.meeting_document n WHERE n.hash = a.hash AND n.state = 'current')
			UNION ALL
			SELECT hash, 'meeting', 'upsert' FROM `+ShadowSchema+`.meeting_document n WHERE state = 'current'
				AND NOT EXISTS (SELECT 1 FROM meeting_document a WHERE a.hash = n.hash AND a.state = 'current')
			RETURNING locator, op`)
		if err != nil {
			return fmt.Errorf("pgprojection: cut-over search changes: %w", err)
		}
		var current, gone []string
		for rows.Next() {
			var locator, op string
			if err := rows.Scan(&locator, &op); err != nil {
				return err
			}
			if op == "upsert" {
				current = append(current, locator)
			} else {
				gone = append(gone, locator)
			}
		}
		if err := rows.Err(); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, "TRUNCATE "+strings.Join(rebuilt, ", ")); err != nil {
			return err
		}
		for _, table := range rebuilt {
			if _, err := tx.Exec(ctx, "INSERT INTO "+table+" SELECT * FROM "+ShadowSchema+"."+table); err != nil {
				return fmt.Errorf("pgprojection: cut-over %s: %w", table, err)
			}
		}
		// The listing's meeting rows follow the meetings the cut-over made
		// or stopped being current, as an Apply's do.
		if s.listing == nil || len(current)+len(gone) == 0 {
			return nil
		}
		change, err := s.listing(ctx, current, gone)
		if err != nil {
			return fmt.Errorf("pgprojection: cut-over meeting listing: %w", err)
		}
		return s.writeDocuments(ctx, tx, change)
	})
}
