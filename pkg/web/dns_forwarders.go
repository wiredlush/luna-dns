package web

import (
	"net"
	"strconv"

	"github.com/gofiber/fiber/v2"
	"github.com/wiredlush/luna-dns/pkg/config"
	"github.com/wiredlush/luna-dns/pkg/database"
	"github.com/wiredlush/luna-dns/pkg/engine"
)

type forwarderRequest struct {
	Addr    string `json:"addr"`
	Port    int    `json:"port"`
	Network string `json:"network"`
}

func (s *Server) listForwarders(c *fiber.Ctx) error {
	forwarders, err := s.db.ListDnsForwarders()
	if err != nil {
		return c.Status(fiber.StatusInternalServerError).JSON(fiber.Map{"error": "Failed to list forwarders"})
	}

	return c.JSON(forwarders)
}

func (s *Server) createForwarder(c *fiber.Ctx) error {
	var req forwarderRequest
	if err := c.BodyParser(&req); err != nil {
		return c.Status(fiber.StatusBadRequest).JSON(fiber.Map{"error": "Invalid request"})
	}

	if err := config.ValidateEndpoint(net.JoinHostPort(req.Addr, strconv.Itoa(req.Port)), req.Network, false); err != nil {
		return c.Status(400).JSON(fiber.Map{"error": err.Error()})
	}
	var row *database.DnsForwarder
	err := changeDNS(s, func(tx *database.Database) error {
		var err error
		row, err = tx.CreateDnsForwarder(req.Addr, req.Port, req.Network)
		return err
	}, loadForwarders, (*engine.Engine).SetForwarders)
	if err != nil {
		return dnsError(c, err)
	}
	return c.Status(201).JSON(row)
}

func (s *Server) deleteForwarder(c *fiber.Ctx) error {
	id, err := strconv.ParseUint(c.Params("id"), 10, 64)
	if err != nil {
		return c.Status(fiber.StatusBadRequest).JSON(fiber.Map{"error": "Invalid id"})

	}
	err = changeDNS(s, func(tx *database.Database) error {
		if _, err := tx.GetDnsForwarder(uint(id)); err != nil {
			return err
		}
		return tx.DeleteDnsForwarder(uint(id))
	}, loadForwarders, (*engine.Engine).SetForwarders)
	if err != nil {
		return dnsError(c, err)
	}
	return c.JSON(fiber.Map{"ok": true})
}
