package database

import (
	"bytes"
	"errors"
	"log"
	"strings"
	"testing"
	"time"
)

func TestAuditPagination(t *testing.T) {
	db := dataStore(t)
	now := time.Now()
	rows := make([]AuditLog, 333)
	for i := range rows {
		rows[i].Timestamp = now
	}
	if err := db.db.CreateInBatches(rows, 50).Error; err != nil {
		t.Fatal(err)
	}
	var cursor string
	left := len(rows)
	for {
		page, err := db.ListAuditLogs(17, cursor)
		if err != nil || len(page.Entries) > 17 {
			t.Fatal(err)
		}
		for _, item := range page.Entries {
			if int(item.ID) != left {
				t.Fatalf("expected %d, got %d", left, item.ID)
			}
			left--
		}
		if page.Next == "" {
			break
		}
		cursor = page.Next
		db.LogAudit("test", "new", "", "")
	}
	if left != 0 {
		t.Fatal(left)
	}
	if _, err := db.ListAuditLogs(10, "broken"); !errors.Is(err, ErrAuditCursor) {
		t.Fatal(err)
	}
	var steps []struct{ Detail string }
	if err := db.db.Raw("EXPLAIN QUERY PLAN SELECT * FROM audit_logs WHERE (timestamp,id)<(?,?) ORDER BY timestamp DESC,id DESC LIMIT 18", now, 50).Scan(&steps).Error; err != nil {
		t.Fatal(err)
	}
	if len(steps) != 1 || !strings.Contains(steps[0].Detail, "idx_audit_page") {
		t.Fatalf("%v", steps)
	}
}

func TestAuditRetention(t *testing.T) {
	db := dataStore(t)
	insertOld := func() {
		if err := db.db.Create(&AuditLog{Timestamp: time.Now().Add(-2 * auditRetention)}).Error; err != nil {
			t.Fatal(err)
		}
	}
	insertOld()
	db.LogAudit("test", "1", "", "")
	insertOld()
	db.LogAudit("test", "2", "", "")
	page, err := db.ListAuditLogs(10, "")
	if err != nil || len(page.Entries) != 3 {
		t.Fatal(page, err)
	}
	var out bytes.Buffer
	old := log.Writer()
	log.SetOutput(&out)
	defer log.SetOutput(old)
	if err := db.db.Exec("CREATE TRIGGER reject BEFORE DELETE ON audit_logs BEGIN SELECT RAISE(ABORT,'rejected'); END").Error; err != nil {
		t.Fatal(err)
	}
	db.nextAuditCleanup.Store(0)
	db.LogAudit("test", "3", "", "")
	if !strings.Contains(out.String(), "retention failed") {
		t.Fatal(out.String())
	}
	if err := db.db.Migrator().DropTable(&AuditLog{}); err != nil {
		t.Fatal(err)
	}
	db.LogAudit("test", "4", "", "")
	if !strings.Contains(out.String(), "write failed") {
		t.Fatal(out.String())
	}
	if _, err := db.ListAuditLogs(10, ""); err == nil {
		t.Fatal("expected failure")
	}
}
