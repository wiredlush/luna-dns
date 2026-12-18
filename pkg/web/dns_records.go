package web

import (
	"errors"
	"strconv"

	"github.com/gofiber/fiber/v2"
	"github.com/wiredlush/luna-dns/pkg/config"
	"github.com/wiredlush/luna-dns/pkg/database"
	"github.com/wiredlush/luna-dns/pkg/engine"
	"github.com/wiredlush/luna-dns/pkg/entry"
)

type recordRequest struct {
	Host string `json:"host"`
	IP   string `json:"ip"`
}

func (s *Server) listRecords(c *fiber.Ctx) error {
	records, err := s.db.ListDnsRecords()
	if err != nil {
		return c.Status(fiber.StatusInternalServerError).JSON(fiber.Map{"error": "Failed to list records"})
	}

	return c.JSON(records)
}

func (s *Server) createRecord(c *fiber.Ctx) error {
	var req recordRequest
	if err := c.BodyParser(&req); err != nil {
		return c.Status(fiber.StatusBadRequest).JSON(fiber.Map{"error": "Invalid request"})
	}

	if err := config.ValidateHost(req.Host, req.IP); err != nil {
		return c.Status(400).JSON(fiber.Map{"error": err.Error()})
	}
	req.Host = entry.Normalize(req.Host)
	var row *database.DnsRecord
	err := changeDNS(s, func(tx *database.Database) error {
		var count int64
		if err := tx.Conn().Model(&database.DnsRecord{}).Where("lower(rtrim(host, '.')) = ?", req.Host).Count(&count).Error; err != nil {
			return err
		}
		if count > 0 {
			return errDuplicateHost
		}
		var err error
		row, err = tx.CreateDnsRecord(req.Host, req.IP)
		return err
	}, loadRecords, (*engine.Engine).SetHosts)
	if err != nil {
		return dnsError(c, err)
	}
	return c.Status(201).JSON(row)
}

func (s *Server) deleteRecord(c *fiber.Ctx) error {
	id, err := strconv.ParseUint(c.Params("id"), 10, 64)
	if err != nil {
		return c.Status(fiber.StatusBadRequest).JSON(fiber.Map{"error": "Invalid id"})

	}
	err = changeDNS(s, func(tx *database.Database) error {
		if _, err := tx.GetDnsRecord(uint(id)); err != nil {
			return err
		}
		return tx.DeleteDnsRecord(uint(id))
	}, loadRecords, (*engine.Engine).SetHosts)
	if err != nil {
		return dnsError(c, err)
	}
	return c.JSON(fiber.Map{"ok": true})
}

var errDuplicateHost = errors.New("A record already exists for this hostname")
