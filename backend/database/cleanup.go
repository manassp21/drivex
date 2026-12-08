package database

import (
	"context"
	"log"
	"time"
)

func RunRefreshCleanup(ctx context.Context, every time.Duration) {
	t := time.NewTicker(every)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			tag, err := DB.Exec(ctx,
				`DELETE FROM refresh_tokens WHERE expires_at < now() - interval '1 day'`)
			if err != nil {
				log.Println("refresh cleanup error:", err)
				continue
			}
			if n := tag.RowsAffected(); n > 0 {
				log.Printf("refresh cleanup: removed %d expired tokens", n)
			}
		}
	}
}