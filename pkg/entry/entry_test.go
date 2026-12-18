package entry

import (
	"strings"
	"testing"
)

func TestEntry(t *testing.T) {
	_, err := NewEntry("google.com", "127.0.0.1")
	if err != nil {
		t.Fatal(err)
	}

	_, err = NewEntry("test", "127.0.0.1")
	if err == nil {
		t.Fatal()
	}

	_, err = NewEntry(".", "127.0.0.1")
	if err == nil {
		t.Fatal()
	}
}

func TestCanonicalHost(t *testing.T) {
	for _, name := range []string{".", "domain..", "..test", "a..test", "a.*.test", "a.b..", "a.K", "a.b@c", strings.Repeat("x", 64) + ".test", strings.Repeat("ab.", 84) + "cd"} {
		if _, ok := CanonicalHost(name); ok {
			t.Errorf("accepted %q", name)
		}
	}
	for name, want := range map[string]string{"*.ExAmple.": "*.example", "_DNS._UDP.Test": "_dns._udp.test", strings.Repeat("ab.", 84) + "c.": strings.Repeat("ab.", 84) + "c"} {
		if got, ok := CanonicalHost(name); !ok || got != want {
			t.Errorf("canonical %q: %q %v", name, got, ok)
		}
	}
}
