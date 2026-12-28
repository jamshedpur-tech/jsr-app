package rbac

import (
	"math"
	"math/bits"
	"testing"
)

var allPerms = []struct {
	name string
	bit  uint64
}{
	{"PermRead", PermRead},
	{"PermSend", PermSend},
	{"PermUpload", PermUpload},
	{"PermMentionAll", PermMentionAll},
	{"PermDeleteOthers", PermDeleteOthers},
	{"PermManageChans", PermManageChans},
	{"PermBan", PermBan},
	{"PermAdmin", PermAdmin},
}

// TestPermissionValues pins the persisted bit positions.
func TestPermissionValues(t *testing.T) {
	for i, p := range allPerms {
		if want := uint64(1) << i; p.bit != want {
			t.Errorf("%s = %#x, want %#x", p.name, p.bit, want)
		}
	}
	if PermAll != 0xFF {
		t.Errorf("PermAll = %#x, want 0xff", PermAll)
	}
	// Schema default memberships.role_bits = 1 must mean read-only.
	if PermRead != 1 {
		t.Errorf("PermRead = %d, want 1 to match schema default", PermRead)
	}
}

func TestPermissionsAreDistinctSingleBits(t *testing.T) {
	var union uint64
	for _, p := range allPerms {
		if bits.OnesCount64(p.bit) != 1 {
			t.Errorf("%s = %#x is not a single bit", p.name, p.bit)
		}
		if union&p.bit != 0 {
			t.Errorf("%s overlaps another permission", p.name)
		}
		union |= p.bit
	}
	if union != PermAll {
		t.Errorf("union of permissions = %#x, PermAll = %#x", union, PermAll)
	}
}

func TestMasksFitInBigint(t *testing.T) {
	for name, m := range map[string]uint64{
		"PermAll": PermAll, "RoleMember": RoleMember, "RoleModerator": RoleModerator,
		"RoleAdmin": RoleAdmin, "RoleOwner": RoleOwner,
	} {
		if m > math.MaxInt64 {
			t.Errorf("%s = %#x does not fit in BIGINT", name, m)
		}
		if uint64(int64(m)) != m {
			t.Errorf("%s does not round-trip through int64", name)
		}
	}
}

func TestRolePresets(t *testing.T) {
	cases := []struct {
		role    string
		mask    uint64
		granted []uint64
		denied  []uint64
	}{
		{
			role:    "RoleMember",
			mask:    RoleMember,
			granted: []uint64{PermRead, PermSend, PermUpload},
			denied:  []uint64{PermMentionAll, PermDeleteOthers, PermManageChans, PermBan, PermAdmin},
		},
		{
			role:    "RoleModerator",
			mask:    RoleModerator,
			granted: []uint64{PermRead, PermSend, PermUpload, PermMentionAll, PermDeleteOthers, PermBan},
			denied:  []uint64{PermManageChans, PermAdmin},
		},
		{
			role: "RoleAdmin",
			mask: RoleAdmin,
			granted: []uint64{PermRead, PermSend, PermUpload, PermMentionAll, PermDeleteOthers,
				PermManageChans, PermBan, PermAdmin},
		},
		{
			role: "RoleOwner",
			mask: RoleOwner,
			granted: []uint64{PermRead, PermSend, PermUpload, PermMentionAll, PermDeleteOthers,
				PermManageChans, PermBan, PermAdmin},
		},
	}
	for _, tc := range cases {
		t.Run(tc.role, func(t *testing.T) {
			for _, p := range tc.granted {
				if !Has(tc.mask, p) {
					t.Errorf("%s missing %#x", tc.role, p)
				}
			}
			for _, p := range tc.denied {
				if Has(tc.mask, p) {
					t.Errorf("%s unexpectedly has %#x", tc.role, p)
				}
			}
			if tc.mask&^PermAll != 0 {
				t.Errorf("%s has undefined bits %#x", tc.role, tc.mask&^PermAll)
			}
		})
	}
}

func TestRoleHierarchy(t *testing.T) {
	chain := []struct {
		name string
		mask uint64
	}{
		{"RoleMember", RoleMember},
		{"RoleModerator", RoleModerator},
		{"RoleAdmin", RoleAdmin},
		{"RoleOwner", RoleOwner},
	}
	for i := 1; i < len(chain); i++ {
		lo, hi := chain[i-1], chain[i]
		if !Has(hi.mask, lo.mask) {
			t.Errorf("%s is not a superset of %s", hi.name, lo.name)
		}
	}
	if RoleOwner != PermAll {
		t.Errorf("RoleOwner = %#x, want PermAll", RoleOwner)
	}
}

func TestHas(t *testing.T) {
	cases := []struct {
		name string
		bits uint64
		perm uint64
		want bool
	}{
		{"single bit present", PermRead | PermSend, PermSend, true},
		{"single bit absent", PermRead, PermSend, false},
		{"all of combined perm present", RoleMember, PermRead | PermUpload, true},
		{"only some of combined perm present", PermRead, PermRead | PermSend, false},
		{"zero bits", 0, PermRead, false},
		{"zero perm never grants", PermAll, 0, false},
		{"zero perm on zero bits", 0, 0, false},
		{"admin does not imply other bits", PermAdmin, PermSend, false},
		{"undefined high bit does not grant read", 1 << 63, PermRead, false},
		{"exact match", PermBan, PermBan, true},
	}
	for _, tc := range cases {
		if got := Has(tc.bits, tc.perm); got != tc.want {
			t.Errorf("%s: Has(%#x, %#x) = %v, want %v", tc.name, tc.bits, tc.perm, got, tc.want)
		}
	}
}

