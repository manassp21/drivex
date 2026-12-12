package database

import (
	"context"
	"errors"
	"fmt"
	"log"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/manassp21/drivex/backend/internal/models"
)

// BlobDeleter is the slice of storage.Storage that purging needs.
type BlobDeleter interface {
	Delete(ctx context.Context, key string) error
}

// ListTrash returns the top-level trashed items. Everything that was trashed
// together with a folder (same deleted_at) is hidden under that folder.
func ListTrash(ctx context.Context, ownerID string) ([]models.TrashItem, error) {
	rows, err := DB.Query(ctx, `
		SELECT f.id::text, f.name, 'folder', 0::bigint, f.deleted_at
		FROM folders f
		LEFT JOIN folders p ON p.id = f.parent_id
		WHERE f.owner_id = $1 AND f.deleted_at IS NOT NULL
		  AND (p.id IS NULL OR p.deleted_at IS NULL OR p.deleted_at <> f.deleted_at)
		UNION ALL
		SELECT fl.id::text, fl.name, 'file', fl.size_bytes, fl.deleted_at
		FROM files fl
		LEFT JOIN folders p ON p.id = fl.folder_id
		WHERE fl.owner_id = $1 AND fl.deleted_at IS NOT NULL
		  AND (p.id IS NULL OR p.deleted_at IS NULL OR p.deleted_at <> fl.deleted_at)
		ORDER BY 5 DESC`, ownerID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	items := []models.TrashItem{}
	for rows.Next() {
		var it models.TrashItem
		if err := rows.Scan(&it.ID, &it.Name, &it.Type, &it.SizeBytes, &it.DeletedAt); err != nil {
			return nil, err
		}
		items = append(items, it)
	}
	return items, rows.Err()
}

// RestoreFile un-trashes a file. If its folder is still in the trash, the
// file comes back at the root so it is never unreachable.
func RestoreFile(ctx context.Context, id, ownerID string) error {
	tag, err := DB.Exec(ctx, `
		UPDATE files SET deleted_at = NULL,
			folder_id = CASE
				WHEN folder_id IN (SELECT id FROM folders WHERE deleted_at IS NOT NULL) THEN NULL
				ELSE folder_id END
		WHERE id = $1 AND owner_id = $2 AND deleted_at IS NOT NULL`, id, ownerID)
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		return ErrNotFound
	}
	return nil
}

// RestoreFolder un-trashes a folder and everything that was trashed with it
// (same deleted_at, which DeleteFolder sets once per transaction).
func RestoreFolder(ctx context.Context, id, ownerID string) error {
	tx, err := DB.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)

	var ts time.Time
	err = tx.QueryRow(ctx,
		`SELECT deleted_at FROM folders WHERE id = $1 AND owner_id = $2 AND deleted_at IS NOT NULL FOR UPDATE`,
		id, ownerID).Scan(&ts)
	if errors.Is(err, pgx.ErrNoRows) {
		return ErrNotFound
	}
	if err != nil {
		return err
	}

	rows, err := tx.Query(ctx, `
		WITH RECURSIVE subtree AS (
			SELECT id FROM folders WHERE id = $1
			UNION ALL
			SELECT f.id FROM folders f
			JOIN subtree s ON f.parent_id = s.id
			WHERE f.owner_id = $2 AND f.deleted_at = $3
		)
		UPDATE folders SET deleted_at = NULL
		WHERE id IN (SELECT id FROM subtree)
		RETURNING id::text`, id, ownerID, ts)
	if err != nil {
		return err
	}
	ids, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil {
		return err
	}

	if _, err := tx.Exec(ctx, `
		UPDATE files SET deleted_at = NULL
		WHERE owner_id = $1 AND deleted_at = $2 AND folder_id = ANY(($3::text[])::uuid[])`,
		ownerID, ts, ids); err != nil {
		return err
	}

	// If the parent is still in the trash, come back at the root.
	if _, err := tx.Exec(ctx, `
		UPDATE folders SET parent_id = NULL
		WHERE id = $1 AND parent_id IN (SELECT id FROM folders WHERE deleted_at IS NOT NULL)`, id); err != nil {
		return err
	}
	return tx.Commit(ctx)
}

