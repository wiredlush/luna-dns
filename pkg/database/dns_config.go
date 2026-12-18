package database

import (
	"net"
	"strconv"

	"github.com/wiredlush/luna-dns/pkg/config"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

type DnsConfig struct {
	config.Options
	ID        uint   `gorm:"primaryKey" json:"id"`
	Addr      string `gorm:"not null" json:"addr"`
	Port      int    `gorm:"not null;default:5355" json:"port"`
	Network   string `gorm:"not null" json:"network"`
	CacheTTL  int64  `gorm:"not null;default:14400" json:"cache_ttl"`
	AutoStart bool   `gorm:"not null;default:false" json:"auto_start"`
}

func (c *DnsConfig) ListenAddr() string {
	return net.JoinHostPort(c.Addr, strconv.Itoa(c.Port))
}

func (d *Database) GetDnsConfig() (*DnsConfig, error) {
	var cfg DnsConfig
	result := d.db.Session(&gorm.Session{Logger: d.db.Logger.LogMode(logger.Silent)}).First(&cfg, 1)
	if result.Error != nil {
		return nil, result.Error
	}

	cfg.Options.Defaults()
	return &cfg, nil
}

func (d *Database) seedDefaultDnsConfig() error {
	var count int64
	if err := d.db.Model(&DnsConfig{}).Count(&count).Error; err != nil {
		return err
	}
	if count > 0 {
		return nil
	}

	cfg := DnsConfig{
		ID:       1,
		Addr:     "0.0.0.0",
		Port:     53,
		Network:  "udp",
		CacheTTL: 14400,
	}
	cfg.Options.Defaults()
	if err := d.db.Create(&cfg).Error; err != nil {
		return err
	}
	return d.seedDefaultDnsForwarders()
}

func (d *Database) SetDnsAutoStart(autoStart bool) error {
	return configUpdated(d.db.Model(&DnsConfig{}).Where("id = 1").Update("auto_start", autoStart))
}

func configUpdated(result *gorm.DB) error {
	if result.Error != nil {
		return result.Error
	}
	if result.RowsAffected != 1 {
		return gorm.ErrRecordNotFound
	}
	return nil
}

func (d *Database) SaveDnsConfig(cfg *DnsConfig) error {
	return configUpdated(d.db.Model(&DnsConfig{}).Where("id = 1").Select("*").Omit("id", "auto_start").Updates(cfg))
}
