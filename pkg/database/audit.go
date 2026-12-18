package database

import (
	"encoding/base64"
	"encoding/json"
	"errors"
	"log"
	"time"
)

type AuditLog struct {
	ID        uint      `gorm:"primaryKey;index:idx_audit_page,priority:2" json:"id"`
	Timestamp time.Time `gorm:"autoCreateTime;index:idx_audit_page,priority:1" json:"timestamp"`
	Username  string    `gorm:"not null" json:"username"`
	Action    string    `gorm:"not null" json:"action"`
	Detail    string    `json:"detail"`
	IP        string    `json:"ip"`
}

const auditRetention = 30 * 24 * time.Hour

func (d *Database) LogAudit(username, action, detail, ip string) {
	if err := d.db.Create(&AuditLog{
		Username: username,
		Action:   action,
		Detail:   detail,
		IP:       ip,
	}).Error; err != nil {
		log.Printf("Audit write failed: %v", err)
		return
	}
	now := time.Now()
	next := d.nextAuditCleanup.Load()
	if now.Unix() < next || !d.nextAuditCleanup.CompareAndSwap(next, now.Add(time.Hour).Unix()) {
		return
	}
	if err := d.db.Where("timestamp < ?", now.Add(-auditRetention)).Delete(&AuditLog{}).Error; err != nil {
		log.Printf("Audit retention failed: %v", err)
	}
}

type AuditPage struct {
	Entries []AuditLog `json:"entries"`
	Next    string     `json:"next_cursor"`
}

type auditCursor struct {
	Timestamp time.Time
	ID        uint
}

var ErrAuditCursor = errors.New("invalid audit cursor")

func (d *Database) ListAuditLogs(limit int, cursor string) (AuditPage, error) {
	if limit < 1 || limit > 100 {
		limit = 20
	}
	var page AuditPage
	q := d.db.Order("timestamp DESC, id DESC").Limit(limit + 1)
	if cursor != "" {
		var after auditCursor
		raw, err := base64.RawURLEncoding.DecodeString(cursor)
		if err != nil || json.Unmarshal(raw, &after) != nil || after.Timestamp.IsZero() || after.ID == 0 {
			return page, ErrAuditCursor
		}
		q = q.Where("(timestamp,id) < (?,?)", after.Timestamp, after.ID)
	}
	if err := q.Find(&page.Entries).Error; err != nil {
		return page, err
	}
	if len(page.Entries) > limit {
		page.Entries = page.Entries[:limit]
		last := page.Entries[limit-1]
		raw, err := json.Marshal(auditCursor{last.Timestamp, last.ID})
		if err != nil {
			return page, err
		}
		page.Next = base64.RawURLEncoding.EncodeToString(raw)
	}
	return page, nil
}
