package host

import (
	"strings"
	"testing"
)

func TestSMTPConfigurationStaysOnHost(t *testing.T) {
	t.Setenv("MIKA_SMTP_HOST", "mail.example.com")
	t.Setenv("MIKA_SMTP_PORT", "465")
	t.Setenv("MIKA_SMTP_SECURITY", "tls")
	t.Setenv("MIKA_SMTP_USERNAME", "auth@example.com")
	t.Setenv("MIKA_SMTP_PASSWORD", "smtp-host-secret")
	t.Setenv("MIKA_SMTP_FROM", "")
	t.Setenv("MIKA_SMTP_INSECURE_SKIP_VERIFY", "true")
	cfg := Load(t.TempDir())
	if cfg.SMTP.Host != "mail.example.com" || cfg.SMTP.Port != 465 || cfg.SMTP.Security != "tls" || cfg.SMTP.Username != "auth@example.com" || cfg.SMTP.Password != "smtp-host-secret" || cfg.SMTP.From != "auth@example.com" || !cfg.SMTP.InsecureSkipVerify {
		t.Fatal("SMTP config was not loaded")
	}
	if err := cfg.SMTP.Validate(); err != nil {
		t.Fatal(err)
	}
	env := strings.Join(containerEnv(StartSpec{Token: "task-token"}), "\n")
	if strings.Contains(env, "smtp-host-secret") || strings.Contains(env, "MIKA_SMTP_") {
		t.Fatal("SMTP credentials passed to task container")
	}
}
