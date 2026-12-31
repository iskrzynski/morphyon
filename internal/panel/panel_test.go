package panel

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"morpheon/internal/database"
	"morpheon/internal/language"
	"morpheon/internal/settings"
	"morpheon/internal/steps"
	"morpheon/internal/traffic"
)

func open(t *testing.T) (http.Handler, *settings.Store) {
	t.Helper()
	panel, store, _ := openWithDatabase(t)
	return panel, store
}

// openWithDatabase zwraca panel, w którym każde zapytanie jest już zalogowane.
func openWithDatabase(t *testing.T) (http.Handler, *settings.Store, *database.DB) {
	t.Helper()
	panel, store, db := openLocked(t)
	session := logIn(t, panel, "admin")
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		r.Header.Set("Cookie", session["Cookie"])
		panel.ServeHTTP(w, r)
	}), store, db
}

func openLocked(t *testing.T) (http.Handler, *settings.Store, *database.DB) {
	t.Helper()
	store, err := settings.Open(filepath.Join(t.TempDir(), "morpheon.json"))
	if err != nil {
		t.Fatal(err)
	}
	polish := store.Get() // testy sprawdzają komunikaty w języku źródłowym
	polish.Language = language.Polish
	if _, err := store.Save(polish); err != nil {
		t.Fatal(err)
	}
	db, err := database.Open(filepath.Join(t.TempDir(), "morpheon.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	return New(store, traffic.New(store.Get, db.Save), db, "127.0.0.1:4100"), store, db
}

func TestRunsAreShown(t *testing.T) {
	panel, _, db := openWithDatabase(t)
	if w := ask(panel, "GET", "/api/runs", "", nil); strings.TrimSpace(w.Body.String()) != "[]" {
		t.Errorf("pusta baza: %s", w.Body)
	}
	if err := db.Save("s", "", "claude", time.Now(), []steps.Step{{ID: "a", Action: steps.Run, Detail: "go test", Failed: true}}); err != nil {
		t.Fatal(err)
	}
	var runs []database.Run
	if err := json.Unmarshal(ask(panel, "GET", "/api/runs", "", nil).Body.Bytes(), &runs); err != nil || len(runs) != 1 || runs[0].Failed != 1 {
		t.Fatalf("przebiegi %+v (%v)", runs, err)
	}
	w := ask(panel, "GET", "/api/runs/1", "", nil)
	if got := strings.TrimSpace(w.Body.String()); got != `[{"action":"URUCHOM","detail":"go test","failed":true}]` {
		t.Errorf("kroki: %s", got)
	}
	if w := ask(panel, "GET", "/api/runs/x", "", nil); w.Code != http.StatusNotFound {
		t.Errorf("zły numer: status %d", w.Code)
	}
}

func ask(panel http.Handler, method, path, body string, header map[string]string) *httptest.ResponseRecorder {
	r := httptest.NewRequest(method, "http://127.0.0.1:4101"+path, strings.NewReader(body))
	for name, value := range header {
		if name == "Host" {
			r.Host = value
		}
		r.Header.Set(name, value)
	}
	w := httptest.NewRecorder()
	panel.ServeHTTP(w, r)
	return w
}

const good = `{"server":"http://127.0.0.1:4000/v1","listen":"127.0.0.1:4100","collect":true,
	"source_models":["claude-*"],"excluded_projects":[],"local_url":"","local_model":""}`

func TestSettingsAreSaved(t *testing.T) {
	panel, store := open(t)
	w := ask(panel, "PUT", "/api/settings", good, nil)
	if w.Code != 200 {
		t.Fatalf("status %d: %s", w.Code, w.Body)
	}
	if got := store.Get(); got.Server != "http://127.0.0.1:4000" || got.SourceModels[0] != "claude-*" {
		t.Errorf("zapisano %+v", got)
	}
	var answer struct {
		Settings  settings.Settings
		Listening string
	}
	w = ask(panel, "GET", "/api/settings", "", nil)
	if err := json.Unmarshal(w.Body.Bytes(), &answer); err != nil || answer.Settings.Server != "http://127.0.0.1:4000" || answer.Listening != "127.0.0.1:4100" {
		t.Errorf("panel pokazuje %s (%v)", w.Body, err)
	}
}

func TestWrongFieldsAreNamed(t *testing.T) {
	panel, store := open(t)
	w := ask(panel, "PUT", "/api/settings", strings.Replace(good, "http://127.0.0.1:4000/v1", "bramka", 1), nil)
	var answer struct{ Fields map[string]string }
	if err := json.Unmarshal(w.Body.Bytes(), &answer); err != nil {
		t.Fatal(err)
	}
	if w.Code != 400 || answer.Fields["server"] == "" || len(answer.Fields) != 1 {
		t.Errorf("status %d, pola %v", w.Code, answer.Fields)
	}
	if store.Get().Server != "" {
		t.Error("błędne ustawienia zostały zapisane")
	}
}

func TestPanelSpeaksEnglish(t *testing.T) {
	if settings.Default().Language != language.English {
		t.Error("nowy panel nie zaczyna po angielsku")
	}
	panel, _, _ := openLocked(t)
	if w := ask(panel, "GET", "/", "", nil); !strings.Contains(w.Body.String(), `<html lang="pl">`) {
		t.Error("panel nie jest po polsku mimo ustawienia")
	}
	session := logIn(t, panel, "admin")
	if w := ask(panel, "PUT", "/api/settings", strings.Replace(good, "{", `{"language":"en",`, 1), session); w.Code != 200 {
		t.Fatalf("status %d: %s", w.Code, w.Body)
	}
	for _, c := range []struct{ method, path, body, want string }{
		{"GET", "/", "", `<html lang="en">`},
		{"GET", "/en.json", "", `"Logowanie": "Sign in"`},
		{"POST", "/api/login", `{"name":"admin","password":"zle"}`, "Wrong name or password."},
		{"PUT", "/api/settings", `{"language":"en","server":"bramka","listen":"127.0.0.1:4100"}`, "Enter the full address"},
		{"POST", "/api/check/server", `{"url":""}`, "Enter an address first."},
	} {
		if w := ask(panel, c.method, c.path, c.body, session); !strings.Contains(w.Body.String(), c.want) {
			t.Errorf("%s %s: brak „%s” w %.200s", c.method, c.path, c.want, w.Body)
		}
	}
}

// Obca strona nie może zmienić adresu serwera, bo przejęłaby klucze dostępu.
func TestForeignPagesAreRefused(t *testing.T) {
	for name, header := range map[string]map[string]string{
		"inna strona":              {"Sec-Fetch-Site": "cross-site", "Origin": "https://zla.example"},
		"stara przeglądarka":       {"Origin": "https://zla.example"},
		"inny port tego komputera": {"Sec-Fetch-Site": "same-site", "Origin": "http://127.0.0.1:9999"},
		"podmieniona nazwa":        {"Host": "zla.example:4101", "Sec-Fetch-Site": "same-origin", "Origin": "http://zla.example:4101"},
	} {
		t.Run(name, func(t *testing.T) {
			panel, store := open(t)
			if w := ask(panel, "PUT", "/api/settings", good, header); w.Code != http.StatusForbidden {
				t.Errorf("status %d", w.Code)
			}
			if store.Get().Server != "" {
				t.Error("obca strona zmieniła ustawienia")
			}
		})
	}
	panel, _ := open(t)
	if w := ask(panel, "GET", "/api/settings", "", map[string]string{"Host": "zla.example:4101"}); w.Code != http.StatusForbidden {
		t.Errorf("odczyt pod obcą nazwą: status %d", w.Code)
	}
	if w := ask(panel, "PUT", "/api/settings", good, map[string]string{"Sec-Fetch-Site": "same-origin", "Origin": "http://127.0.0.1:4101"}); w.Code != 200 {
		t.Errorf("własna strona panelu: status %d", w.Code)
	}
}

func TestPagesAreServed(t *testing.T) {
	panel, _ := open(t)
	for path, kind := range map[string]string{"/": "text/html", "/app.js": "text/javascript", "/style.css": "text/css", "/icon.svg": "image/svg+xml", "/mark.webp": "image/webp"} {
		w := ask(panel, "GET", path, "", nil)
		if w.Code != 200 || !strings.HasPrefix(w.Header().Get("Content-Type"), kind) {
			t.Errorf("%s: status %d, typ %q", path, w.Code, w.Header().Get("Content-Type"))
		}
	}
}

func TestChecks(t *testing.T) {
	serve := func(path, body string) string {
		s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			switch r.URL.Path {
			case path:
				io.WriteString(w, body)
			case "/stary/v1/models":
				http.Redirect(w, r, "https://nowy.example/", http.StatusMovedPermanently)
			default:
				http.NotFound(w, r)
			}
		}))
		t.Cleanup(s.Close)
		return s.URL
	}
	gone := httptest.NewServer(http.NotFoundHandler())
	gone.Close()
	locked := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(http.StatusUnauthorized) }))
	t.Cleanup(locked.Close)

	for name, c := range map[string]struct {
		what, url, message string
		ok                 bool
		models             int
	}{
		"serwer":            {"server", serve("/v1/models", `{"data":[]}`), "Serwer działa", true, 0},
		"wymaga klucza":     {"server", locked.URL, "wymaga klucza", true, 0},
		"bez listy modeli":  {"server", serve("/inne", ""), "HTTP 404", false, 0},
		"przekierowanie":    {"server", serve("/inne", "") + "/stary", "https://nowy.example/", false, 0},
		"nic nie działa":    {"server", gone.URL, "nic nie działa", false, 0},
		"brak adresu":       {"server", "", "Najpierw wpisz adres", false, 0},
		"zły adres":         {"local", "bramka", "http://", false, 0},
		"lokalny":           {"local", serve("/v1/models", `{"data":[{"id":"qwen"},{"id":"bge-m3"}]}`) + "/v1", "modele: 2", true, 2},
		"lokalny bez listy": {"local", serve("/inne", ""), "nie podaje listy modeli", false, 0},
	} {
		t.Run(name, func(t *testing.T) {
			panel, _ := open(t)
			body, _ := json.Marshal(map[string]string{"url": c.url})
			w := ask(panel, "POST", "/api/check/"+c.what, string(body), nil)
			var got result
			if err := json.Unmarshal(w.Body.Bytes(), &got); err != nil {
				t.Fatal(err)
			}
			if got.OK != c.ok || !strings.Contains(got.Message, c.message) || len(got.Models) != c.models {
				t.Errorf("wynik %+v, oczekiwano %v i „%s”", got, c.ok, c.message)
			}
		})
	}
}
