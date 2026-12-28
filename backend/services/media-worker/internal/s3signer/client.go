// Package s3signer signs short-lived S3 requests using SigV4 query authentication.
package s3signer

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"strconv"
	"strings"
	"time"
)

const TTL = 60 * time.Second

// PutIfNoneMatch is the required If-None-Match value on every presigned PUT.
const PutIfNoneMatch = "*"

var ErrMissing = errors.New("object missing")

type Client struct {
	internal, upload, public string
	access, secret, region   string
	http                     *http.Client
}

func FromEnv() (*Client, error) {
	endpoint := os.Getenv("R2_ENDPOINT")
	external := os.Getenv("R2_PUBLIC_ENDPOINT")
	if external == "" {
		external = endpoint
	}
	bucket := os.Getenv("R2_BUCKET")
	c := &Client{access: os.Getenv("R2_ACCESS_KEY_ID"), secret: os.Getenv("R2_SECRET_ACCESS_KEY"), region: os.Getenv("R2_REGION"),
		http: &http.Client{Timeout: 8 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}}
	if bucket == "" || strings.ContainsAny(bucket, "/?#:@") || c.access == "" || c.secret == "" {
		return nil, errors.New("missing or invalid R2 bucket or credentials")
	}
	if c.region == "" {
		c.region = "us-east-1"
		if u, err := url.Parse(endpoint); err == nil && strings.HasSuffix(u.Hostname(), ".r2.cloudflarestorage.com") {
			c.region = "auto"
		}
	}
	pathStyle := true
	if v := os.Getenv("R2_FORCE_PATH_STYLE"); v != "" {
		var err error
		pathStyle, err = strconv.ParseBool(v)
		if err != nil {
			return nil, err
		}
	}
	base := func(raw string, addBucket bool) (string, error) {
		u, err := url.Parse(raw)
		if err != nil || u.Hostname() == "" || (u.Scheme != "http" && u.Scheme != "https") || u.User != nil || u.RawQuery != "" || u.Fragment != "" {
			return "", errors.New("invalid R2 endpoint")
		}
		if addBucket {
			if pathStyle {
				u = u.JoinPath(bucket)
			} else {
				u.Host = bucket + "." + u.Host
			}
		}
		return strings.TrimRight(u.String(), "/"), nil
	}
	var err error
	if c.internal, err = base(endpoint, true); err != nil {
		return nil, err
	}
	if c.upload, err = base(external, true); err != nil {
		return nil, err
	}
	c.public = c.upload
	if v := os.Getenv("R2_PUBLIC_BASE_URL"); v != "" {
		c.public, err = base(v, false)
	}
	return c, err
}

func mac(key []byte, data string) []byte {
	h := hmac.New(sha256.New, key)
	h.Write([]byte(data))
	return h.Sum(nil)
}

func escape(key string) string {
	return strings.NewReplacer("+", "%20", "%2F", "/").Replace(url.QueryEscape(key))
}

func (c *Client) sign(base, method, key, headers string, now time.Time) string {
	u, _ := url.Parse(base + "/" + escape(key)) // base validated by FromEnv
	names := "host"
	headers += "host:" + u.Host + "\n"
	if method == http.MethodPut {
		names = "content-length;content-type;host;if-none-match"
		headers += "if-none-match:" + PutIfNoneMatch + "\n"
	}
	stamp := now.UTC().Format("20060102T150405Z")
	day := stamp[:8]
	scope := day + "/" + c.region + "/s3/aws4_request"
	query := url.Values{
		"X-Amz-Algorithm":     {"AWS4-HMAC-SHA256"},
		"X-Amz-Credential":    {c.access + "/" + scope},
		"X-Amz-Date":          {stamp},
		"X-Amz-Expires":       {strconv.Itoa(int(TTL / time.Second))},
		"X-Amz-SignedHeaders": {names},
	}.Encode()
	canonical := strings.Join([]string{method, u.EscapedPath(), query, headers, names, "UNSIGNED-PAYLOAD"}, "\n")
	toSign := fmt.Sprintf("AWS4-HMAC-SHA256\n%s\n%s\n%x", stamp, scope, sha256.Sum256([]byte(canonical)))
	k := []byte("AWS4" + c.secret)
	for _, part := range []string{day, c.region, "s3", "aws4_request"} {
		k = mac(k, part)
	}
	u.RawQuery = query + "&X-Amz-Signature=" + hex.EncodeToString(mac(k, toSign))
	return u.String()
}

func (c *Client) PresignPut(key, mime string, size int64, now time.Time) (upload, public string, expires time.Time) {
	headers := fmt.Sprintf("content-length:%d\ncontent-type:%s\n", size, mime)
	return c.sign(c.upload, "PUT", key, headers, now), c.public + "/" + escape(key), now.Truncate(time.Second).Add(TTL)
}

func (c *Client) request(ctx context.Context, method, key, interval string) (*http.Response, error) {
	target := c.sign(c.internal, method, key, "", time.Now())
	req, err := http.NewRequestWithContext(ctx, method, target, nil)
	if err != nil {
		return nil, err
	}
	if interval != "" {
		req.Header.Set("Range", interval)
	}
	res, err := c.http.Do(req)
	if err != nil {
		return nil, errors.New("S3 request failed")
	} // avoid logging signed URLs
	return res, nil
}

func (c *Client) GetRange(ctx context.Context, key string, start, end int64) ([]byte, error) {
	if start < 0 || end < start || end-start >= 512 {
		return nil, errors.New("invalid media range")
	}
	res, err := c.request(ctx, "GET", key, fmt.Sprintf("bytes=%d-%d", start, end))
	if err != nil {
		return nil, err
	}
	defer res.Body.Close()
	switch res.StatusCode {
	case 404:
		return nil, ErrMissing
	case 200, 206:
		return io.ReadAll(io.LimitReader(res.Body, end-start+1))
	default:
		return nil, fmt.Errorf("S3 GET status %d", res.StatusCode)
	}
}

func (c *Client) DeleteObject(ctx context.Context, key string) error {
	res, err := c.request(ctx, "DELETE", key, "")
	if err != nil {
		return err
	}
	defer res.Body.Close()
	if res.StatusCode != 404 && res.StatusCode/100 != 2 {
		return fmt.Errorf("S3 DELETE status %d", res.StatusCode)
	}
	return nil
}
