package communities

import (
	"errors"

	"github.com/jamshedpur-tech/jsr-app/backend/pkg/rbac"

	jsrv1 "github.com/jamshedpur-tech/jsr-app/backend/pkg/gen/jsr/v1"
)

// ErrInvalidChannelKind is returned by KindFromProto for CHANNEL_KIND_UNSPECIFIED
// and for values the server does not know.
var ErrInvalidChannelKind = errors.New("communities: invalid channel kind")

// KindFromProto maps a wire ChannelKind to the channels.kind SMALLINT value.
// The proto enum reserves 0 for UNSPECIFIED, so every SQL value is one lower
// than its proto counterpart.
func KindFromProto(k jsrv1.ChannelKind) (int16, error) {
	switch k {
	case jsrv1.ChannelKind_CHANNEL_KIND_TEXT:
		return int16(rbac.ChannelKindText), nil
	case jsrv1.ChannelKind_CHANNEL_KIND_ANNOUNCEMENT:
		return int16(rbac.ChannelKindAnnouncement), nil
	case jsrv1.ChannelKind_CHANNEL_KIND_VOICE:
		return int16(rbac.ChannelKindVoice), nil
	default:
		return 0, ErrInvalidChannelKind
	}
}

// KindToProto maps a channels.kind value to the wire enum. Unknown values map
// to CHANNEL_KIND_UNSPECIFIED so newer rows never masquerade as text channels.
func KindToProto(k int16) jsrv1.ChannelKind {
	switch k {
	case int16(rbac.ChannelKindText):
		return jsrv1.ChannelKind_CHANNEL_KIND_TEXT
	case int16(rbac.ChannelKindAnnouncement):
		return jsrv1.ChannelKind_CHANNEL_KIND_ANNOUNCEMENT
	case int16(rbac.ChannelKindVoice):
		return jsrv1.ChannelKind_CHANNEL_KIND_VOICE
	default:
		return jsrv1.ChannelKind_CHANNEL_KIND_UNSPECIFIED
	}
}

// CanManageChannels reports whether a member with roleBits may create or edit
// channels.
func CanManageChannels(roleBits uint64) bool {
	return rbac.Has(roleBits, rbac.PermManageChans) || rbac.Has(roleBits, rbac.PermAdmin)
}
