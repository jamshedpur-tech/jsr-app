package communities

import (
	"context"
	"fmt"
	"strconv"

	"github.com/valkey-io/valkey-go"
)

// PresenceKeyPrefix prefixes the per-user presence key that gateway-ws keeps
// alive with SETEX while a socket is connected: p:<user_id>.
const PresenceKeyPrefix = "p:"

// mgetChunk bounds the keys per MGET so one huge member list does not create
// a single oversized command; the chunks are pipelined in one round trip.
const mgetChunk = 256

// Presence reports which users are online. The result has one entry per
// input ID, in order.
type Presence interface {
	Online(ctx context.Context, userIDs []int64) ([]bool, error)
}

// NoPresence reports every user offline. It is used when Valkey is not
// configured.
type NoPresence struct{}

// Online implements Presence.
func (NoPresence) Online(_ context.Context, userIDs []int64) ([]bool, error) {
	return make([]bool, len(userIDs)), nil
}

// ValkeyPresence reads presence keys from Valkey with pipelined MGETs.
type ValkeyPresence struct {
	client valkey.Client
}

// NewValkeyPresence returns a Valkey-backed Presence, or NoPresence when
// client is nil.
func NewValkeyPresence(client valkey.Client) Presence {
	if client == nil {
		return NoPresence{}
	}
	return &ValkeyPresence{client: client}
}

// Online implements Presence. A user is online when p:<user_id> exists.
func (p *ValkeyPresence) Online(ctx context.Context, userIDs []int64) ([]bool, error) {
	out := make([]bool, len(userIDs))
	if len(userIDs) == 0 {
		return out, nil
	}
	cmds := make(valkey.Commands, 0, (len(userIDs)+mgetChunk-1)/mgetChunk)
	for start := 0; start < len(userIDs); start += mgetChunk {
		chunk := userIDs[start:min(start+mgetChunk, len(userIDs))]
		keys := make([]string, len(chunk))
		for i, id := range chunk {
			keys[i] = PresenceKeyPrefix + strconv.FormatInt(id, 10)
		}
		cmds = append(cmds, p.client.B().Mget().Key(keys...).Build())
	}
	for i, res := range p.client.DoMulti(ctx, cmds...) {
		vals, err := res.ToArray()
		if err != nil {
			return make([]bool, len(userIDs)), fmt.Errorf("communities: presence mget: %w", err)
		}
		base := i * mgetChunk
		for j := range vals {
			if base+j < len(out) {
				out[base+j] = !vals[j].IsNil()
			}
		}
	}
	return out, nil
}
