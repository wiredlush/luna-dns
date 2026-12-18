package tree

import (
	"strings"
	"unique"

	"github.com/wiredlush/luna-dns/pkg/entry"
)

func (t *Tree) Insert(e *entry.Entry) {
	t.insert(e.Host, e.IP)
}

func (t *Tree) Add(host, ip string) bool {
	name, ok := entry.CanonicalHost(host)
	if ok {
		t.insert(name, ip)
	}
	return ok
}

func (t *Tree) insert(name, ip string) {
	if name == "*" {
		t.fallback = ip
		return
	}
	if suffix, ok := strings.CutPrefix(name, "*."); ok {
		if t.wildcards == nil {
			t.wildcards = make(map[string]unique.Handle[string])
		}
		t.wildcards[suffix] = unique.Make(ip)
		return
	}
	t.exact[name] = unique.Make(ip)
}
