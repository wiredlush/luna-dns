package config

import (
	"fmt"
	"net"
	"net/netip"
	"strconv"
	"strings"

	"github.com/wiredlush/luna-dns/pkg/cache"
	"github.com/wiredlush/luna-dns/pkg/entry"
)

type Host struct {
	Host string
	IP   string
}

type DNS struct {
	Addr    string
	Network string
}

type Options struct {
	StaleTTL        int  `json:"serve_stale_seconds"`
	DisablePrefetch bool `json:"disable_prefetch"`
	CacheCapacity   int  `json:"cache_capacity"`
	AttemptMS       int  `json:"attempt_timeout_ms"`
	BudgetMS        int  `json:"query_timeout_ms"`
	QueryLog        bool `json:"query_log"`
}

func (o *Options) Defaults() {
	if o.CacheCapacity == 0 {
		o.CacheCapacity = cache.DefaultCapacity
	}
	if o.AttemptMS == 0 {
		o.AttemptMS = 2000
	}
	if o.BudgetMS == 0 {
		o.BudgetMS = max(4000, o.AttemptMS)
	}
}

func (o Options) Validate() error {
	if o.StaleTTL < 0 || o.StaleTTL > 86400 {
		return fmt.Errorf("serve stale must be between 0 and 86400 seconds")
	}
	if o.CacheCapacity < 1 || o.CacheCapacity > 1000000 {
		return fmt.Errorf("cache capacity must be between 1 and 1000000")
	}
	if o.AttemptMS < 1 || o.BudgetMS < o.AttemptMS || o.BudgetMS > 60000 {
		return fmt.Errorf("timeouts must satisfy 1 <= attempt <= total <= 60000 ms")
	}
	return nil
}

func ValidateEndpoint(addr, network string, listener bool) error {
	if network != "tcp" && network != "udp" {
		return fmt.Errorf("network must be udp or tcp")
	}
	host, raw, err := net.SplitHostPort(addr)
	if err != nil {
		return err
	}
	port, err := strconv.ParseUint(raw, 10, 16)
	if err != nil || port == 0 {
		return fmt.Errorf("port must be between 1 and 65535")
	}
	if host == "" && listener {
		return nil
	}
	if _, err := netip.ParseAddr(host); err != nil {
		if host == "localhost" {
			return nil
		}
		if !listener && validForwarderName(host) {
			return nil
		}
		return fmt.Errorf("invalid address %q", host)
	}
	return nil
}

func validForwarderName(host string) bool {
	name, err := entry.NewEntry(host, "")
	if err != nil || strings.Trim(host, "0123456789.") == "" || strings.ContainsAny(host, "*_") {
		return false
	}
	for label := range strings.SplitSeq(name.Host, ".") {
		if strings.HasPrefix(label, "-") || strings.HasSuffix(label, "-") {
			return false
		}
	}
	return true
}

func ValidateHost(host, ip string) error {
	if _, err := entry.NewEntry(host, ip); err != nil {
		return err
	}
	a, err := netip.ParseAddr(ip)
	if err != nil || !a.Is4() {
		return fmt.Errorf("an IPv4 address is required for an A record")
	}
	return nil
}

type Config struct {
	Options
	Addr     string
	Network  string
	DNS      []DNS
	Hosts    []Host
	CacheTTL int64
}
