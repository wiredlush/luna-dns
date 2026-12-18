package tree

import (
	"fmt"
	"strings"

	"github.com/wiredlush/luna-dns/pkg/entry"
)

func (t *Tree) Search(domain string) (string, error) {
	name, ok := entry.CanonicalHost(domain)
	if !ok {
		return "", fmt.Errorf("invalid host format: %s", domain)
	}
	return t.LookupName(name), nil
}

func (t *Tree) Lookup(e *entry.Entry) string { return t.LookupName(e.Host) }

func (t *Tree) LookupName(name string) string {
	if ip, ok := t.exact[name]; ok {
		return ip.Value()
	}
	if len(t.wildcards) != 0 {
		for {
			i := strings.IndexByte(name, '.')
			if i < 0 {
				break
			}
			name = name[i+1:]
			if ip, ok := t.wildcards[name]; ok {
				return ip.Value()
			}
		}
	}
	return t.fallback
}
