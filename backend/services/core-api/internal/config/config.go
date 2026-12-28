package config

import (
	"cmp"
	"errors"
	"os"
	"strconv"
)

type Config struct {
	Port, AppEnv, DatabaseURL, NATSURL, ValkeyAddr         string
	PrivateKeyHex, GoogleClientID, ResendAPIKey, EmailFrom string
	NodeID                                                 uint16
}

func Load() (Config, error) {
	env := os.Getenv
	c := Config{
		Port:           cmp.Or(env("PORT"), "8080"),
		AppEnv:         env("APP_ENV"),
		DatabaseURL:    env("DATABASE_URL"),
		NATSURL:        cmp.Or(env("NATS_URL"), "nats://localhost:4222"),
		ValkeyAddr:     cmp.Or(env("VALKEY_ADDR"), "localhost:6379"),
		PrivateKeyHex:  cmp.Or(env("PASETO_PRIVATE_KEY_HEX"), env("PASETO_PRIVATE_KEY")),
		GoogleClientID: env("GOOGLE_CLIENT_ID"),
		ResendAPIKey:   env("RESEND_API_KEY"),
		EmailFrom:      cmp.Or(env("EMAIL_FROM"), env("OTP_FROM")),
	}
	switch c.AppEnv {
	case "production":
		c.AppEnv = "prod"
	case "prod", "dev":
	default:
		return Config{}, errors.New("APP_ENV must be dev or prod")
	}
	if c.DatabaseURL == "" || c.PrivateKeyHex == "" {
		return Config{}, errors.New("DATABASE_URL and PASETO_PRIVATE_KEY_HEX required")
	}
	if c.ResendAPIKey != "" && c.EmailFrom == "" {
		return Config{}, errors.New("EMAIL_FROM required for Resend")
	}
	if n, err := strconv.ParseUint(c.Port, 10, 16); err != nil || n == 0 {
		return Config{}, errors.New("invalid PORT")
	}
	node, err := strconv.ParseUint(cmp.Or(env("NODE_ID"), "1"), 10, 10)
	if err != nil {
		return Config{}, errors.New("invalid NODE_ID")
	}
	c.NodeID = uint16(node)
	return c, nil
}