func TestGrantRevoke(t *testing.T) {
	b := Grant(0, PermRead)
	if b != PermRead {
		t.Fatalf("Grant(0, PermRead) = %#x", b)
	}
	b = Grant(b, PermSend|PermUpload)
	if b != RoleMember {
		t.Fatalf("after granting send+upload = %#x, want RoleMember %#x", b, RoleMember)
	}
	if Grant(b, PermSend) != b {
		t.Fatal("Grant must be idempotent")
	}

	b = Revoke(b, PermUpload)
	if Has(b, PermUpload) || !Has(b, PermRead|PermSend) {
		t.Fatalf("Revoke(PermUpload) = %#x", b)
	}
	if Revoke(b, PermUpload) != b {
		t.Fatal("Revoke must be idempotent")
	}
	if Revoke(b, PermBan) != b {
		t.Fatal("revoking an absent bit must not change the mask")
	}
	if got := Revoke(RoleAdmin, PermAll); got != 0 {
		t.Fatalf("Revoke(RoleAdmin, PermAll) = %#x, want 0", got)
	}
	if got := Revoke(Grant(RoleModerator, PermManageChans), PermManageChans); got != RoleModerator {
		t.Fatalf("grant then revoke = %#x, want RoleModerator %#x", got, RoleModerator)
	}
	// Grant and Revoke do not mutate their input.
	orig := RoleMember
	_ = Grant(orig, PermBan)
	_ = Revoke(orig, PermRead)
	if orig != RoleMember {
		t.Fatal("input mask was mutated")
	}
}

func TestCanSendInChannel(t *testing.T) {
	cases := []struct {
		name string
		bits uint64
		kind uint16
		want bool
	}{
		// Text channels.
		{"member text", RoleMember, ChannelKindText, true},
		{"moderator text", RoleModerator, ChannelKindText, true},
		{"admin text", RoleAdmin, ChannelKindText, true},
		{"owner text", RoleOwner, ChannelKindText, true},
		{"read-only text", PermRead, ChannelKindText, false},
		{"no perms text", 0, ChannelKindText, false},
		{"send revoked (muted) text", Revoke(RoleMember, PermSend), ChannelKindText, false},
		{"admin bit alone text", PermAdmin, ChannelKindText, true},

		// Announcement channels.
		{"member announcement", RoleMember, ChannelKindAnnouncement, false},
		{"moderator announcement", RoleModerator, ChannelKindAnnouncement, false},
		{"admin announcement", RoleAdmin, ChannelKindAnnouncement, true},
		{"owner announcement", RoleOwner, ChannelKindAnnouncement, true},
		{"member + manage chans announcement", Grant(RoleMember, PermManageChans), ChannelKindAnnouncement, true},
		{"manage chans without send announcement", PermRead | PermManageChans, ChannelKindAnnouncement, false},
		{"admin bit alone announcement", PermAdmin, ChannelKindAnnouncement, true},
		{"admin without send announcement", Revoke(RoleAdmin, PermSend), ChannelKindAnnouncement, true},
		{"read-only announcement", PermRead, ChannelKindAnnouncement, false},

		// Voice and unknown kinds deny everyone.
		{"member voice", RoleMember, ChannelKindVoice, false},
		{"owner voice", RoleOwner, ChannelKindVoice, false},
		{"owner unknown kind", RoleOwner, 3, false},
		{"owner max kind", RoleOwner, math.MaxUint16, false},
	}
	for _, tc := range cases {
		if got := CanSendInChannel(tc.bits, tc.kind); got != tc.want {
			t.Errorf("%s: CanSendInChannel(%#x, %d) = %v, want %v", tc.name, tc.bits, tc.kind, got, tc.want)
		}
	}
}

func TestChannelKindValues(t *testing.T) {
	// Must match channels.kind: 0=text, 1=announcement, 2=voice.
	if ChannelKindText != 0 || ChannelKindAnnouncement != 1 || ChannelKindVoice != 2 {
		t.Fatalf("channel kinds = %d/%d/%d, want 0/1/2", ChannelKindText, ChannelKindAnnouncement, ChannelKindVoice)
	}
}

// TestCanSendInChannelExhaustive checks every combination of defined bits
// against the documented rules.
func TestCanSendInChannelExhaustive(t *testing.T) {
	for m := uint64(0); m <= PermAll; m++ {
		admin := m&PermAdmin != 0
		send := m&PermSend != 0
		manage := m&PermManageChans != 0
		if got, want := CanSendInChannel(m, ChannelKindText), admin || send; got != want {
			t.Fatalf("text mask %#x: got %v, want %v", m, got, want)
		}
		if got, want := CanSendInChannel(m, ChannelKindAnnouncement), admin || (send && manage); got != want {
			t.Fatalf("announcement mask %#x: got %v, want %v", m, got, want)
		}
		if CanSendInChannel(m, ChannelKindVoice) {
			t.Fatalf("voice mask %#x: got true", m)
		}
	}
}
