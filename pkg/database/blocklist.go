package database

import (
	"bufio"
	"errors"
	"io"

	"github.com/wiredlush/luna-dns/pkg/blocklist"
	"github.com/wiredlush/luna-dns/pkg/entry"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

type BlocklistEntry struct {
	ID     uint   `gorm:"primaryKey" json:"id"`
	Domain string `gorm:"uniqueIndex;not null" json:"domain"`
}

func (d *Database) SearchBlocklistEntries(search string, limit, offset int) ([]BlocklistEntry, int64, error) {
	var entries []BlocklistEntry
	var count int64

	q := d.db.Model(&BlocklistEntry{})
	if search != "" {
		q = q.Where("domain LIKE ?", "%"+search+"%")
	}

	if err := q.Count(&count).Error; err != nil {
		return nil, 0, err
	}

	if err := q.Order("domain asc").Limit(limit).Offset(offset).Find(&entries).Error; err != nil {
		return nil, 0, err
	}

	return entries, count, nil
}

func (d *Database) IterateBlocklistDomains(batchSize int, fn func(domains []string) error) error {
	if batchSize < 1 {
		return errors.New("invalid batch size")
	}
	return d.db.Transaction(func(tx *gorm.DB) error {
		var last uint
		for {
			var rows []BlocklistEntry
			if err := tx.Where("id > ?", last).Order("id ASC").Limit(batchSize).Find(&rows).Error; err != nil {
				return err
			}
			if len(rows) == 0 {
				return nil
			}
			domains := make([]string, len(rows))
			for i, r := range rows {
				domains[i] = r.Domain
			}
			if err := fn(domains); err != nil {
				return err
			}
			last = rows[len(rows)-1].ID
		}
	})
}

func normalizeBlocklist(db *gorm.DB) error {
	return db.Transaction(func(tx *gorm.DB) error {
		var last uint
		for {
			var rows []BlocklistEntry
			if err := tx.Where("id > ? AND (domain != lower(domain) OR domain LIKE '%.')", last).Order("id").Limit(500).Find(&rows).Error; err != nil {
				return err
			}
			if len(rows) == 0 {
				return nil
			}
			for _, r := range rows {
				last = r.ID
				name, err := entry.NewEntry(r.Domain, "")
				if err != nil {
					continue
				}
				result := tx.Exec("UPDATE OR IGNORE blocklist_entries SET domain=? WHERE id=?", name.Host, r.ID)
				if result.Error != nil {
					return result.Error
				}
				if result.RowsAffected == 0 {
					if err := tx.Delete(&r).Error; err != nil {
						return err
					}
				}
			}
		}
	})
}

func (d *Database) CreateBlocklistEntry(domain string) (*BlocklistEntry, error) {
	if _, err := entry.NewEntry(domain, "0.0.0.0"); err != nil {
		return nil, err
	}

	e := BlocklistEntry{Domain: entry.Normalize(domain)}
	if err := d.db.Create(&e).Error; err != nil {
		return nil, err
	}

	return &e, nil
}

func (d *Database) DeleteBlocklistEntry(id uint) error {
	return d.db.Delete(&BlocklistEntry{}, id).Error
}

func (d *Database) DeleteAllBlocklistEntries() error {
	return d.db.Session(&gorm.Session{AllowGlobalUpdate: true}).Delete(&BlocklistEntry{}).Error
}

func (d *Database) GetBlocklistEntry(id uint) (*BlocklistEntry, error) {
	var e BlocklistEntry
	if err := d.db.First(&e, id).Error; err != nil {
		return nil, err
	}
	return &e, nil
}

type ImportCounts struct {
	Imported   int `json:"imported"`
	Duplicates int `json:"duplicates"`
	Skipped    int `json:"skipped"`
}

var ErrEmptyBlocklist = errors.New("no valid domains")

func (d *Database) ImportBlocklist(r io.Reader, stage func([]string) error) (ImportCounts, error) {
	var counts ImportCounts
	err := d.Transaction(func(tx *Database) error {
		const batchSize = 500
		batch := make([]BlocklistEntry, 0, batchSize)
		flush := func() error {
			if len(batch) == 0 {
				return nil
			}
			result := tx.db.Clauses(clause.OnConflict{Columns: []clause.Column{{Name: "domain"}}, DoNothing: true}).Create(&batch)
			if result.Error != nil {
				return result.Error
			}
			counts.Imported += int(result.RowsAffected)
			counts.Duplicates += len(batch) - int(result.RowsAffected)
			batch = batch[:0]
			return nil
		}
		scanner := bufio.NewScanner(r)
		for scanner.Scan() {
			domain := blocklist.ParseLine(scanner.Text())
			name, err := entry.NewEntry(domain, "")
			if err != nil {
				counts.Skipped++
				continue
			}
			batch = append(batch, BlocklistEntry{Domain: name.Host})
			if len(batch) == batchSize {
				if err := flush(); err != nil {
					return err
				}
			}
		}
		if err := scanner.Err(); err != nil {
			return err
		}
		if err := flush(); err != nil {
			return err
		}
		if counts.Imported+counts.Duplicates == 0 {
			return ErrEmptyBlocklist
		}
		if stage != nil && counts.Imported > 0 {
			return tx.IterateBlocklistDomains(1000, stage)
		}
		return nil
	})
	if err != nil {
		return ImportCounts{Skipped: counts.Skipped}, err
	}
	return counts, nil
}
