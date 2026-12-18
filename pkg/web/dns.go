package web

import (
	"errors"
	"fmt"
	"log"

	"github.com/gofiber/fiber/v2"
	"github.com/wiredlush/luna-dns/pkg/config"
	"github.com/wiredlush/luna-dns/pkg/database"
	"github.com/wiredlush/luna-dns/pkg/engine"
	"gorm.io/gorm"
)

type dnsConfigResponse struct {
	*database.DnsConfig
	Active       *database.DnsConfig `json:"active"`
	Running      bool                `json:"running"`
	NeedsRestart bool                `json:"needs_restart"`
}

func (s *Server) getDnsConfig(c *fiber.Ctx) error {
	s.changes.Lock()
	defer s.changes.Unlock()
	cfg, err := s.db.GetDnsConfig()
	if err != nil {
		return dnsError(c, err)
	}
	return s.sendConfig(c, cfg)
}

func (s *Server) sendConfig(c *fiber.Ctx, cfg *database.DnsConfig) error {
	res := dnsConfigResponse{DnsConfig: cfg}
	if e := s.getEngine(); e != nil && e.Running() {
		res.Running = true
		res.Active = s.active
		res.NeedsRestart = s.active == nil || *cfg != *s.active
	}
	return c.JSON(res)
}

func (s *Server) saveDnsConfig(c *fiber.Ctx) error {
	s.changes.Lock()
	defer s.changes.Unlock()
	current, err := s.db.GetDnsConfig()
	if err != nil {
		return dnsError(c, err)
	}
	cfg := *current
	if err := c.BodyParser(&cfg); err != nil {
		return c.Status(400).JSON(fiber.Map{"error": "Invalid request"})
	}
	cfg.ID, cfg.AutoStart = current.ID, current.AutoStart
	if err := validateListener(&cfg); err != nil {
		return c.Status(400).JSON(fiber.Map{"error": err.Error()})
	}
	if err := s.db.SaveDnsConfig(&cfg); err != nil {
		return dnsError(c, err)
	}
	return s.sendConfig(c, &cfg)
}

func validateListener(cfg *database.DnsConfig) error {
	if cfg.Addr == "" {
		return fmt.Errorf("Listener address is required")
	}
	if cfg.CacheTTL < 1 || cfg.CacheTTL > 4294967295 {
		return fmt.Errorf("Cache TTL must be between 1 and 4294967295 seconds")
	}
	if err := cfg.Options.Validate(); err != nil {
		return err
	}
	return config.ValidateEndpoint(cfg.ListenAddr(), cfg.Network, true)
}

func dnsError(c *fiber.Ctx, err error) error {
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return c.Status(404).JSON(fiber.Map{"error": "DNS entry not found"})
	}
	if errors.Is(err, errDuplicateHost) {
		return c.Status(409).JSON(fiber.Map{"error": err.Error()})
	}
	log.Printf("DNS configuration error: %v", err)
	return c.Status(500).JSON(fiber.Map{"error": "DNS configuration operation failed"})
}

func (s *Server) startDns(c *fiber.Ctx) error   { return s.changeState(c, "start") }
func (s *Server) restartDns(c *fiber.Ctx) error { return s.changeState(c, "restart") }
func (s *Server) stopDns(c *fiber.Ctx) error    { return s.changeState(c, "stop") }

func (s *Server) changeState(c *fiber.Ctx, action string) error {
	s.changes.Lock()
	defer s.changes.Unlock()
	old := s.getEngine()
	running := old != nil && old.Running()
	var err error
	if action == "stop" {
		if !running {
			return c.Status(409).JSON(fiber.Map{"error": "DNS server is not running"})
		}
		if err = old.Stop(); err == nil {
			if err = s.db.SetDnsAutoStart(false); err != nil {
				err = s.restore(old, err)
			} else {
				s.publish(nil, nil)
			}
		}
	} else {
		if action == "start" && running {
			return c.Status(409).JSON(fiber.Map{"error": "DNS server is already running"})
		}
		err = s.startEngine()
	}
	s.mu.Lock()
	s.lastDNSError = ""
	if err != nil {
		s.lastDNSError = err.Error()
	}
	s.mu.Unlock()
	if err != nil {
		return c.Status(500).JSON(fiber.Map{"error": err.Error()})
	}
	return c.JSON(fiber.Map{"ok": true, "running": action != "stop"})
}