// PurgeFile permanently deletes a trashed file: blob first, then the row.
func PurgeFile(ctx context.Context, blobs BlobDeleter, id, ownerID string) error {
	var key string
	err := DB.QueryRow(ctx,
		`SELECT storage_key FROM files WHERE id = $1 AND owner_id = $2 AND deleted_at IS NOT NULL`,
		id, ownerID).Scan(&key)
	if errors.Is(err, pgx.ErrNoRows) {
		return ErrNotFound
	}
	if err != nil {
		return err
	}
	if err := blobs.Delete(ctx, key); err != nil {
		return fmt.Errorf("delete blob %s: %w", key, err)
	}
	_, err = DB.Exec(ctx,
		`DELETE FROM files WHERE id = $1 AND owner_id = $2 AND deleted_at IS NOT NULL`, id, ownerID)
	return err
}

// PurgeFolder permanently deletes a trashed folder, its subfolders and all
// their files. Blobs go first; if any blob delete fails nothing is removed
// from the database, so the purge can simply be retried.
func PurgeFolder(ctx context.Context, blobs BlobDeleter, id, ownerID string) error {
	var exists bool
	if err := DB.QueryRow(ctx,
		`SELECT EXISTS (SELECT 1 FROM folders WHERE id = $1 AND owner_id = $2 AND deleted_at IS NOT NULL)`,
		id, ownerID).Scan(&exists); err != nil {
		return err
	}
	if !exists {
		return ErrNotFound
	}

	rows, err := DB.Query(ctx, `
		WITH RECURSIVE subtree AS (
			SELECT id FROM folders WHERE id = $1
			UNION ALL
			SELECT f.id FROM folders f JOIN subtree s ON f.parent_id = s.id
		)
		SELECT storage_key FROM files WHERE folder_id IN (SELECT id FROM subtree)`, id)
	if err != nil {
		return err
	}
	keys, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil {
		return err
	}
	for _, k := range keys {
		if err := blobs.Delete(ctx, k); err != nil {
			return fmt.Errorf("delete blob %s: %w", k, err)
		}
	}
	// ON DELETE CASCADE removes the subfolders and file rows.
	_, err = DB.Exec(ctx,
		`DELETE FROM folders WHERE id = $1 AND owner_id = $2 AND deleted_at IS NOT NULL`, id, ownerID)
	return err
}

// PurgeExpired permanently removes everything trashed longer ago than olderThan.
func PurgeExpired(ctx context.Context, blobs BlobDeleter, olderThan time.Duration) (files, folders int64, err error) {
	cutoff := time.Now().Add(-olderThan)

	for {
		rows, qerr := DB.Query(ctx,
			`SELECT id::text, storage_key FROM files WHERE deleted_at < $1 ORDER BY deleted_at LIMIT 100`, cutoff)
		if qerr != nil {
			return files, folders, qerr
		}
		type row struct{ id, key string }
		var batch []row
		for rows.Next() {
			var r row
			if serr := rows.Scan(&r.id, &r.key); serr != nil {
				rows.Close()
				return files, folders, serr
			}
			batch = append(batch, r)
		}
		rows.Close()
		if rows.Err() != nil {
			return files, folders, rows.Err()
		}
		if len(batch) == 0 {
			break
		}

		done := 0
		for _, r := range batch {
			if derr := blobs.Delete(ctx, r.key); derr != nil {
				log.Printf("purge: blob %s: %v (will retry next run)", r.key, derr)
				continue
			}
			if _, derr := DB.Exec(ctx, `DELETE FROM files WHERE id = $1`, r.id); derr != nil {
				return files, folders, derr
			}
			done++
			files++
		}
		if done == 0 {
			break // everything in this batch failed; try again next run
		}
	}

	// Delete folders leaf-first so ON DELETE CASCADE never removes a live row
	// or a file whose blob still exists.
	for i := 0; i < 100; i++ {
		tag, derr := DB.Exec(ctx, `
			DELETE FROM folders f
			WHERE f.deleted_at < $1
			  AND NOT EXISTS (SELECT 1 FROM files x WHERE x.folder_id = f.id)
			  AND NOT EXISTS (SELECT 1 FROM folders c WHERE c.parent_id = f.id)`, cutoff)
		if derr != nil {
			return files, folders, derr
		}
		if tag.RowsAffected() == 0 {
			break
		}
		folders += tag.RowsAffected()
	}
	return files, folders, nil
}

// RunTrashPurge runs PurgeExpired once at startup and then every `every`.
func RunTrashPurge(ctx context.Context, blobs BlobDeleter, every, retention time.Duration) {
	run := func() {
		f, d, err := PurgeExpired(ctx, blobs, retention)
		if err != nil {
			log.Println("trash purge error:", err)
			return
		}
		if f > 0 || d > 0 {
			log.Printf("trash purge: removed %d files, %d folders", f, d)
		}
	}
	run()
	t := time.NewTicker(every)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			run()
		}
	}
}