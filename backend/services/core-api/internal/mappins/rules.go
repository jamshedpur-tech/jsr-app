package mappins

import (
	"errors"
	"fmt"
	"math"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/google/uuid"

	jsrv1 "github.com/jamshedpur-tech/jsr-app/backend/pkg/gen/jsr/v1"
)

// Validation and lifetime rules. The bounding box matches the CHECK
// constraints on map_pins.lat_e6 and map_pins.lng_e6.
const (
	MinLatE6 = 22_650_000
	MaxLatE6 = 22_920_000
	MinLngE6 = 86_050_000
	MaxLngE6 = 86_380_000

	MaxTitleRunes = 80
	MaxDescRunes  = 500

	TrafficTTL    = 90 * time.Minute
	EventMaxTTL   = 7 * 24 * time.Hour
	UtilityMinTTL = 6 * time.Hour
	UtilityMaxTTL = 24 * time.Hour
	// SkewTolerance absorbs client clock drift: an end time up to this far
	// past a maximum is clamped instead of rejected.
	SkewTolerance = 5 * time.Minute

	// VoteExtension is added to TRAFFIC_ADVISORY and UTILITY_ALERT pins on a
	// voter's first counted +1, never past VoteExtensionCap after created_at.
	VoteExtension    = 30 * time.Minute
	VoteExtensionCap = 6 * time.Hour
	// ClearThreshold -1 votes, outnumbering the +1 votes, remove a
	// non-permanent pin (crowd-cleared).
	ClearThreshold = 3

	// MaxActivePins caps the live pins of one non-moderator author.
	MaxActivePins = 3

	// SyncOverlap is subtracted from the snapshot time to form next_since_ms.
	// It exceeds the 15 s http.Server WriteTimeout, which bounds every write
	// transaction, so a write committed after the snapshot is caught next time.
	SyncOverlap = 30 * time.Second
	// TombstoneRetention is how long removed pins are kept for delta sync.
	TombstoneRetention = 7 * 24 * time.Hour
	// MaxListPins bounds one GET /v1/map/pins response.
	MaxListPins = 5000
)

// draft is a structurally valid CreateMapPinRequest. Time rules are applied
// separately by pinTimes so an idempotent replay never fails on them.
type draft struct {
	Nonce           uuid.UUID
	Category        jsrv1.MapPinCategory
	Title           string
	Description     string
	LatE6           int32
	LngE6           int32
	LinkedChannelID int64
	StartsAtMs      int64
	EndsAtMs        int64
}

// validateCreate checks everything about a create request that does not
// depend on the clock or on the caller.
func validateCreate(req *jsrv1.CreateMapPinRequest) (draft, error) {
	nonce, err := uuid.Parse(req.GetClientNonce())
	if err != nil || nonce == uuid.Nil {
		return draft{}, errors.New("client_nonce must be a UUID")
	}
	switch req.GetCategory() {
	case jsrv1.MapPinCategory_MAP_PIN_CATEGORY_EVENT,
		jsrv1.MapPinCategory_MAP_PIN_CATEGORY_TRAFFIC_ADVISORY,
		jsrv1.MapPinCategory_MAP_PIN_CATEGORY_TOLL_INFRA,
		jsrv1.MapPinCategory_MAP_PIN_CATEGORY_UTILITY_ALERT:
	default:
		return draft{}, errors.New("category is invalid")
	}
	title, err := validateTitle(req.GetTitle())
	if err != nil {
		return draft{}, err
	}
	desc, err := validateDescription(req.GetDescription())
	if err != nil {
		return draft{}, err
	}
	lat, okLat := roundE6(req.GetLat(), MinLatE6, MaxLatE6)
	lng, okLng := roundE6(req.GetLng(), MinLngE6, MaxLngE6)
	if !okLat || !okLng {
		return draft{}, errors.New("location must be inside Jamshedpur")
	}
	if req.GetLinkedChannelId() < 0 {
		return draft{}, errors.New("linked_channel_id must not be negative")
	}
	if req.GetStartsAtMs() < 0 || req.GetEndsAtMs() < 0 {
		return draft{}, errors.New("starts_at_ms and ends_at_ms must not be negative")
	}
	return draft{
		Nonce:           nonce,
		Category:        req.GetCategory(),
		Title:           title,
		Description:     desc,
		LatE6:           lat,
		LngE6:           lng,
		LinkedChannelID: req.GetLinkedChannelId(),
		StartsAtMs:      req.GetStartsAtMs(),
		EndsAtMs:        req.GetEndsAtMs(),
	}, nil
}

