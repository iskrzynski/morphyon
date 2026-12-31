package database

import (
	"crypto/pbkdf2"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"database/sql"
	"errors"
)

// Konto, z którym powstaje nowa baza. Hasło można zmienić w panelu.
const (
	defaultName     = "admin"
	defaultPassword = "admin"
)

func addDefaultAccount(db *sql.DB) error {
	var accounts int
	if err := db.QueryRow("SELECT count(*) FROM accounts").Scan(&accounts); err != nil || accounts > 0 {
		return err
	}
	return (&DB{db}).SetPassword(defaultName, defaultPassword)
}

// SetPassword zapisuje skrót hasła. Samego hasła nie da się z niego odczytać.
func (d *DB) SetPassword(name, password string) error {
	salt := make([]byte, 16)
	rand.Read(salt) // w Go nigdy nie zwraca błędu
	hash, err := scramble(password, salt)
	if err != nil {
		return err
	}
	_, err = d.sql.Exec(`INSERT INTO accounts (name, salt, hash) VALUES (?, ?, ?)
		ON CONFLICT (name) DO UPDATE SET salt = excluded.salt, hash = excluded.hash`, name, salt, hash)
	return err
}

// CheckPassword mówi, czy takie konto istnieje i czy hasło się zgadza.
func (d *DB) CheckPassword(name, password string) (bool, error) {
	var salt, want []byte
	err := d.sql.QueryRow("SELECT salt, hash FROM accounts WHERE name = ?", name).Scan(&salt, &want)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	got, err := scramble(password, salt)
	return subtle.ConstantTimeCompare(got, want) == 1, err
}

// scramble celowo liczy się długo, żeby odgadywanie haseł ze skradzionego pliku było kosztowne.
func scramble(password string, salt []byte) ([]byte, error) {
	return pbkdf2.Key(sha256.New, password, salt, 600_000, 32)
}
