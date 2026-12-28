package config

import "testing"

func TestLoad(t *testing.T) {
	for _, key := range []string{"PORT", "NODE_ID", "PASETO_PRIVATE_KEY_HEX", "EMAIL_FROM"} {
		t.Setenv(key, "")
	}
	t.Setenv("APP_ENV", "production")
	t.Setenv("PASETO_PRIVATE_KEY", "example")
	t.Setenv("OTP_FROM", "sender")
	t.Setenv("DATABASE_URL", "postgres://localhost")
	c, err := Load()
	if err != nil || c.AppEnv != "prod" || c.Port != "8080" || c.PrivateKeyHex != "example" || c.EmailFrom != "sender" {
		t.Fatal("compose aliases", err)
	}
	t.Setenv("APP_ENV", "dev")
	t.Setenv("NODE_ID", "1023")
	t.Setenv("PASETO_PRIVATE_KEY_HEX", "preferred")
	t.Setenv("EMAIL_FROM", "override")
	c, err = Load()
	if err != nil || c.NodeID != 1023 || c.PrivateKeyHex != "preferred" || c.EmailFrom != "override" {
		t.Fatal("env precedence", err)
	}
	for k, v := range map[string]string{"APP_ENV": "", "PORT": "65536", "NODE_ID": "1024", "DATABASE_URL": ""} {
		t.Run(k, func(t *testing.T) {
			t.Setenv(k, v)
			if _, err := Load(); err == nil {
				t.Fatal("accepted invalid config")
			}
		})
	}
}
