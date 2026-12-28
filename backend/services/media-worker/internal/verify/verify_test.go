package verify

import (
	"context"
	"encoding/base64"
	"errors"
	"testing"
	"time"

	"github.com/jamshedpur-tech/jsr-app/backend/services/media-worker/internal/s3signer"
)

const webp = "RIFF\x22\x00\x00\x00WEBPVP8 "
const avif = "\x00\x00\x00\x20ftypavif\x00\x00\x00\x00avifmif1miafMA1B"

var spoofs = []string{"", "RIFF", "\xff\xd8\xff", "\x89PNG\r\n\x1a\n", "<html>WEBP</html>", "<svg></svg>", "\x7fELF", "MZ", "#!/bin/sh", "RIFF1234WAVE", "\x00\x00\x00\x10ftypmif1avif", "\x00\x00\x00\x10ftypmif10000avif", "\x00\x00\x00\x20ftypavif"}

// Single-pixel fixtures encoded with libwebp and libavif.
func TestEncodedImages(t *testing.T) {
	for mime, encoded := range map[string]string{
		"image/webp": "UklGRhoAAABXRUJQVlA4TA4AAAAvAAAAAAcQEf0PRET/Aw==",
		"image/avif": "AAAAHGZ0eXBhdmlmAAAAAGF2aWZtaWYxbWlhZgAAAOltZXRhAAAAAAAAACFoZGxyAAAAAAAAAABwaWN0AAAAAAAAAAAAAAAAAAAAAA5waXRtAAAAAAABAAAAHmlsb2MAAAAARAAAAQABAAAAAQAAAQ0AAAAUAAAAKGlpbmYAAAAAAAEAAAAaaW5mZQIAAAAAAQAAYXYwMUNvbG9yAAAAAGhpcHJwAAAASWlwY28AAAAUaXNwZQAAAAAAAAABAAAAAQAAAA5waXhpAAAAAAEIAAAADGF2MUOBABwAAAAAE2NvbHJuY2x4AAIAAgACgAAAABdpcG1hAAAAAAAAAAEAAQQBAoMEAAAAHG1kYXQSAAoEGAAOVTIKF8AAAQAll/9z6A==",
	} {
		data, err := base64.StdEncoding.DecodeString(encoded)
		if err != nil {
			t.Fatal(err)
		}
		if got, ok := DetectAllowedImageMagic(data); !ok || got != mime {
			t.Errorf("got %q for %s", got, mime)
		}
	}
}

func TestMagic(t *testing.T) {
	for data, want := range map[string]string{webp: "image/webp", avif: "image/avif", "\x00\x00\x00\x14ftypmif10000avis": "image/avif"} {
		if got, ok := DetectAllowedImageMagic([]byte(data)); !ok || got != want {
			t.Errorf("%q: %s", data, got)
		}
	}
	for _, data := range spoofs {
		if _, ok := DetectAllowedImageMagic([]byte(data)); ok {
			t.Errorf("accepted %q", data)
		}
	}
}

type fake struct {
	age                                    time.Duration
	body, mime                             string
	getErr, deleteErr                      error
	fetched, deleted, verified, rowDeleted bool
}

func (f *fake) Resolve(_ context.Context, _ string, _ bool, fn func(string, time.Duration) (bool, error)) error {
	ok, err := fn(f.mime, f.age)
	f.rowDeleted = err == nil && !ok
	f.verified = ok
	return err
}
func (f *fake) GetRange(_ context.Context, key string, a, b int64) ([]byte, error) {
	if key != "key" || a != 0 || b != 511 {
		return nil, errors.New("wrong range")
	}
	f.fetched = true
	return []byte(f.body), f.getErr
}
func (f *fake) DeleteObject(_ context.Context, key string) error {
	f.deleted = key == "key"
	return f.deleteErr
}

func TestMissingObjectPreservesPendingRow(t *testing.T) {
	f := &fake{age: 2 * time.Minute, getErr: s3signer.ErrMissing}
	delay, err := (Worker{f, f}).Verify(t.Context(), "key")
	if err != nil || delay != 0 || !f.fetched || f.deleted || f.verified || f.rowDeleted {
		t.Fatalf("expected ack with pending row, got delay=%v err=%v state=%+v", delay, err, f)
	}
}

func TestVerify(t *testing.T) {
	for _, data := range append(spoofs, avif, webp) {
		f := &fake{age: time.Minute, body: data, mime: "image/webp"}
		delay, err := (Worker{f, f}).Verify(t.Context(), "key")
		if err != nil || delay != 0 || f.verified != (data == webp) || f.deleted == f.verified {
			t.Errorf("unexpected result for %q", data)
		}
	}
	transient := errors.New("retry")
	for _, tc := range []struct {
		get, del       error
		deleted, retry bool
	}{
		{transient, nil, false, true}, {nil, transient, true, true},
	} {
		f := &fake{age: time.Hour, getErr: tc.get, deleteErr: tc.del}
		_, err := (Worker{f, f}).Verify(t.Context(), "key")
		if f.deleted != tc.deleted || (err != nil) != tc.retry || f.verified {
			t.Error(tc)
		}
	}
	f := &fake{}
	if delay, err := (Worker{f, f}).Verify(t.Context(), "key"); err != nil || delay < time.Minute || f.fetched || f.deleted {
		t.Fatal(delay, err)
	}
}
