package database

import (
	"path/filepath"
	"testing"
)

func TestUpgradeAndReopen(t *testing.T) {
	path := filepath.Join(t.TempDir(), "upgrade.db")
	open := func() *Database {
		db, err := Open(path)
		if err != nil {
			t.Fatal(err)
		}
		return db
	}
	closeDB := func(d *Database) {
		pool, err := d.Conn().DB()
		if err != nil {
			t.Fatal(err)
		}
		if err := pool.Close(); err != nil {
			t.Fatal(err)
		}
	}
	d := open()
	user, err := d.CreateUser("fixture", "local-test")
	if err != nil {
		t.Fatal(err)
	}
	other, err := d.CreateUser("fixture-other", "local-test")
	if err != nil {
		t.Fatal(err)
	}
	if err := d.SetDarkMode(user.Username, true); err != nil {
		t.Fatal(err)
	}
	for _, q := range []string{
		"DELETE FROM dns_forwarders",
		"UPDATE dns_configs SET port = 5353, auto_start = 1",
		"ALTER TABLE dns_configs DROP COLUMN cache_capacity",
		"ALTER TABLE dns_configs DROP COLUMN attempt_ms",
		"ALTER TABLE dns_configs DROP COLUMN budget_ms",
		"ALTER TABLE dns_configs DROP COLUMN query_log",
		"ALTER TABLE dns_configs DROP COLUMN stale_ttl",
		"ALTER TABLE dns_configs DROP COLUMN disable_prefetch",
	} {
		if err := d.Conn().Exec(q).Error; err != nil {
			t.Fatal(err)
		}
	}
	closeDB(d)
	d = open()
	defer closeDB(d)
	cfg, err := d.GetDnsConfig()
	if err != nil || cfg.Port != 5353 || !cfg.AutoStart || cfg.CacheCapacity == 0 || cfg.AttemptMS <= 0 || cfg.BudgetMS < cfg.AttemptMS || cfg.QueryLog || cfg.DisablePrefetch || cfg.StaleTTL != 0 {
		t.Fatal(cfg, err)
	}
	cfg.DisablePrefetch = true
	cfg.StaleTTL = 30
	if err := d.SaveDnsConfig(cfg); err != nil {
		t.Fatal(err)
	}
	if saved, err := d.GetDnsConfig(); err != nil || !saved.DisablePrefetch || saved.StaleTTL != 30 {
		t.Fatal(saved, err)
	}
	if peers, err := d.ListDnsForwarders(); err != nil || len(peers) != 0 {
		t.Fatal(peers, err)
	}
	if peer, err := d.FindByUsername(other.Username); err != nil || peer.DarkMode {
		t.Fatal("theme leaked between users", err)
	}
	if current, err := d.FindByUsername(user.Username); err != nil || !current.DarkMode {
		t.Fatal("theme did not persist", err)
	}
}