// validateTitle trims the title and enforces 1..MaxTitleRunes printable runes.
func validateTitle(s string) (string, error) {
	if !utf8.ValidString(s) {
		return "", errors.New("title must be valid UTF-8")
	}
	s = strings.TrimSpace(s)
	n := utf8.RuneCountInString(s)
	if n == 0 || n > MaxTitleRunes {
		return "", fmt.Errorf("title must be 1 to %d characters", MaxTitleRunes)
	}
	for _, r := range s {
		if unicode.IsControl(r) {
			return "", errors.New("title must not contain control characters")
		}
	}
	return s, nil
}

// validateDescription trims the description and enforces MaxDescRunes.
// Line breaks and tabs are allowed; other control characters are not.
func validateDescription(s string) (string, error) {
	if !utf8.ValidString(s) {
		return "", errors.New("description must be valid UTF-8")
	}
	s = strings.TrimSpace(s)
	if utf8.RuneCountInString(s) > MaxDescRunes {
		return "", fmt.Errorf("description must be at most %d characters", MaxDescRunes)
	}
	for _, r := range s {
		if unicode.IsControl(r) && r != '\n' && r != '\r' && r != '\t' {
			return "", errors.New("description must not contain control characters")
		}
	}
	return s, nil
}

// roundE6 rounds degrees to integer microdegrees and checks the inclusive
// range [lo, hi].
func roundE6(deg float64, lo, hi int32) (int32, bool) {
	if math.IsNaN(deg) || math.IsInf(deg, 0) {
		return 0, false
	}
	v := math.Round(deg * 1e6)
	if v < float64(lo) || v > float64(hi) {
		return 0, false
	}
	return int32(v), true
}

// pinTimes applies the per-category lifetime rules at now. A zero expires
// means permanent; a zero starts means unset.
//
//	TRAFFIC_ADVISORY  starts/ends must be 0; expires = now + 90m.
//	EVENT             ends required and > now; past now+7d+skew is rejected,
//	                  otherwise clamped to now+7d. Optional starts < expires.
//	UTILITY_ALERT     ends optional (0 = now+6h); raised to now+6h, past
//	                  now+24h+skew rejected, otherwise clamped to now+24h.
//	TOLL_INFRA        starts/ends must be 0; permanent. Moderators only
//	                  (checked by the handler).
func pinTimes(cat jsrv1.MapPinCategory, now time.Time, startsAtMs, endsAtMs int64) (starts, expires time.Time, err error) {
	if cat != jsrv1.MapPinCategory_MAP_PIN_CATEGORY_EVENT && startsAtMs != 0 {
		return time.Time{}, time.Time{}, errors.New("starts_at_ms is only allowed for events")
	}
	switch cat {
	case jsrv1.MapPinCategory_MAP_PIN_CATEGORY_TRAFFIC_ADVISORY:
		if endsAtMs != 0 {
			return time.Time{}, time.Time{}, errors.New("traffic advisories expire automatically; ends_at_ms must be 0")
		}
		return time.Time{}, now.Add(TrafficTTL), nil

	case jsrv1.MapPinCategory_MAP_PIN_CATEGORY_EVENT:
		if endsAtMs == 0 {
			return time.Time{}, time.Time{}, errors.New("events require ends_at_ms")
		}
		ends := time.UnixMilli(endsAtMs)
		if !ends.After(now) {
			return time.Time{}, time.Time{}, errors.New("ends_at_ms must be in the future")
		}
		if ends.After(now.Add(EventMaxTTL + SkewTolerance)) {
			return time.Time{}, time.Time{}, errors.New("events can last at most 7 days")
		}
		expires = minTime(ends, now.Add(EventMaxTTL))
		if startsAtMs != 0 {
			starts = time.UnixMilli(startsAtMs)
			if !starts.Before(expires) {
				return time.Time{}, time.Time{}, errors.New("starts_at_ms must be before ends_at_ms")
			}
		}
		return starts, expires, nil

	case jsrv1.MapPinCategory_MAP_PIN_CATEGORY_UTILITY_ALERT:
		if endsAtMs == 0 {
			return time.Time{}, now.Add(UtilityMinTTL), nil
		}
		ends := time.UnixMilli(endsAtMs)
		if ends.After(now.Add(UtilityMaxTTL + SkewTolerance)) {
			return time.Time{}, time.Time{}, errors.New("utility alerts can last at most 24 hours")
		}
		return time.Time{}, maxTime(now.Add(UtilityMinTTL), minTime(ends, now.Add(UtilityMaxTTL))), nil

	case jsrv1.MapPinCategory_MAP_PIN_CATEGORY_TOLL_INFRA:
		if endsAtMs != 0 {
			return time.Time{}, time.Time{}, errors.New("infrastructure pins are permanent; ends_at_ms must be 0")
		}
		return time.Time{}, time.Time{}, nil
	}
	return time.Time{}, time.Time{}, errors.New("category is invalid")
}

