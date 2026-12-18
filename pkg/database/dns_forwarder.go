package database

import (
	"net"
	"strconv"
)

type DnsForwarder struct {
	ID      uint   `gorm:"primaryKey" json:"id"`
	Addr    string `gorm:"not null" json:"addr"`
	Port    int    `gorm:"not null" json:"port"`
	Network string `gorm:"not null" json:"network"`
}

func (f *DnsForwarder) DialAddr() string {
	return net.JoinHostPort(f.Addr, strconv.Itoa(f.Port))
}

func (d *Database) ListDnsForwarders() ([]DnsForwarder, error) {
	var forwarders []DnsForwarder
	result := d.db.Order("id").Find(&forwarders)
	return forwarders, result.Error
}

func (d *Database) CreateDnsForwarder(addr string, port int, network string) (*DnsForwarder, error) {
	f := DnsForwarder{Addr: addr, Port: port, Network: network}
	result := d.db.Create(&f)
	if result.Error != nil {
		return nil, result.Error
	}
	return &f, nil
}

func (d *Database) GetDnsForwarder(id uint) (*DnsForwarder, error) {
	var f DnsForwarder
	result := d.db.First(&f, id)
	if result.Error != nil {
		return nil, result.Error
	}
	return &f, nil
}

func (d *Database) DeleteDnsForwarder(id uint) error {
	return d.db.Delete(&DnsForwarder{}, id).Error
}

func (d *Database) seedDefaultDnsForwarders() error {
	var count int64
	if err := d.db.Model(&DnsForwarder{}).Count(&count).Error; err != nil {
		return err
	}
	if count > 0 {
		return nil
	}

	defaults := []DnsForwarder{
		{Addr: "8.8.8.8", Port: 53, Network: "udp"},
		{Addr: "8.8.4.4", Port: 53, Network: "udp"},
	}

	return d.db.Create(&defaults).Error
}
