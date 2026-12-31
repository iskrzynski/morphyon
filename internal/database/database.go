// Package database trzyma przebiegi zadań i konto administratora w jednym pliku SQLite.
package database

import (
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"fmt"
	"strings"
	"time"

	_ "modernc.org/sqlite"

	"morpheon/internal/steps"
)

const visible = 100 // tyle ostatnich przebiegów widać w panelu

// changes tworzą tabele. Plik pamięta, ile zmian już przeszedł, więc nowe dopisujemy tylko na końcu.
var changes = []string{`
CREATE TABLE runs (
	id       INTEGER PRIMARY KEY,
	session  TEXT    NOT NULL UNIQUE, -- skrót numeru sesji, nie sam numer
	subagent INTEGER NOT NULL,
	model    TEXT    NOT NULL,
	started  INTEGER NOT NULL,        -- milisekundy od 1970 roku
	updated  INTEGER NOT NULL
) STRICT;
CREATE TABLE steps (
	run      INTEGER NOT NULL REFERENCES runs ON DELETE CASCADE,
	position INTEGER NOT NULL,
	call     TEXT    NOT NULL,        -- skrót numeru wywołania narzędzia
	action   TEXT    NOT NULL,
	detail   TEXT    NOT NULL,
	failed   INTEGER NOT NULL,
	PRIMARY KEY (run, position),
	UNIQUE (run, call)
) STRICT;
CREATE INDEX runs_updated ON runs (updated);`, `
CREATE TABLE accounts (
	name TEXT PRIMARY KEY,
	salt BLOB NOT NULL,
	hash BLOB NOT NULL -- skrót hasła
) STRICT;`,
}

// Run to przebieg jednej sesji: działania w kolejności, w jakiej poznaliśmy ich wyniki.
type Run struct {
	ID       int64     `json:"id"`
	Subagent bool      `json:"subagent"`
	Model    string    `json:"model"`
	Started  time.Time `json:"started"`
	Updated  time.Time `json:"updated"`
	Steps    int       `json:"steps"`
	Failed   int       `json:"failed"`
}

// DB to otwarta baza.
type DB struct{ sql *sql.DB }

// Open otwiera bazę, a gdy pliku nie ma, tworzy nową.
func Open(path string) (*DB, error) {
	db, err := sql.Open("sqlite", path+"?_pragma=foreign_keys(1)&_pragma=busy_timeout(5000)")
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(1) // jeden program i mały ruch, a zapisy nie czekają na siebie nawzajem w SQLite
	if err := prepare(db); err != nil {
		db.Close()
		return nil, fmt.Errorf("baza %s: %w", path, err)
	}
	return &DB{db}, nil
}

func prepare(db *sql.DB) error {
	var found int
	if err := db.QueryRow("PRAGMA user_version").Scan(&found); err != nil {
		return err
	}
	if found > len(changes) {
		return fmt.Errorf("plik ma wersję %d, a ten Morphyon obsługuje najwyżej %d", found, len(changes))
	}
	for ; found < len(changes); found++ {
		if _, err := db.Exec(fmt.Sprintf("BEGIN; %s PRAGMA user_version = %d; COMMIT;", changes[found], found+1)); err != nil {
			return err
		}
	}
	return addDefaultAccount(db)
}

// Close zamyka plik.
func (d *DB) Close() error { return d.sql.Close() }

// Save dopisuje do przebiegu kroki, których jeszcze w nim nie ma. Każde zapytanie niesie całą rozmowę,
// więc większość kroków jest już zapisana. Gdy narzędzie skróci historię, wcześniejsze kroki zostają.
func (d *DB) Save(session, agent, model string, at time.Time, list []steps.Step) error {
	tx, err := d.sql.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback() // po Commit nic nie robi

	var run int64
	err = tx.QueryRow(`INSERT INTO runs (session, subagent, model, started, updated) VALUES (?, ?, ?, ?, ?)
		ON CONFLICT (session) DO UPDATE SET session = session RETURNING id`,
		fingerprint(session, agent), agent != "", model, at.UnixMilli(), at.UnixMilli()).Scan(&run)
	if err != nil {
		return err
	}
	var next int
	if err := tx.QueryRow("SELECT coalesce(max(position), 0) + 1 FROM steps WHERE run = ?", run).Scan(&next); err != nil {
		return err
	}
	insert, err := tx.Prepare("INSERT INTO steps (run, position, call, action, detail, failed) VALUES (?, ?, ?, ?, ?, ?) ON CONFLICT (run, call) DO NOTHING")
	if err != nil {
		return err
	}
	defer insert.Close()
	before := next
	for _, step := range list {
		result, err := insert.Exec(run, next, fingerprint(step.ID), step.Action, step.Detail, step.Failed)
		if err != nil {
			return err
		}
		if added, err := result.RowsAffected(); err != nil {
			return err
		} else if added > 0 {
			next++
		}
	}
	if next == before {
		return nil // nic nowego
	}
	if _, err := tx.Exec("UPDATE runs SET model = ?, updated = max(updated, ?) WHERE id = ?", model, at.UnixMilli(), run); err != nil {
		return err
	}
	return tx.Commit()
}

// fingerprint pozwala rozpoznać ten sam numer bez zapisywania go.
func fingerprint(parts ...string) string {
	sum := sha256.Sum256([]byte(strings.Join(parts, "\x00")))
	return hex.EncodeToString(sum[:16])
}

// Runs zwraca ostatnie przebiegi, od najnowszego.
func (d *DB) Runs() ([]Run, error) {
	rows, err := d.sql.Query(`SELECT id, subagent, model, started, updated,
		(SELECT count(*) FROM steps WHERE run = runs.id),
		(SELECT count(*) FROM steps WHERE run = runs.id AND failed)
		FROM runs ORDER BY updated DESC, id DESC LIMIT ?`, visible)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	list := []Run{}
	for rows.Next() {
		var run Run
		var started, updated int64
		if err := rows.Scan(&run.ID, &run.Subagent, &run.Model, &started, &updated, &run.Steps, &run.Failed); err != nil {
			return nil, err
		}
		run.Started, run.Updated = time.UnixMilli(started), time.UnixMilli(updated)
		list = append(list, run)
	}
	return list, rows.Err()
}

// Steps zwraca kroki przebiegu po kolei. Dla nieznanego przebiegu lista jest pusta.
func (d *DB) Steps(run int64) ([]steps.Step, error) {
	rows, err := d.sql.Query("SELECT action, detail, failed FROM steps WHERE run = ? ORDER BY position", run)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	list := []steps.Step{}
	for rows.Next() {
		var step steps.Step
		if err := rows.Scan(&step.Action, &step.Detail, &step.Failed); err != nil {
			return nil, err
		}
		list = append(list, step)
	}
	return list, rows.Err()
}
