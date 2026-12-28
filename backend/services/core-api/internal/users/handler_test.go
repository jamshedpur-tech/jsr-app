package users

import (
	"strings"
	"testing"

	pb "github.com/jamshedpur-tech/jsr-app/backend/pkg/gen/jsr/v1"
	"google.golang.org/protobuf/proto"
)

func TestValidProfile(t *testing.T) {
	for _, q := range []*pb.UpdateProfileRequest{{}, {Handle: proto.String("AB")}, {AvatarKey: proto.String("../avatar")}, {DisplayName: proto.String("  ")}, {DisplayName: proto.String(strings.Repeat("आ", 41))}} {
		if validProfile(q) {
			t.Error("accepted", q)
		}
	}
	for _, q := range []*pb.UpdateProfileRequest{{AvatarKey: proto.String("")}, {Handle: proto.String("abc_123")}, {AvatarKey: proto.String("avatars/u.webp")}, {DisplayName: proto.String(strings.Repeat("आ", 40))}} {
		if !validProfile(q) {
			t.Error("rejected", q)
		}
	}
}
