package hub

import (
	"context"
	"log"
	"strconv"
	"time"

	"github.com/valkey-io/valkey-go"
)

func (h *Hub) RunPresence(ctx context.Context, client valkey.Client) {
	h.presence(ctx, func(ctx context.Context, ids []int64) error {
		cmds := make([]valkey.Completed, 0, len(ids))
		for _, id := range ids {
			cmds = append(cmds, client.B().Setex().Key("p:"+strconv.FormatInt(id, 10)).Seconds(65).Value("1").Build())
		}
		for _, r := range client.DoMulti(ctx, cmds...) {
			if err := r.Error(); err != nil {
				return err
			}
		}
		return nil
	})
}

func (h *Hub) presence(ctx context.Context, flush func(context.Context, []int64) error) {
	ticker := time.NewTicker(5 * time.Second)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case now := <-ticker.C:
			h.mu.Lock()
			ids := make([]int64, 0, len(h.users))
			for id := range h.users {
				ids = append(ids, id)
			}
			for key, last := range h.typing {
				if now.Sub(last) >= 3*time.Second {
					delete(h.typing, key)
				}
			}
			h.mu.Unlock()
			if len(ids) == 0 {
				continue
			}
			batch, cancel := context.WithTimeout(ctx, 4*time.Second)
			err := flush(batch, ids)
			cancel()
			if err != nil && ctx.Err() == nil {
				log.Printf("presence pipeline: %v", err)
			}
		}
	}
}
