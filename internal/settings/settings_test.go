package settings

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"testing"
)

func TestCleanURL(t *testing.T) {
	for raw, want := range map[string]string{
		"":                               "",
		" http://127.0.0.1:4000/ ":       "http://127.0.0.1:4000",
		"https://bramka.example/v1":      "https://bramka.example",
		"https://bramka.example/v1/":     "https://bramka.example",
		"https://bramka.example/llm/v1/": "https://bramka.example/llm",
	} {
		if got, problem := CleanURL(raw); got != want || problem != "" {
			t.Errorf("CleanURL(%q) = %q, %q; oczekiwano %q", raw, got, problem, want)
		}
	}
	for _, raw := range []string{"localhost:4000", "ftp://host", "http://", "http://jan:tajne@host", "http://host?klucz=1", "nie adres"} {
		if _, problem := CleanURL(raw); problem == "" {
			t.Errorf("CleanURL(%q) powinno zgłosić błąd", raw)
		}
	}
}

func TestCleanReportsEveryWrongField(t *testing.T) {
	_, err := Settings{
		Server:           "bez-protokolu",
		Listen:           "4100",
		LocalURL:         "ftp://host",
		ExcludedProjects: []string{"bank"},
	}.Clean()
	var errs Errors
	if !errors.As(err, &errs) {
		t.Fatalf("oczekiwano listy błędów, jest %v", err)
	}
	for _, field := range []string{"server", "listen", "local_url", "excluded_projects"} {
		if errs[field] == "" {
			t.Errorf("brak komunikatu dla pola %s", field)
		}
	}
}

func TestCleanRefusesLoop(t *testing.T) {
	for _, c := range []struct {
		server, listen string
		loop           bool
	}{
		{"http://localhost:4100", "127.0.0.1:4100", true},
		{"http://127.0.0.1:4100", "0.0.0.0:4100", true},
		{"http://127.0.0.1:4100", ":4100", true},
		{"http://serwer", "serwer:80", true},
		{"http://127.0.0.1:4000", "127.0.0.1:4100", false},
		{"https://bramka.example:4100", "0.0.0.0:4100", false},
	} {
		_, err := Settings{Server: c.server, Listen: c.listen}.Clean()
		if (err != nil) != c.loop {
			t.Errorf("serwer %s, Morphyon %s: błąd %v, oczekiwana pętla: %v", c.server, c.listen, err, c.loop)
		}
	}
}

func TestAllowsModel(t *testing.T) {
	for _, c := range []struct {
		patterns []string
		model    string
		want     bool
	}{
		{nil, "cokolwiek", true},
		{[]string{"claude-*"}, "Claude-Opus-5-6", true},
		{[]string{"claude-*"}, "anthropic/claude-opus-5-6", false},
		{[]string{"*claude*"}, "anthropic/claude-opus-5-6", true},
		{[]string{"gpt-*", "claude-opus-5-6"}, "claude-opus-5-6", true},
		{[]string{"claude-opus"}, "claude-opus-5-6", false},
		{[]string{"a*b*a"}, "aba", true},
		{[]string{"ab*ba"}, "aba", false},
		{[]string{"claude-*"}, "", false},
	} {
		if got := (Settings{SourceModels: c.patterns}).AllowsModel(c.model); got != c.want {
			t.Errorf("wzory %v, model %q: %v, oczekiwano %v", c.patterns, c.model, got, c.want)
		}
	}
}

func TestExcludes(t *testing.T) {
	s := Settings{ExcludedProjects: []string{`C:\dev\Bank\`, "/srv/żółw"}}
	for text, want := range map[string]bool{
		`Primary working directory: C:\dev\bank`:   true,
		`plik C:\dev\bank\src\Main.java`:           true,
		`kod "C:\\dev\\bank\\src"`:                 true,
		`cat /c/dev/bank/pom.xml`:                  true,
		`cat /mnt/c/dev/bank/pom.xml`:              true,
		`C:/dev/bank.`:                             true,
		`folder /srv/żółw`:                         true,
		`Primary working directory: C:\dev\bank2`:  false,
		`Primary working directory: C:\dev\bank-x`: false,
		`Primary working directory: C:\dev\sklep`:  false,
		`bank`: false,
	} {
		body, err := json.Marshal(map[string]any{"system": []any{map[string]string{"type": "text", "text": text}}})
		if err != nil {
			t.Fatal(err)
		}
		if got := s.Excludes(body); got != want {
			t.Errorf("%s: %v, oczekiwano %v", text, got, want)
		}
	}
	if !s.Excludes([]byte(`{"system":"\u002fsrv/\u017c\u00f3\u0142w"}`)) {
		t.Error("ścieżka zapisana kodami \\u powinna być rozpoznana")
	}
	if !s.Excludes([]byte(`{"system": urwane`)) {
		t.Error("nieczytelna rozmowa powinna być pominięta")
	}
	if (Settings{}).Excludes([]byte(`{"system":"C:\\dev\\bank"}`)) {
		t.Error("bez wykluczeń żadna rozmowa nie jest pomijana")
	}
}

func TestStoreKeepsSettings(t *testing.T) {
	path := filepath.Join(t.TempDir(), "morpheon.json")
	store, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	if got := store.Get(); got.Listen != "127.0.0.1:4100" || !got.Collect {
		t.Errorf("złe ustawienia domyślne: %+v", got)
	}
	next := store.Get()
	next.Server = "http://127.0.0.1:4000/v1"
	next.SourceModels = []string{" claude-* ", "", "claude-*"}
	if _, err := store.Save(next); err != nil {
		t.Fatal(err)
	}
	reopened, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	got := reopened.Get()
	if got.Server != "http://127.0.0.1:4000" || len(got.SourceModels) != 1 || got.SourceModels[0] != "claude-*" {
		t.Errorf("po ponownym otwarciu: %+v", got)
	}
}

func TestStoreKeepsOldSettingsAfterWrongInput(t *testing.T) {
	path := filepath.Join(t.TempDir(), "morpheon.json")
	store, _ := Open(path)
	next := store.Get()
	next.Server = "http://127.0.0.1:4000"
	if _, err := store.Save(next); err != nil {
		t.Fatal(err)
	}
	next.Server = "zły adres"
	if _, err := store.Save(next); err == nil {
		t.Fatal("zły adres powinien zostać odrzucony")
	}
	if got := store.Get().Server; got != "http://127.0.0.1:4000" {
		t.Errorf("bieżący adres zmienił się na %q", got)
	}
}

func TestOpenRefusesDamagedFile(t *testing.T) {
	path := filepath.Join(t.TempDir(), "morpheon.json")
	for _, content := range []string{`{"server":`, `{"serwer":"http://host"}`, `{"server":"zły adres"}`, `{"language":"de"}`} {
		if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
		if _, err := Open(path); err == nil {
			t.Errorf("plik %s powinien zatrzymać start", content)
		}
		if after, _ := os.ReadFile(path); string(after) != content {
			t.Errorf("uszkodzony plik został nadpisany: %s", after)
		}
	}
}
