package users

import (
	"strings"
	"testing"

	pb "github.com/jamshedpur-tech/jsr-app/backend/pkg/gen/jsr/v1"
	"google.golang.org/protobuf/proto"
)

func TestValidProfile(t *testing.T) {
	for _, q := range []*pb.UpdateProfileRequest{{}, {Handle: proto.String("AB")}, {AvatarKey: proto.String("../avatar")}, {DisplayName: proto.String("  ")}, {DisplayName: proto.String(strings.Repeat("आ", 41))}} {
		if validProfile(q, 42) {
			t.Error("accepted", q)
		}
	}
	for _, q := range []*pb.UpdateProfileRequest{{AvatarKey: proto.String("")}, {Handle: proto.String("abc_123")}, {AvatarKey: proto.String("avatars/42/u.webp")}, {DisplayName: proto.String(strings.Repeat("आ", 40))}} {
		if !validProfile(q, 42) {
			t.Error("rejected", q)
		}
	}
}

func TestAvatarOwnership(t *testing.T) {
	for key, want := range map[string]bool{
		"": true, "avatars/42/a.webp": true, "media/42/sub/a.webp": true,
		"avatar/42/a.webp": true, "avatar/420/a.webp": false, "avatar/42/../43/a.webp": false,
		"avatars/420/a.webp": false, "media/4/a.webp": false, "avatars/a.webp": false,
		"internal/42/a.webp": false, "media/42/../43/a.webp": false, "avatars/42/": false,
	} {
		if validProfile(&pb.UpdateProfileRequest{AvatarKey: &key}, 42) != want {
			t.Errorf("avatar %q: want valid=%v", key, want)
		}
	}
}
