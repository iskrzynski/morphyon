package database

import (
	"bytes"
	"os"
	"path/filepath"
	"testing"
)

func accepts(t *testing.T, db *DB, name, password string) bool {
	t.Helper()
	ok, err := db.CheckPassword(name, password)
	if err != nil {
		t.Fatal(err)
	}
	return ok
}

func TestAccount(t *testing.T) {
	path := filepath.Join(t.TempDir(), "morpheon.db")
	db := open(t, path)
	if !accepts(t, db, "admin", "admin") {
		t.Error("domyślne konto nie działa")
	}
	if accepts(t, db, "admin", "Admin") || accepts(t, db, "admin", "") || accepts(t, db, "inny", "admin") {
		t.Error("przyjęto złe dane")
	}
	if err := db.SetPassword("admin", "nowe-haslo-123"); err != nil {
		t.Fatal(err)
	}
	db.Close()

	db = open(t, path) // ponowne uruchomienie nie może przywrócić domyślnego hasła
	if accepts(t, db, "admin", "admin") || !accepts(t, db, "admin", "nowe-haslo-123") {
		t.Error("zmiana hasła nie przetrwała ponownego uruchomienia")
	}
	db.Close()
	if data, err := os.ReadFile(path); err != nil || bytes.Contains(data, []byte("nowe-haslo-123")) {
		t.Errorf("hasło jest w pliku (%v)", err)
	}
}

func TestOlderFileIsUpgraded(t *testing.T) {
	path := filepath.Join(t.TempDir(), "morpheon.db")
	db := open(t, path)
	save(t, db, "s", "", 1, "a b")
	if _, err := db.sql.Exec("DROP TABLE accounts; PRAGMA user_version = 1"); err != nil {
		t.Fatal(err)
	}
	db.Close()

	db = open(t, path)
	if runs, err := db.Runs(); err != nil || len(runs) != 1 || runs[0].Steps != 2 {
		t.Errorf("przebiegi po zmianie wersji: %+v (%v)", runs, err)
	}
	if !accepts(t, db, "admin", "admin") {
		t.Error("brak domyślnego konta")
	}
}
