package entry

import (
	"fmt"
	"slices"
	"strings"
)

type Entry struct {
	Host       string
	IP         string
	TLD        string
	Subdomains []string
}

func Normalize(name string) string {
	return strings.ToLower(strings.TrimSuffix(name, "."))
}

func NewEntry(host, ip string) (*Entry, error) {
	host, ok := CanonicalHost(host)
	if !ok {
		return nil, fmt.Errorf("invalid host format: %s", host)
	}
	labels := strings.Split(host, ".")
	slices.Reverse(labels)
	return &Entry{Host: host, IP: ip, TLD: labels[0], Subdomains: labels[1:]}, nil
}

func CanonicalHost(host string) (string, bool) {
	host = strings.TrimSuffix(host, ".")
	if host == "*" {
		return host, true
	}
	if len(host) > 253 {
		return host, false
	}
	start := 0
	if strings.HasPrefix(host, "*.") {
		start = 2
	}
	fold := false
	for i := start; i < len(host); i++ {
		c := host[i]
		switch {
		case c >= 'a' && c <= 'z', c >= '0' && c <= '9', c == '_', c == '-':
		case c == '.':
			if i == start || i-start > 63 {
				return host, false
			}
			start = i + 1
		case c >= 'A' && c <= 'Z':
			fold = true
		default:
			return host, false
		}
	}
	if start == 0 || start == len(host) || len(host)-start > 63 {
		return host, false
	}
	if fold {
		host = strings.ToLower(host)
	}
	return host, true
}
