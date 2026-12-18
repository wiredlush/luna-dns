package web

import (
	"errors"
	"gorm.io/gorm"
	"log"
	"strconv"
	"strings"

	"github.com/gofiber/fiber/v2"
	"github.com/wiredlush/luna-dns/pkg/database"
	"github.com/wiredlush/luna-dns/pkg/engine"
	"github.com/wiredlush/luna-dns/pkg/entry"
)

const maxUploadSize = 15 << 20

func (s *Server) listBlocklist(c *fiber.Ctx) error {
	limit := 20
	if l, err := strconv.Atoi(c.Query("limit")); err == nil && l > 0 && l <= 100 {
		limit = l
	}

	offset := 0
	if o, err := strconv.Atoi(c.Query("offset")); err == nil && o >= 0 {
		offset = o
	}

	search := strings.TrimSpace(c.Query("search"))
	entries, total, err := s.db.SearchBlocklistEntries(search, limit, offset)
	if err != nil {
		return c.Status(fiber.StatusInternalServerError).JSON(fiber.Map{"error": "Failed to list blocklist entries"})
	}

	return c.JSON(fiber.Map{"entries": entries, "total": total})
}

func (s *Server) createBlocklistEntry(c *fiber.Ctx) error {
	s.changes.Lock()
	defer s.changes.Unlock()
	var req struct {
		Domain string `json:"domain"`
	}
	if err := c.BodyParser(&req); err != nil {
		return c.Status(fiber.StatusBadRequest).JSON(fiber.Map{"error": "Invalid request"})
	}

	req.Domain = strings.TrimSpace(strings.ToLower(req.Domain))
	if req.Domain == "" {
		return c.Status(fiber.StatusBadRequest).JSON(fiber.Map{"error": "Domain is required"})
	}

	if _, err := entry.NewEntry(req.Domain, ""); err != nil {
		return c.Status(400).JSON(fiber.Map{"error": "Invalid domain format"})
	}
	entry, err := s.db.CreateBlocklistEntry(req.Domain)
	if err != nil {
		if strings.Contains(err.Error(), "UNIQUE") {
			return c.Status(fiber.StatusConflict).JSON(fiber.Map{"error": "Domain already exists"})
		}
		return c.Status(500).JSON(fiber.Map{"error": "Failed to save entry"})
	}

	if eng := s.getEngine(); eng != nil && eng.Running() {
		eng.AddBlocklistEntry(req.Domain)
	}

	return c.Status(fiber.StatusCreated).JSON(entry)
}

func (s *Server) deleteBlocklistEntry(c *fiber.Ctx) error {
	s.changes.Lock()
	defer s.changes.Unlock()
	id, err := strconv.ParseUint(c.Params("id"), 10, 64)
	if err != nil {
		return c.Status(fiber.StatusBadRequest).JSON(fiber.Map{"error": "Invalid id"})
	}

	entry, err := s.db.GetBlocklistEntry(uint(id))
	if err != nil {
		if !errors.Is(err, gorm.ErrRecordNotFound) {
			return c.Status(500).JSON(fiber.Map{"error": "Failed to read entry"})
		}
		return c.Status(fiber.StatusNotFound).JSON(fiber.Map{"error": "Entry not found"})
	}

	if err := s.db.DeleteBlocklistEntry(uint(id)); err != nil {
		return c.Status(fiber.StatusInternalServerError).JSON(fiber.Map{"error": "Failed to delete entry"})
	}

	if eng := s.getEngine(); eng != nil && eng.Running() {
		eng.RemoveBlocklistEntry(entry.Domain)
	}

	return c.JSON(fiber.Map{"ok": true})
}

func (s *Server) clearBlocklist(c *fiber.Ctx) error {
	s.changes.Lock()
	defer s.changes.Unlock()
	if err := s.db.DeleteAllBlocklistEntries(); err != nil {
		return c.Status(fiber.StatusInternalServerError).JSON(fiber.Map{"error": "Failed to clear blocklist"})
	}

	if eng := s.getEngine(); eng != nil {
		eng.SetBlocklist(nil)
	}

	return c.JSON(fiber.Map{"ok": true})
}

func (s *Server) uploadBlocklist(c *fiber.Ctx) error {
	file, err := c.FormFile("file")
	if err != nil {
		return c.Status(fiber.StatusBadRequest).JSON(fiber.Map{"error": "File is required"})
	}

	if file.Size > maxUploadSize {
		return c.Status(fiber.StatusBadRequest).JSON(fiber.Map{"error": "File too large (max 15MB)"})
	}

	f, err := file.Open()
	if err != nil {
		return c.Status(fiber.StatusInternalServerError).JSON(fiber.Map{"error": "Failed to read file"})
	}
	defer f.Close()

	s.changes.Lock()
	defer s.changes.Unlock()
	var builder *engine.BlocklistBuilder
	var stage func([]string) error
	if eng := s.getEngine(); eng != nil && eng.Running() {
		builder = eng.NewBlocklistBuilder()
		stage = func(domains []string) error { builder.Add(domains); return nil }
	}
	counts, err := s.db.ImportBlocklist(f, stage)
	if errors.Is(err, database.ErrEmptyBlocklist) {
		return c.Status(400).JSON(fiber.Map{"error": "No valid entries found in file", "skipped": counts.Skipped})
	}
	if err != nil {
		log.Printf("Blocklist import failed: %v", err)
		return c.Status(500).JSON(fiber.Map{"error": "Failed to import entries"})
	}
	if builder != nil && counts.Imported > 0 {
		builder.Apply()
	}
	return c.JSON(counts)
}

func (s *Server) loadBlocklistIntoEngine(eng *engine.Engine) error {
	builder := eng.NewBlocklistBuilder()
	if err := s.db.IterateBlocklistDomains(1000, func(domains []string) error { builder.Add(domains); return nil }); err != nil {
		return err
	}
	builder.Apply()
	return nil
}
