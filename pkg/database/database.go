package database

import (
	"sync/atomic"

	"github.com/glebarez/sqlite"
	"gorm.io/gorm"
)

type Database struct {
	db               *gorm.DB
	nextAuditCleanup atomic.Int64
}

func (d *Database) Conn() *gorm.DB {
	return d.db
}

func Open(path string) (*Database, error) {
	db, err := gorm.Open(sqlite.Open(path), &gorm.Config{})
	if err != nil {
		return nil, err
	}

	pool, err := db.DB()
	if err != nil {
		return nil, err
	}
	pool.SetMaxOpenConns(1)
	initialized := false
	defer func() {
		if !initialized {
			pool.Close()
		}
	}()
	d := &Database{db: db}

	err = db.AutoMigrate(
		&User{},
		&AuditLog{},
		&DnsConfig{},
		&DnsForwarder{},
		&DnsRecord{},
		&BlocklistEntry{},
	)
	if err != nil {
		return nil, err
	}

	if err := normalizeBlocklist(db); err != nil {
		return nil, err
	}
	if err := d.seedDefaultAdmin(); err != nil {
		return nil, err
	}

	if err := d.Transaction((*Database).seedDefaultDnsConfig); err != nil {
		return nil, err
	}
	initialized = true
	return d, nil
}

func (d *Database) Transaction(fn func(*Database) error) error {
	return d.db.Transaction(func(tx *gorm.DB) error { return fn(&Database{db: tx}) })
}
