// Package natsub is the single source of truth for NATS subject names and
// JetStream stream layout used by every jamshedpur.tech backend service.
//
// Services MUST build subjects through this package instead of formatting
// strings by hand, so producers (core-api outbox relay) and consumers
// (gateway-ws, media-worker, notify-worker) can never drift apart.
package natsub

import "strconv"

// Fixed (non-parameterised) subjects.
const (
	// MediaVerify carries upload-confirmation jobs for media-worker.
	MediaVerify = "jsr.media.verify"
	// NotifyPush carries offline push requests for notify-worker.
	NotifyPush = "jsr.notify.push"
	// MapDelta carries MapPinDelta ServerFrames for the Jamshedpur map.
	MapDelta = "jsr.map.jsr.delta"
)

// Wildcard filters matching every subject of one family. Stream definitions
// and fan-in consumers use these.
const (
	ChannelMsgAll    = "jsr.chan.*.msg"
	CommunityCtrlAll = "jsr.comm.*.ctrl"
	UserDirectAll    = "jsr.user.*.direct"
	MediaAll         = "jsr.media.*"
	NotifyAll        = "jsr.notify.*"
	MapDeltaAll      = "jsr.map.*.delta"
)

// ChannelMsg returns the subject for message events in one channel:
// jsr.chan.<channelID>.msg.
func ChannelMsg(channelID int64) string {
	return build("jsr.chan.", channelID, ".msg")
}

// CommunityCtrl returns the subject for community control events (membership,
// role and channel changes): jsr.comm.<commID>.ctrl.
func CommunityCtrl(commID int64) string {
	return build("jsr.comm.", commID, ".ctrl")
}

// UserDirect returns the subject for events addressed to a single user
// (DMs, force-resync, session revocation): jsr.user.<userID>.direct.
func UserDirect(userID int64) string {
	return build("jsr.user.", userID, ".direct")
}

// build concatenates prefix, the decimal id and suffix with one allocation.
func build(prefix string, id int64, suffix string) string {
	b := make([]byte, 0, len(prefix)+20+len(suffix))
	b = append(b, prefix...)
	b = strconv.AppendInt(b, id, 10)
	b = append(b, suffix...)
	return string(b)
}