func (s *Server) publish(e *engine.Engine, cfg *database.DnsConfig) {
	s.mu.Lock()
	s.engine, s.active = e, cfg
	s.mu.Unlock()
}

func (s *Server) restore(old *engine.Engine, cause error) error {
	if old == nil {
		return cause
	}
	if err := old.StartBackground(); err != nil {
		s.publish(nil, nil)
		return fmt.Errorf("%w (restoring previous resolver failed: %v)", cause, err)
	}
	return fmt.Errorf("%w (previous resolver restored)", cause)
}

func loadRecords(db *database.Database) ([]config.Host, error) {
	records, err := db.ListDnsRecords()
	if err != nil {
		return nil, err
	}
	hosts := make([]config.Host, len(records))
	for i, r := range records {
		if err := config.ValidateHost(r.Host, r.IP); err != nil {
			return nil, fmt.Errorf("record %d: %w", r.ID, err)
		}
		hosts[i] = config.Host{Host: r.Host, IP: r.IP}
	}
	return hosts, nil
}

func loadForwarders(db *database.Database) ([]config.DNS, error) {
	rows, err := db.ListDnsForwarders()
	if err != nil {
		return nil, err
	}
	peers := make([]config.DNS, len(rows))
	for i, r := range rows {
		if err := config.ValidateEndpoint(r.DialAddr(), r.Network, false); err != nil {
			return nil, fmt.Errorf("forwarder %d: %w", r.ID, err)
		}
		peers[i] = config.DNS{Addr: r.DialAddr(), Network: r.Network}
	}
	return peers, nil
}

func changeDNS[T any](s *Server, mutate func(*database.Database) error, load func(*database.Database) ([]T, error), apply func(*engine.Engine, []T)) error {
	s.changes.Lock()
	defer s.changes.Unlock()
	eng := s.getEngine()
	var snapshot []T
	err := s.db.Transaction(func(tx *database.Database) error {
		if err := mutate(tx); err != nil {
			return err
		}
		if eng == nil {
			return nil
		}
		var err error
		snapshot, err = load(tx)
		return err
	})
	if err == nil && eng != nil {
		apply(eng, snapshot)
	}
	return err
}

func (s *Server) startEngine() error {
	cfg, err := s.db.GetDnsConfig()
	if err != nil {
		return fmt.Errorf("read DNS configuration: %w", err)
	}
	if err := validateListener(cfg); err != nil {
		return err
	}
	peers, err := loadForwarders(s.db)
	if err != nil {
		return fmt.Errorf("load DNS forwarders: %w", err)
	}
	hosts, err := loadRecords(s.db)
	if err != nil {
		return fmt.Errorf("load DNS records: %w", err)
	}
	eng, err := engine.NewEngine(&config.Config{Options: cfg.Options, Addr: cfg.ListenAddr(), Network: cfg.Network, CacheTTL: cfg.CacheTTL, DNS: peers, Hosts: hosts})
	if err != nil {
		return err
	}
	eng.SetQueryObserver(s.traffic.record)
	if err := s.loadBlocklistIntoEngine(eng); err != nil {
		return fmt.Errorf("load blocklist: %w", err)
	}
	old := s.getEngine()
	if old != nil && old.Running() {
		if err := old.Stop(); err != nil {
			return fmt.Errorf("stop DNS: %w", err)
		}
	} else {
		old = nil
	}
	if err := eng.StartBackground(); err != nil {
		return s.restore(old, fmt.Errorf("start DNS: %w", err))
	}
	if !cfg.AutoStart {
		if err := s.db.SetDnsAutoStart(true); err != nil {
			return s.restore(old, errors.Join(fmt.Errorf("save auto-start: %w", err), eng.Stop()))
		}
		cfg.AutoStart = true
	}
	s.publish(eng, cfg)
	return nil
}
