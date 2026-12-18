package web

import (
	"crypto/tls"
	"flag"
	"fmt"
	"log"
	"net"
	"os"
	"path/filepath"
	"sync"
	"time"

	"github.com/gofiber/fiber/v2"
	"github.com/gofiber/fiber/v2/middleware/logger"
	"github.com/wiredlush/luna-dns/pkg/database"
	"github.com/wiredlush/luna-dns/pkg/engine"
)

type Server struct {
	Addr         string
	Cert         string
	Key          string
	DB           string
	db           *database.Database
	app          *fiber.App
	sessions     *sessionStore
	engine       *engine.Engine
	mu           sync.RWMutex
	changes      sync.Mutex
	active       *database.DnsConfig
	traffic      trafficMonitor
	lastDNSError string
}

func (s *Server) getEngine() *engine.Engine {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.engine
}

func Run(args []string) error {
	fs := flag.NewFlagSet("luna-dns", flag.ExitOnError)

	server := &Server{}
	fs.StringVar(&server.Addr, "web-addr", ":8080", "Web server listen address")
	fs.StringVar(&server.Cert, "web-cert", "", "TLS certificate path")
	fs.StringVar(&server.Key, "web-key", "", "TLS key path")
	fs.StringVar(&server.DB, "db", "", "SQLite database path (default: luna-dns.db next to the executable)")

	fs.DurationVar(&server.traffic.retention, "query-history", 15*time.Minute, "Recent query retention in memory (0 disables details, max 1h)")

	if err := fs.Parse(args); err != nil {
		return err
	}

	if server.traffic.retention < 0 || server.traffic.retention > time.Hour {
		return fmt.Errorf("-query-history must be between 0 and 1h")
	}
	if fs.NArg() != 0 {
		return fmt.Errorf("unexpected positional argument %q", fs.Arg(0))
	}
	if server.DB == "" {
		exe, err := os.Executable()
		if err != nil {
			return fmt.Errorf("locate executable (or specify -db): %w", err)
		}
		server.DB = filepath.Join(filepath.Dir(exe), "luna-dns.db")
		f, err := os.OpenFile(server.DB, os.O_CREATE|os.O_RDWR, 0600)
		if err != nil {
			return err
		}
		if err := f.Close(); err != nil {
			return err
		}
	}

	return server.Start()
}

func (s *Server) loadTLSCert() (tls.Certificate, error) {
	if s.Cert != "" && s.Key != "" {
		return tls.LoadX509KeyPair(s.Cert, s.Key)
	}
	cert, err := generateSelfSignedCert()
	if err != nil {
		return cert, err
	}
	log.Println("Generated self-signed certificate for HTTPS")
	return cert, nil
}

func (s *Server) Start() error {
	tlsCert, err := s.loadTLSCert()
	if err != nil {
		return err
	}

	ln, err := net.Listen("tcp", s.Addr)
	if err != nil {
		return err
	}
	s.db, err = database.Open(s.DB)
	if err != nil {
		ln.Close()
		return err
	}

	s.sessions = newSessionStore()
	s.traffic.started = time.Now()

	if dnsCfg, err := s.db.GetDnsConfig(); err == nil && dnsCfg.AutoStart {
		if err := s.startEngine(); err != nil {
			s.lastDNSError = err.Error()
			log.Printf("Failed to start DNS engine: %v", err)
		}
	} else if err != nil {
		ln.Close()
		if pool, e := s.db.Conn().DB(); e == nil {
			pool.Close()
		}
		return fmt.Errorf("read DNS configuration: %w", err)
	} else {
		log.Print("DNS resolver is stopped (auto-start disabled). Start it from the web dashboard.")
	}

	s.app = fiber.New(fiber.Config{
		DisableStartupMessage: true,
		BodyLimit:             16 << 20,
	})

	s.app.Use(logger.New())

	s.app.Post("/api/login", s.handleLogin)
	s.app.Post("/api/logout", s.handleLogout)

	s.app.Use("/api", s.authMiddleware)

	s.app.Get("/api/status", s.handleStatus)
	s.app.Get("/api/theme", s.getTheme)
	s.app.Post("/api/theme", s.saveTheme)
	s.app.Get("/api/traffic", s.handleTraffic)
	s.app.Get("/api/traffic/queries", s.handleRecentQueries)
	s.app.Get("/api/users", s.listUsers)
	s.app.Post("/api/users", s.createUser)
	s.app.Delete("/api/users/:id", s.deleteUser)
	s.app.Post("/api/change-password", s.changePassword)
	s.app.Get("/api/sessions", s.listSessions)
	s.app.Post("/api/sessions/logout-all", s.logoutAll)
	s.app.Get("/api/audit-logs", s.listAuditLogs)
	s.app.Get("/api/dns/config", s.getDnsConfig)
	s.app.Post("/api/dns/config", s.saveDnsConfig)
	s.app.Post("/api/dns/start", s.startDns)
	s.app.Post("/api/dns/stop", s.stopDns)
	s.app.Post("/api/dns/restart", s.restartDns)
	s.app.Get("/api/dns/forwarders", s.listForwarders)
	s.app.Post("/api/dns/forwarders", s.createForwarder)
	s.app.Delete("/api/dns/forwarders/:id", s.deleteForwarder)
	s.app.Get("/api/dns/records", s.listRecords)
	s.app.Post("/api/dns/records", s.createRecord)
	s.app.Delete("/api/dns/records/:id", s.deleteRecord)
	s.app.Get("/api/blocklist", s.listBlocklist)
	s.app.Post("/api/blocklist", s.createBlocklistEntry)
	s.app.Delete("/api/blocklist/:id", s.deleteBlocklistEntry)
	s.app.Delete("/api/blocklist", s.clearBlocklist)
	s.app.Post("/api/blocklist/upload", s.uploadBlocklist)

	serveFrontend(s.app)

	tlsLn := tls.NewListener(ln, &tls.Config{
		Certificates: []tls.Certificate{tlsCert},
	})

	log.Printf("Web server starting on https://%s", ln.Addr())
	return s.app.Listener(tlsLn)
}
