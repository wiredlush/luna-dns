package tree

import (
	"strings"

	"github.com/wiredlush/luna-dns/pkg/entry"
)

func (t *Tree) Delete(domain string) bool {
	name, ok := entry.CanonicalHost(domain)
	if !ok {
		return false
	}
	if name == "*" {
		found := t.fallback != ""
		t.fallback = ""
		return found
	}
	records := t.exact
	if suffix, wild := strings.CutPrefix(name, "*."); wild {
		records = t.wildcards
		name = suffix
	}
	_, found := records[name]
	delete(records, name)
	return found
}
