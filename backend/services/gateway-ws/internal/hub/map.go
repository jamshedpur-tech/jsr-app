package hub

import "github.com/jamshedpur-tech/jsr-app/backend/pkg/natsub"

func mapSubject(region string) (string, bool) {
	switch region {
	case "", "jsr":
		return natsub.MapDelta, true
	default:
		return "", false
	}
}

func (c *conn) subscribeMap(region string) int {
	subject, ok := mapSubject(region)
	if !ok {
		return 400
	}
	if _, joined := c.subjects[subject]; joined {
		return 0
	}
	if err := c.h.join(c, subject); err != nil {
		return 503
	}
	return 0
}

func (c *conn) unsubscribeMap(region string) int {
	subject, ok := mapSubject(region)
	if !ok {
		return 400
	}
	if _, joined := c.subjects[subject]; joined {
		c.h.leave(c, subject)
	}
	return 0
}
