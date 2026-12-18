package web

import (
	"errors"
	"github.com/gofiber/fiber/v2"
	"github.com/wiredlush/luna-dns/pkg/database"
)

func (s *Server) listAuditLogs(c *fiber.Ctx) error {
	logs, err := s.db.ListAuditLogs(c.QueryInt("limit", 20), c.Query("cursor"))
	if errors.Is(err, database.ErrAuditCursor) {
		return c.Status(400).JSON(fiber.Map{"error": "Invalid audit cursor"})
	}
	if err != nil {
		return c.Status(fiber.StatusInternalServerError).JSON(fiber.Map{"error": "Failed to fetch audit logs"})
	}

	return c.JSON(logs)
}
