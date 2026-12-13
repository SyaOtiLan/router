package common

import (
	"strings"
	"testing"

	"github.com/yeying-community/router/common/config"
)

func TestApplyAppConfigRequiresRedisConnString(t *testing.T) {
	cfg := defaultAppConfig()
	cfg.Redis.ConnString = ""

	err := ApplyAppConfig(&cfg, false, false)
	if err == nil {
		t.Fatal("ApplyAppConfig returned nil error, want error")
	}
	if !strings.Contains(err.Error(), "redis.conn_string is required") {
		t.Fatalf("unexpected error: %v", err)
	}
}

func TestApplyAppConfigAcceptsRedisWithoutCacheType(t *testing.T) {
	cfg := defaultAppConfig()
	cfg.Redis.ConnString = "redis://127.0.0.1:6379/0"

	if err := ApplyAppConfig(&cfg, false, false); err != nil {
		t.Fatalf("ApplyAppConfig returned error: %v", err)
	}
}

func TestApplyAppConfigForModeRequiresRedisExceptMigration(t *testing.T) {
	for _, mode := range []config.RuntimeMode{config.RuntimeModeAPI, config.RuntimeModeWorker} {
		t.Run(string(mode), func(t *testing.T) {
			cfg := defaultAppConfig()
			cfg.Redis.ConnString = ""
			if err := ApplyAppConfigForMode(&cfg, false, false, mode); err == nil || !strings.Contains(err.Error(), "redis.conn_string is required") {
				t.Fatalf("ApplyAppConfigForMode(%s) error = %v, want Redis requirement", mode, err)
			}
		})
	}

	cfg := defaultAppConfig()
	cfg.Redis.ConnString = ""
	if err := ApplyAppConfigForMode(&cfg, false, false, config.RuntimeModeMigrate); err != nil {
		t.Fatalf("migration mode rejected an empty Redis configuration: %v", err)
	}
}

func TestMigrationModeDoesNotRequireAPIListenPort(t *testing.T) {
	cfg := defaultAppConfig()
	cfg.Server.Port = 0
	cfg.Database.SQLDSN = "postgres://router:test@127.0.0.1/router?sslmode=disable"
	cfg.Redis.ConnString = ""

	if err := ApplyAppConfigForMode(&cfg, false, false, config.RuntimeModeMigrate); err != nil {
		t.Fatalf("ApplyAppConfigForMode(migrate) error = %v, want success without Redis or an API port", err)
	}
}

func TestApplyAppConfigForModeOverridesLegacyNodeRole(t *testing.T) {
	cfg := defaultAppConfig()
	cfg.Redis.ConnString = "redis://127.0.0.1:6379/0"
	cfg.Node.Type = "slave"

	if err := ApplyAppConfigForMode(&cfg, false, false, config.RuntimeModeAPI); err != nil {
		t.Fatalf("API mode: %v", err)
	}
	if !config.IsAPIMode() || config.IsMasterNode {
		t.Fatalf("API mode selected unexpected role: mode=%q master=%v", config.Mode, config.IsMasterNode)
	}

	if err := ApplyAppConfigForMode(&cfg, false, false, config.RuntimeModeWorker); err != nil {
		t.Fatalf("Worker mode: %v", err)
	}
	if !config.IsWorkerMode() || !config.IsMasterNode || !config.RunsBackgroundWorkers() {
		t.Fatalf("Worker mode selected unexpected role: mode=%q master=%v", config.Mode, config.IsMasterNode)
	}
}

func TestNormalizeTrustedIssuerDIDsRequiresDidKey(t *testing.T) {
	const validIssuer = "did:key:z6MknfU5M7AQe5P27LTneQDa8WuTQKsMADeFBrn8RKG4DqGu"

	got, err := normalizeTrustedIssuerDIDs([]string{"", " " + validIssuer + " ", validIssuer})
	if err != nil {
		t.Fatalf("normalizeTrustedIssuerDIDs returned error: %v", err)
	}
	if len(got) != 1 || got[0] != validIssuer {
		t.Fatalf("normalizeTrustedIssuerDIDs = %#v, want single valid issuer", got)
	}

	_, err = normalizeTrustedIssuerDIDs([]string{"did:web:127.0.0.1:8100"})
	if err == nil {
		t.Fatal("normalizeTrustedIssuerDIDs returned nil error, want invalid did:key error")
	}
	if !strings.Contains(err.Error(), "ucan.trusted_issuer_dids contains invalid issuer DID") {
		t.Fatalf("unexpected error: %v", err)
	}
}
