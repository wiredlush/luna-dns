package tree

import (
	"testing"

	"github.com/wiredlush/luna-dns/pkg/entry"
)

func TestBasics(t *testing.T) {
	testEntries := func(tree *Tree, entries []map[string]string, t *testing.T) {
		for _, e := range entries {
			testEntry, _ := entry.NewEntry(e["host"], e["ip"])
			tree.Insert(testEntry)

			found, _ := tree.Search(testEntry.Host)
			if found == "" {
				t.Fatal()
			}

			if found != testEntry.IP {
				t.Fatal()
			}
		}
	}

	tree := NewTree()
	testEntries(tree, []map[string]string{
		{
			"host": "test.com",
			"ip":   "127.0.0.1",
		},
		{
			"host": "a.test.com",
			"ip":   "127.0.0.1",
		},
		{
			"host": "test.a",
			"ip":   "127.0.0.1",
		},
	}, t)
}

func TestOthers(t *testing.T) {
	insertEntries := func(tree *Tree, entries []map[string]string) {
		for _, e := range entries {
			testEntry, _ := entry.NewEntry(e["host"], e["ip"])
			tree.Insert(testEntry)
		}
	}

	searchDomains := func(tree *Tree, entries []map[string]any,
		t *testing.T) {
		for _, e := range entries {
			host := e["host"].(string)
			expected := e["expected"].(bool)

			found, _ := tree.Search(host)
			if found == "" && expected {
				t.Fatal()
			}
			if found != "" && !expected {
				t.Fatal()
			}
		}
	}

	tree := NewTree()
	insertEntries(tree, []map[string]string{
		{
			"host": "*.test.com",
			"ip":   "127.0.0.1",
		},
		{
			"host": "*.tld",
			"ip":   "127.0.0.1",
		},
	})
	searchDomains(tree, []map[string]any{
		{
			"host":     "unk.com",
			"expected": false,
		},
		{
			"host":     "aaa.test.com",
			"expected": true,
		},
		{
			"host":     "test.tld",
			"expected": true,
		},
		{
			"host":     "test.xxx",
			"expected": false,
		},
	}, t)

	insertEntries(tree, []map[string]string{
		{
			"host": "*",
			"ip":   "127.0.0.1",
		},
	})
	searchDomains(tree, []map[string]any{
		{
			"host":     "google.com",
			"expected": true,
		},
	}, t)

	_, err := tree.Search("xxx")
	if err == nil {
		t.Fatal()
	}
}

func TestParentAndWildcard(t *testing.T) {
	for _, order := range [][]string{{"host.example.org", "EXAMPLE.org.", "*.example.org"}, {"*.example.org", "example.org", "host.example.org"}} {
		tr := NewTree()
		for _, host := range order {
			ent, err := entry.NewEntry(host, entry.Normalize(host))
			if err != nil {
				t.Fatal(err)
			}
			tr.Insert(ent)
		}
		for name, want := range map[string]string{"HOST.example.org.": "host.example.org", "example.org": "example.org", "sub.host.example.org": "*.example.org"} {
			if got, _ := tr.Search(name); got != want {
				t.Fatalf("%s: %q", name, got)
			}
		}
		if !tr.Delete("EXAMPLE.ORG.") || tr.Delete("example.org") {
			t.Fatal("parent removal")
		}
		if got, _ := tr.Search("host.example.org"); got != "host.example.org" {
			t.Fatal("child lost")
		}
	}
}

func BenchmarkLookup(b *testing.B) {
	tr := NewTree()
	for _, host := range []string{"host.example.org", "*.test.org", "a.b.c.d.example.org"} {
		ent, _ := entry.NewEntry(host, "127.0.0.1")
		tr.Insert(ent)
	}
	for _, host := range []string{"host.example.org", "absent.example.org", "a.b.c.d.example.org", "wild.test.org"} {
		b.Run(host, func(b *testing.B) {
			for b.Loop() {
				tr.Search(host)
			}
		})
	}
}

func TestSuffixPriority(t *testing.T) {
	tr := NewTree()
	for name, value := range map[string]string{"*": "fallback", "*.example": "wild", "*.a.example.": "specific", "X.A.Example": "exact"} {
		if !tr.Add(name, value) {
			t.Fatal(name)
		}
	}
	for name, value := range map[string]string{"a.EXAMPLE.": "wild", "x.a.example.": "exact", "y.x.a.example": "specific", "foo.test": "fallback", "notexample.test": "fallback"} {
		if got, err := tr.Search(name); err != nil || got != value {
			t.Fatalf("%s: %q, %v", name, got, err)
		}
	}
	if !tr.Delete("*.A.EXAMPLE") || tr.Delete("*.a.example.") {
		t.Fatal("wildcard delete")
	}
	if got, _ := tr.Search("foo.a.example."); got != "wild" {
		t.Fatal(got)
	}
	if !tr.Delete("*") {
		t.Fatal("global wildcard delete")
	}
	if got, _ := tr.Search("foo.test"); got != "" {
		t.Fatal(got)
	}
}

func TestSearchNoAlloc(t *testing.T) {
	tr := NewTree()
	tr.Add("host.example.org", "1.2.3.4")
	tr.Add("*.test.org", "0.0.0.0")
	for _, name := range []string{"host.example.org.", "no.example.org", "a.b.test.org."} {
		if n := testing.AllocsPerRun(100, func() { tr.Search(name) }); n != 0 {
			t.Errorf("%s: %v allocations", name, n)
		}
	}
}
