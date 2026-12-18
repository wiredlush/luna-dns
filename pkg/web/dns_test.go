package web

import (
	"encoding/json"
	"fmt"
	"net"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"github.com/gofiber/fiber/v2"
	"github.com/wiredlush/luna-dns/pkg/database"
	"github.com/wiredlush/luna-dns/pkg/dns"
)

func TestDNSChanges(t *testing.T) {
	db, err := database.Open(filepath.Join(t.TempDir(), "dns.db"))
	if err != nil {
		t.Fatal(err)
	}
	pool, err := db.Conn().DB()
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	s := &Server{db: db}
	defer func() {
		if e := s.getEngine(); e != nil {
			e.Stop()
		}
	}()
	app := fiber.New()
	app.Post("/config", s.saveDnsConfig)
	app.Post("/blocklist", s.createBlocklistEntry)
	app.Delete("/blocklist", s.clearBlocklist)
	app.Get("/config", s.getDnsConfig)
	app.Post("/forwarders", s.createForwarder)
	app.Delete("/forwarders/:id", s.deleteForwarder)
	app.Post("/records", s.createRecord)
	app.Delete("/records/:id", s.deleteRecord)
	app.Post("/start", s.startDns)
	app.Post("/stop", s.stopDns)
	app.Post("/restart", s.restartDns)
	call := func(method, path, body string, status int) dnsConfigResponse {
		t.Helper()
		req := httptest.NewRequest(method, path, strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		res, err := app.Test(req, -1)
		if err != nil {
			t.Fatal(err)
		}
		defer res.Body.Close()
		if res.StatusCode != status {
			t.Fatalf("%s %s: got %d instead of %d", method, path, res.StatusCode, status)
		}
		var result dnsConfigResponse
		if path == "/config" && status == 200 {
			if err := json.NewDecoder(res.Body).Decode(&result); err != nil {
				t.Fatal(err)
			}
		}
		return result
	}
	for _, bad := range []string{`{"addr":"bad ip"}`, `{"port":65536}`, `{"network":"tls"}`, `{"cache_ttl":0}`, `{"attempt_timeout_ms":60001}`, `{"cache_capacity":-1}`} {
		call("POST", "/config", bad, 400)
	}
	call("POST", "/forwarders", `{"addr":"invalid ip","network":"udp","port":53}`, 400)
	call("POST", "/records", `{"host":"invalid","ip":"127.0.0.1"}`, 400)
	call("POST", "/records", `{"host":"demo.test","ip":"300.1.1.1"}`, 400)
	if rows, err := db.ListDnsRecords(); err != nil || len(rows) != 0 {
		t.Fatal(rows, err)
	}
	listener := func() *net.UDPConn {
		ln, err := net.ListenUDP("udp", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1)})
		if err != nil {
			t.Fatal(err)
		}
		return ln
	}
	occupied := listener()
	defer occupied.Close()
	free := listener()
	port := free.LocalAddr().(*net.UDPAddr).Port
	free.Close()
	call("POST", "/config", fmt.Sprintf(`{"addr":"127.0.0.1","port":%d,"query_log":true,"attempt_timeout_ms":120,"query_timeout_ms":240,"cache_capacity":31}`, port), 200)
	cfg := call("GET", "/config", "", 200)
	if !cfg.QueryLog || cfg.AttemptMS != 120 || cfg.BudgetMS != 240 || cfg.CacheCapacity != 31 {
		t.Fatalf("missing settings: %+v", cfg.DnsConfig)
	}
	check := func(sql string) {
		t.Helper()
		if err := db.Conn().Exec(sql).Error; err != nil {
			t.Fatal(err)
		}
	}
	check("CREATE TRIGGER fail_config BEFORE UPDATE ON dns_configs BEGIN SELECT RAISE(FAIL,'read only'); END")
	call("POST", "/config", `{"port":1234}`, 500)
	call("POST", "/start", "", 500)
	if s.getEngine() != nil {
		t.Fatal("failed start published engine")
	}
	check("DROP TRIGGER fail_config")
	check("DELETE FROM dns_forwarders")
	call("POST", "/start", "", 200)
	call("POST", "/records", `{"host":"Demo.Test.","ip":"127.0.0.2"}`, 201)
	call("POST", "/records", `{"host":"demo.test","ip":"127.0.0.3"}`, 409)
	resolve := func(name, ip string) {
		t.Helper()
		msg := new(dns.Msg).SetQuestion(name, dns.TypeA)
		a, _, err := new(dns.Client).Exchange(msg, cfg.ListenAddr())
		if err != nil || len(a.Answer) != 1 || a.Answer[0].(*dns.A).A.String() != ip {
			t.Fatal(a, err)
		}
	}
	query := func(ip string) { t.Helper(); resolve("DEMO.test.", ip) }
	query("127.0.0.2")
	call("POST", "/forwarders", `{"addr":"::1","network":"udp","port":53}`, 201)
	peers, err := db.ListDnsForwarders()
	if err != nil || len(peers) != 1 || peers[len(peers)-1].DialAddr() != "[::1]:53" {
		t.Fatal(peers, err)
	}
	call("DELETE", fmt.Sprintf("/forwarders/%d", peers[len(peers)-1].ID), "", 200)
	call("POST", "/blocklist", `{"domain":"*.BLocked.Test."}`, 201)
	blocked := func() { t.Helper(); resolve("a.blocked.test.", "0.0.0.0") }
	blocked()
	old := s.getEngine()
	for _, table := range []string{"blocklist_entries", "dns_records", "dns_forwarders"} {
		check("ALTER TABLE " + table + " RENAME TO unavailable")
		call("POST", "/restart", "", 500)
		check("ALTER TABLE unavailable RENAME TO " + table)
		if s.getEngine() != old {
			t.Fatalf("resolver replaced after %s read failure", table)
		}
		query("127.0.0.2")
		blocked()
	}
	if _, err := db.CreateDnsRecord("DEMO.TeSt.", "127.0.0.3"); err != nil {
		t.Fatal(err)
	}
	call("POST", "/restart", "", 200)
	query("127.0.0.3")
	blocked()
	call("DELETE", "/records/2", "", 200)
	query("127.0.0.2")
	call("POST", "/config", fmt.Sprintf(`{"port":%d}`, occupied.LocalAddr().(*net.UDPAddr).Port), 200)
	call("POST", "/restart", "", 500)
	query("127.0.0.2")
	blocked()
	pending := call("GET", "/config", "", 200)
	if !pending.NeedsRestart || !pending.Running || pending.Active.Port != port || pending.Port == port {
		t.Fatal("incorrect rollback status")
	}
	check("CREATE TRIGGER fail_stop BEFORE UPDATE ON dns_configs BEGIN SELECT RAISE(FAIL,'read only'); END")
	call("POST", "/stop", "", 500)
	query("127.0.0.2")
	blocked()
	check("DROP TRIGGER fail_stop")
	call("DELETE", "/blocklist", "", 200)
	msg, _, err := new(dns.Client).Exchange(new(dns.Msg).SetQuestion("a.blocked.test.", dns.TypeA), cfg.ListenAddr())
	if err != nil || msg.Rcode != dns.RcodeServerFailure {
		t.Fatal("empty forwarder list after rollback", msg, err)
	}
	db.LogAudit("fixture", "test", "after rollback", "127.0.0.1")
	if page, err := db.ListAuditLogs(1, ""); err != nil || len(page.Entries) != 1 {
		t.Fatal(page, err)
	}
	call("POST", "/stop", "", 200)
}