// ---------------------------------------------------------------------------
// Votes
//
// These pure functions are the single source of truth for vote math. PGStore
// applies them to the row it holds FOR UPDATE, so the tests below exercise
// the production rules.

// contribution is what one vote adds to the public counters: shadowbanned
// (uncounted) votes add nothing.
func contribution(value int32, counted bool) int32 {
	if !counted {
		return 0
	}
	return value
}

// voteDeltas returns the counter changes when a voter's previous vote (0 for
// none) is replaced by value.
func voteDeltas(prev int32, prevCounted bool, value int32, counted bool) (dConfirm, dClear int32) {
	old, cur := contribution(prev, prevCounted), contribution(value, counted)
	return b2i(cur == 1) - b2i(old == 1), b2i(cur == -1) - b2i(old == -1)
}

// extendsTTL reports whether a vote earns the pin a VoteExtension. Only a
// voter's first vote counts, so flipping -1/+1 repeatedly cannot let one
// user push a pin to the cap.
func extendsTTL(hadVote bool, value int32, counted bool) bool {
	return !hadVote && counted && value == 1
}

// voteState is the part of a pin a vote can change.
type voteState struct {
	Category     jsrv1.MapPinCategory
	ConfirmCount int32
	ClearCount   int32
	ExpiresAt    time.Time // zero = permanent
	CreatedAt    time.Time
}

// voteOutcome is the new state after applyVote.
type voteOutcome struct {
	ConfirmCount int32
	ClearCount   int32
	ExpiresAt    time.Time
	Cleared      bool // crowd-cleared: remove with CROWD_CLEARED
}

// applyVote applies counter deltas and the TTL rules:
//   - extend adds VoteExtension to TRAFFIC_ADVISORY and UTILITY_ALERT pins,
//     capped at created_at + VoteExtensionCap; it never shortens a pin whose
//     expiry is already past the cap.
//   - a non-permanent pin is crowd-cleared once clear_count >= ClearThreshold
//     and clear_count > confirm_count. Permanent pins are never cleared.
func applyVote(s voteState, dConfirm, dClear int32, extend bool) voteOutcome {
	out := voteOutcome{
		ConfirmCount: max(0, s.ConfirmCount+dConfirm),
		ClearCount:   max(0, s.ClearCount+dClear),
		ExpiresAt:    s.ExpiresAt,
	}
	permanent := s.ExpiresAt.IsZero()
	extendable := s.Category == jsrv1.MapPinCategory_MAP_PIN_CATEGORY_TRAFFIC_ADVISORY ||
		s.Category == jsrv1.MapPinCategory_MAP_PIN_CATEGORY_UTILITY_ALERT
	if extend && !permanent && extendable {
		out.ExpiresAt = maxTime(s.ExpiresAt, minTime(s.ExpiresAt.Add(VoteExtension), s.CreatedAt.Add(VoteExtensionCap)))
	}
	out.Cleared = !permanent && out.ClearCount >= ClearThreshold && out.ClearCount > out.ConfirmCount
	return out
}

func b2i(b bool) int32 {
	if b {
		return 1
	}
	return 0
}

func minTime(a, b time.Time) time.Time {
	if a.Before(b) {
		return a
	}
	return b
}

func maxTime(a, b time.Time) time.Time {
	if a.After(b) {
		return a
	}
	return b
}
