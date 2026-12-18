package database

import (
	"bufio"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/glebarez/sqlite"
	"gorm.io/gorm"
)

func dataStore(t testing.TB) *Database {
	t.Helper()
	db, err := gorm.Open(sqlite.Open(filepath.Join(t.TempDir(), "data.sqlite")), &gorm.Config{})
	if err != nil {
		t.Fatal(err)
	}
	pool, err := db.DB()
	if err != nil {
		t.Fatal(err)
	}
	pool.SetMaxOpenConns(1)
	t.Cleanup(func() { pool.Close() })
	if err := db.AutoMigrate(&BlocklistEntry{}, &AuditLog{}); err != nil {
		t.Fatal(err)
	}
	return &Database{db: db}
}

func TestImportBlocklist(t *testing.T) {
	db := dataStore(t)
	const data = "Foo.test.\n0.0.0.0 foo.test\n||bar.test^\n! comment\nnot valid\n"
	for _, want := range []ImportCounts{{2, 1, 2}, {0, 3, 2}} {
		got, err := db.ImportBlocklist(strings.NewReader(data), nil)
		if err != nil || got != want {
			t.Fatalf("%+v %v", got, err)
		}
	}
	if err := db.db.Create(&BlocklistEntry{Domain: "FOO.test."}).Error; err != nil {
		t.Fatal(err)
	}
	if err := normalizeBlocklist(db.db); err != nil {
		t.Fatal(err)
	}
	var names []string
	if err := db.IterateBlocklistDomains(1, func(batch []string) error { names = append(names, batch...); return nil }); err != nil || strings.Join(names, ",") != "foo.test,bar.test" {
		t.Fatal(names, err)
	}
}

func TestBlocklistRollback(t *testing.T) {
	db := dataStore(t)
	if _, err := db.CreateBlocklistEntry("original.test"); err != nil {
		t.Fatal(err)
	}
	if err := db.db.Exec("CREATE TRIGGER reject BEFORE INSERT ON blocklist_entries WHEN NEW.domain = 'reject.test' BEGIN SELECT RAISE(ABORT, 'rejected'); END").Error; err != nil {
		t.Fatal(err)
	}
	var input strings.Builder
	for i := range 1200 {
		fmt.Fprintf(&input, "d%d.test\n", i)
	}
	if _, err := db.ImportBlocklist(strings.NewReader(input.String()+"reject.test"), nil); err == nil {
		t.Fatal("expected write error")
	}
	readErr := errors.New("read error")
	batches := 0
	_, err := db.ImportBlocklist(strings.NewReader(input.String()), func([]string) error {
		batches++
		if batches == 2 {
			return readErr
		}
		return nil
	})
	if !errors.Is(err, readErr) {
		t.Fatal(err)
	}
	entries, n, err := db.SearchBlocklistEntries("", 10, 0)
	if err != nil || n != 1 || entries[0].Domain != "original.test" {
		t.Fatal(entries, n, err)
	}
}

func BenchmarkImportBlocklist(b *testing.B) {
	for _, n := range []int{100000, 604900} {
		b.Run(fmt.Sprint(n), func(b *testing.B) {
			f, err := os.CreateTemp(b.TempDir(), "domains")
			if err != nil {
				b.Fatal(err)
			}
			defer f.Close()
			w := bufio.NewWriter(f)
			for i := range n {
				fmt.Fprintf(w, "d%09d.example.org.uk\n", i)
			}
			if err := w.Flush(); err != nil {
				b.Fatal(err)
			}
			info, err := f.Stat()
			if err != nil {
				b.Fatal(err)
			}
			b.SetBytes(info.Size())
			db := dataStore(b)
			b.ResetTimer()
			for i := 0; i < b.N; i++ {
				b.StopTimer()
				if err := db.DeleteAllBlocklistEntries(); err != nil {
					b.Fatal(err)
				}
				if _, err := f.Seek(0, 0); err != nil {
					b.Fatal(err)
				}
				b.StartTimer()
				visited := 0
				counts, err := db.ImportBlocklist(f, func(names []string) error { visited += len(names); return nil })
				if err != nil || counts.Imported != n || visited != n {
					b.Fatal(counts, visited, err)
				}
			}
		})
	}
}
