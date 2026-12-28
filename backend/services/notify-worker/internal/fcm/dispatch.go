package fcm

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
)

// PlatformAndroidFCM is device_tokens.platform for Android FCM tokens.
const PlatformAndroidFCM = 1

// MaxDevicesPerUser bounds the fan-out per user to the most recently
// refreshed tokens.
const MaxDevicesPerUser = 10

// Device is one registered push token.
type Device struct {
	UserID   int64
	DeviceID string
	Token    string
}

// TokenStore loads and prunes device tokens.
type TokenStore interface {
	Devices(ctx context.Context, userID int64) ([]Device, error)
	Delete(ctx context.Context, d Device) error
}

// DB is the subset of pgxpool.Pool used by PGTokenStore.
type DB interface {
	Query(ctx context.Context, sql string, args ...any) (pgx.Rows, error)
	Exec(ctx context.Context, sql string, args ...any) (pgconn.CommandTag, error)
}

const (
	devicesSQL = `SELECT device_id, push_token FROM device_tokens
WHERE user_id = $1 AND platform = $2 AND push_token <> ''
ORDER BY updated_at DESC LIMIT $3`
	// push_token is part of the predicate so a token the app re-registered
	// after FCM rejected the old one is not deleted.
	deleteSQL = `DELETE FROM device_tokens WHERE user_id = $1 AND device_id = $2 AND push_token = $3`
)

// PGTokenStore implements TokenStore on the device_tokens table.
type PGTokenStore struct {
	DB DB
}

// Devices implements TokenStore.
func (s *PGTokenStore) Devices(ctx context.Context, userID int64) ([]Device, error) {
	rows, err := s.DB.Query(ctx, devicesSQL, userID, PlatformAndroidFCM, MaxDevicesPerUser)
	if err != nil {
		return nil, fmt.Errorf("fcm: query device tokens: %w", err)
	}
	devs, err := pgx.CollectRows(rows, func(r pgx.CollectableRow) (Device, error) {
		d := Device{UserID: userID}
		return d, r.Scan(&d.DeviceID, &d.Token)
	})
	if err != nil {
		return nil, fmt.Errorf("fcm: scan device tokens: %w", err)
	}
	return devs, nil
}

// Delete implements TokenStore.
func (s *PGTokenStore) Delete(ctx context.Context, d Device) error {
	if _, err := s.DB.Exec(ctx, deleteSQL, d.UserID, d.DeviceID, d.Token); err != nil {
		return fmt.Errorf("fcm: delete device token: %w", err)
	}
	return nil
}

// Result summarises one Deliver call.
type Result struct {
	Sent   int // accepted by the sender
	Stale  int // UNREGISTERED tokens deleted
	Failed int // permanent or transient send failures
}

// Dispatcher sends one payload to every device of a user and prunes stale
// tokens.
type Dispatcher struct {
	Tokens TokenStore
	Sender Sender
	Log    *slog.Logger
	TTL    time.Duration
}

// Deliver pushes data to all devices of userID. It returns an error only
// for failures worth retrying (token lookup or transient send errors);
// permanent per-token failures are logged and counted.
func (d *Dispatcher) Deliver(ctx context.Context, userID int64, data map[string]string, collapseKey string) (Result, error) {
	var res Result
	devs, err := d.Tokens.Devices(ctx, userID)
	if err != nil {
		return res, fmt.Errorf("%w: %w", ErrRetryable, err)
	}
	log := d.logger()
	var retry []error
	for _, dev := range devs {
		err := d.Sender.Send(ctx, Message{Token: dev.Token, Data: data, CollapseKey: collapseKey, TTL: d.TTL})
		switch {
		case err == nil:
			res.Sent++
		case errors.Is(err, ErrUnregistered):
			res.Stale++
			if derr := d.Tokens.Delete(ctx, dev); derr != nil {
				log.WarnContext(ctx, "delete stale device token failed",
					"user_id", userID, "device_id", dev.DeviceID, "err", derr)
			} else {
				log.InfoContext(ctx, "deleted unregistered device token",
					"user_id", userID, "device_id", dev.DeviceID)
			}
		case errors.Is(err, ErrRetryable):
			res.Failed++
			retry = append(retry, err)
			log.WarnContext(ctx, "push send failed (retryable)",
				"user_id", userID, "device_id", dev.DeviceID, "err", err)
		default:
			res.Failed++
			log.ErrorContext(ctx, "push send failed (permanent)",
				"user_id", userID, "device_id", dev.DeviceID, "err", err)
		}
	}
	return res, errors.Join(retry...)
}

func (d *Dispatcher) logger() *slog.Logger {
	if d.Log != nil {
		return d.Log
	}
	return slog.Default()
}
