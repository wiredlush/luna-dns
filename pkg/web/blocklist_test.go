package web

import (
	"bytes"
	"errors"
	"fmt"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/gofiber/fiber/v2"
	"github.com/wiredlush/luna-dns/pkg/config"
	"github.com/wiredlush/luna-dns/pkg/database"
	"github.com/wiredlush/luna-dns/pkg/dns"
	"github.com/wiredlush/luna-dns/pkg/engine"
	"gorm.io/gorm"
)

func blockServer(t *testing.T) *Server {
	t.Helper()
	db, err := database.Open(filepath.Join(t.TempDir(), "blocklist.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	pool, err := db.Conn().DB()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { pool.Close() })
	eng, err := engine.NewEngine(&config.Config{Addr: "127.0.0.1:0", Network: "udp"})
	if err != nil {
		t.Fatal(err)
	}
	if err := eng.StartBackground(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { eng.Stop() })
	return &Server{db: db, engine: eng}
}

func checkBlocked(t *testing.T, s *Server, name string, blocked bool) {
	t.Helper()
	addr, network := s.engine.ListenAddress()
	reply, _, err := (&dns.Client{Net: network}).Exchange(new(dns.Msg).SetQuestion(dns.Fqdn(name), dns.TypeA), addr)
	if err != nil {
		t.Fatal(err)
	}
	if blocked && (len(reply.Answer) != 1 || reply.Rcode != dns.RcodeSuccess) || !blocked && reply.Rcode != dns.RcodeServerFailure {
		t.Fatalf("%s blocked=%t: %v", name, blocked, reply)
	}
}

func TestBlocklistPublication(t *testing.T) {
	s := blockServer(t)
	var data strings.Builder
	for i := range 100000 {
		fmt.Fprintf(&data, "entry%d.test\n", i)
	}
	if _, err := s.db.ImportBlocklist(strings.NewReader(data.String()), nil); err != nil {
		t.Fatal(err)
	}
	s.engine.SetBlocklist([]string{"previous.test"})
	queries := 0
	fail := errors.New("read error")
	if err := s.db.Conn().Callback().Query().Before("gorm:query").Register("fail_second_page", func(tx *gorm.DB) {
		queries++
		if queries == 2 {
			tx.AddError(fail)
		}
	}); err != nil {
		t.Fatal(err)
	}
	if err := s.loadBlocklistIntoEngine(s.engine); !errors.Is(err, fail) {
		t.Fatal(err)
	}
	checkBlocked(t, s, "previous.test", true)
	checkBlocked(t, s, "entry0.test", false)
	if err := s.loadBlocklistIntoEngine(s.engine); err != nil {
		t.Fatal(err)
	}
	checkBlocked(t, s, "previous.test", false)
	checkBlocked(t, s, "Entry0.test", true)
	checkBlocked(t, s, "entry99999.test", true)
}

func TestConcurrentBlocklistChanges(t *testing.T) {
	s := blockServer(t)
	app := fiber.New()
	app.Post("/add", s.createBlocklistEntry)
	app.Post("/upload", s.uploadBlocklist)
	app.Delete("/clear", s.clearBlocklist)
	app.Delete("/:id", s.deleteBlocklistEntry)
	row, err := s.db.CreateBlocklistEntry("original.test")
	if err != nil {
		t.Fatal(err)
	}
	if err := s.loadBlocklistIntoEngine(s.engine); err != nil {
		t.Fatal(err)
	}
	var buf bytes.Buffer
	writer := multipart.NewWriter(&buf)
	part, err := writer.CreateFormFile("file", "test.txt")
	if err != nil {
		t.Fatal(err)
	}
	fmt.Fprintln(part, "||upload.test^")
	if err := writer.Close(); err != nil {
		t.Fatal(err)
	}
	upload := httptest.NewRequest("POST", "/upload", &buf)
	upload.Header.Set("Content-Type", writer.FormDataContentType())
	add := httptest.NewRequest("POST", "/add", strings.NewReader(`{"domain":"ADD.test."}`))
	add.Header.Set("Content-Type", "application/json")
	remove := httptest.NewRequest("DELETE", fmt.Sprintf("/%d", row.ID), nil)
	var wg sync.WaitGroup
	for _, req := range []*http.Request{upload, add, remove, httptest.NewRequest("DELETE", "/clear", nil)} {
		wg.Go(func() {
			resp, err := app.Test(req, -1)
			if err != nil {
				t.Error(err)
				return
			}
			defer resp.Body.Close()
			if resp.StatusCode >= 300 && !(req == remove && resp.StatusCode == 404) {
				t.Errorf("%s: %v", req.URL, resp.Status)
			}
		})
	}
	wg.Wait()
	for _, domain := range []string{"original.test", "add.test", "upload.test"} {
		_, n, err := s.db.SearchBlocklistEntries(domain, 10, 0)
		if err != nil {
			t.Fatal(err)
		}
		checkBlocked(t, s, domain, n == 1)
	}
}
