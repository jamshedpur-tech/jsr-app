// Package rbac defines community permission bits and the checks built on them.
//
// A membership's permissions are a uint64 bitmask stored in
// memberships.role_bits (BIGINT). Only the low 8 bits are assigned, so every
// mask round-trips through int64 unchanged.
package rbac

// Permission bits. Values are persisted in the database; never renumber them.
const (
	PermRead         uint64 = 1 << iota // view channels and history
	PermSend                            // post messages in text channels
	PermUpload                          // attach media
	PermMentionAll                      // use @everyone / @here
	PermDeleteOthers                    // delete other members' messages
	PermManageChans                     // create, edit, reorder channels; post in announcements
	PermBan                             // ban and mute members
	PermAdmin                           // full control of the community
)

// PermAll is the union of every defined permission bit.
const PermAll = PermRead | PermSend | PermUpload | PermMentionAll |
	PermDeleteOthers | PermManageChans | PermBan | PermAdmin

// Preset role masks. Each role is a superset of the one before it.
const (
	RoleMember    = PermRead | PermSend | PermUpload
	RoleModerator = RoleMember | PermMentionAll | PermDeleteOthers | PermBan
	RoleAdmin     = RoleModerator | PermManageChans | PermAdmin
	// RoleOwner holds every permission. It has the same bits as RoleAdmin
	// today; community ownership itself (transfer, deletion) is decided by
	// communities.owner_id, not by a permission bit.
	RoleOwner = PermAll
)

// Channel kinds, matching channels.kind.
const (
	ChannelKindText         uint16 = 0
	ChannelKindAnnouncement uint16 = 1
	ChannelKindVoice        uint16 = 2 // Phase 2; no text messages
)

// Has reports whether bits contains every bit in perm. It is a plain bit test:
// PermAdmin does not imply other bits here. Has returns false for perm == 0 so
// that an unset permission argument never grants access.
func Has(bits, perm uint64) bool {
	return perm != 0 && bits&perm == perm
}

// Grant returns bits with perm added.
func Grant(bits, perm uint64) uint64 {
	return bits | perm
}

// Revoke returns bits with perm removed.
func Revoke(bits, perm uint64) uint64 {
	return bits &^ perm
}

// CanSendInChannel reports whether a member with roleBits may post a message
// in a channel of channelKind.
//
//   - Text channels require PermSend.
//   - Announcement channels require PermSend plus PermManageChans.
//   - PermAdmin may post in any text or announcement channel.
//   - Voice and unknown kinds deny everyone.
func CanSendInChannel(roleBits uint64, channelKind uint16) bool {
	admin := Has(roleBits, PermAdmin)
	switch channelKind {
	case ChannelKindText:
		return admin || Has(roleBits, PermSend)
	case ChannelKindAnnouncement:
		return admin || Has(roleBits, PermSend|PermManageChans)
	default:
		return false
	}
}
