package database

import (
	"path/filepath"
	"strings"
	"testing"
	"time"

	"morpheon/internal/steps"
)

func open(t *testing.T, path string) *DB {
	t.Helper()
	db, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	return db
}

func save(t *testing.T, db *DB, session, agent string, minute int, ids string) {
	t.Helper()
	var list []steps.Step
	for _, id := range strings.Fields(ids) {
		list = append(list, steps.Step{ID: id, Action: steps.Run, Detail: id, Failed: id == "zle"})
	}
	if err := db.Save(session, agent, "claude", time.UnixMilli(0).Add(time.Duration(minute)*time.Minute), list); err != nil {
		t.Fatal(err)
	}
}

func details(t *testing.T, db *DB, run int64) string {
	t.Helper()
	list, err := db.Steps(run)
	if err != nil {
		t.Fatal(err)
	}
	var out []string
	for _, step := range list {
		out = append(out, step.Detail)
	}
	return strings.Join(out, " ")
}

func TestStepsAreAddedOnce(t *testing.T) {
	path := filepath.Join(t.TempDir(), "baza ze spacją.db")
	db := open(t, path)
	save(t, db, "s1", "", 1, "a")
	save(t, db, "s2", "", 2, "x")
	save(t, db, "s1", "", 3, "a zle c")
	save(t, db, "s1", "", 4, "c d")   // narzędzie skróciło historię
	save(t, db, "s1", "", 5, "a zle") // nic nowego
	save(t, db, "s1", "agent", 0, "p")
	db.Close()

	db = open(t, path) // po ponownym uruchomieniu
	runs, err := db.Runs()
	if err != nil || len(runs) != 3 {
		t.Fatalf("przebiegi %+v (%v)", runs, err)
	}
	first := runs[0]
	if got := details(t, db, first.ID); got != "a zle c d" || first.Steps != 4 || first.Failed != 1 {
		t.Errorf("kroki „%s”, przebieg %+v", got, first)
	}
	if first.Started.UnixMilli() != 60_000 || first.Updated.UnixMilli() != 240_000 {
		t.Errorf("czas od %v do %v", first.Started, first.Updated)
	}
	if first.Subagent || !runs[2].Subagent || details(t, db, runs[2].ID) != "p" {
		t.Errorf("podagent pomieszany z główną sesją: %+v", runs)
	}
	if got := details(t, db, 999); got != "" {
		t.Errorf("nieznany przebieg ma kroki „%s”", got)
	}
}

func TestNewerFileIsRefused(t *testing.T) {
	path := filepath.Join(t.TempDir(), "morpheon.db")
	db := open(t, path)
	if _, err := db.sql.Exec("PRAGMA user_version = 99"); err != nil {
		t.Fatal(err)
	}
	db.Close()
	if _, err := Open(path); err == nil || !strings.Contains(err.Error(), "wersję 99") {
		t.Errorf("błąd: %v", err)
	}
}
