// Package settings trzyma ustawienia Morphyona w jednym pliku JSON.
package settings

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"maps"
	"net"
	"net/url"
	"os"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"unicode"
	"unicode/utf8"

	"morpheon/internal/language"
)

// Settings to wszystko, co administrator ustawia w panelu.
type Settings struct {
	Language         language.Language `json:"language"`          // język panelu
	Server           string            `json:"server"`            // adres serwera docelowego, np. API dostawcy albo bramki
	Listen           string            `json:"listen"`            // adres, pod którym Morphyon przyjmuje zapytania
	Collect          bool              `json:"collect"`           // czy wybierać rozmowy do mapy decyzji
	SourceModels     []string          `json:"source_models"`     // wzory nazw modeli; pusta lista oznacza wszystkie
	ExcludedProjects []string          `json:"excluded_projects"` // foldery, których rozmowy pomijamy
	LocalURL         string            `json:"local_url"`         // adres lokalnego modelu
	LocalModel       string            `json:"local_model"`       // nazwa lokalnego modelu
}

// Default zwraca ustawienia sprzed pierwszej konfiguracji.
func Default() Settings {
	return Settings{
		Language:         language.English,
		Listen:           "127.0.0.1:4100",
		Collect:          true,
		SourceModels:     []string{},
		ExcludedProjects: []string{},
	}
}

// Errors opisuje błędne pola. Klucz to nazwa pola w JSON, wartość to komunikat dla administratora.
type Errors map[string]string

func (e Errors) Error() string {
	var b strings.Builder
	for _, field := range slices.Sorted(maps.Keys(e)) {
		fmt.Fprintf(&b, "%s: %s ", field, e[field])
	}
	return strings.TrimSpace(b.String())
}

// Clean porządkuje wpisane wartości i sprawdza, czy mają sens.
func (s Settings) Clean() (Settings, error) {
	errs := Errors{}
	note := func(field, problem string) {
		if problem != "" {
			errs[field] = s.Language.Say(problem)
		}
	}
	if s.Language == "" {
		s.Language = language.English
	}
	if !s.Language.Known() {
		note("language", "Wybierz polski albo angielski.")
	}

	var problem string
	s.Listen, problem = cleanListen(s.Listen)
	note("listen", problem)
	s.Server, problem = CleanURL(s.Server)
	if problem == "" && loops(s.Server, s.Listen) {
		problem = "To adres samego Morphyona. Wpisz adres serwera, do którego mają trafiać zapytania."
	}
	note("server", problem)
	s.LocalURL, problem = CleanURL(s.LocalURL)
	note("local_url", problem)
	s.LocalModel = strings.TrimSpace(s.LocalModel)

	s.SourceModels = cleanList(s.SourceModels)
	s.ExcludedProjects = cleanList(s.ExcludedProjects)
	for _, folder := range s.ExcludedProjects {
		if !strings.ContainsAny(folder, `/\`) {
			note("excluded_projects", s.Language.Say("Podaj pełną ścieżkę folderu zamiast „%s”.", folder))
		}
	}

	if len(errs) > 0 {
		return s, errs
	}
	return s, nil
}

// CleanURL sprawdza adres serwera i usuwa z końca „/” oraz „/v1”, które narzędzia dodają same.
// Drugi wynik to komunikat o błędzie, pusty, gdy adres jest dobry. Pusty adres jest dozwolony.
func CleanURL(raw string) (address, problem string) {
	address = strings.TrimRight(strings.TrimSpace(raw), "/")
	address = strings.TrimRight(strings.TrimSuffix(address, "/v1"), "/")
	if address == "" {
		return "", ""
	}
	u, err := url.Parse(address)
	switch {
	case err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Hostname() == "":
		return address, "Podaj pełny adres, zaczynając od http:// lub https://."
	case u.User != nil:
		return address, "Usuń z adresu login i hasło."
	case u.RawQuery != "" || u.Fragment != "":
		return address, "Usuń z adresu część po znaku ? lub #."
	}
	return address, ""
}

func cleanListen(raw string) (address, problem string) {
	address = strings.TrimSpace(raw)
	_, port, err := net.SplitHostPort(address)
	if n, convErr := strconv.Atoi(port); err != nil || convErr != nil || n < 1 || n > 65535 {
		return address, "Podaj adres i port, np. 127.0.0.1:4100."
	}
	return address, ""
}

// loops wykrywa adres serwera, który prowadzi z powrotem do Morphyona.
func loops(server, listen string) bool {
	u, err := url.Parse(server)
	if err != nil || server == "" {
		return false
	}
	host, port, err := net.SplitHostPort(listen)
	if err != nil {
		return false
	}
	target := u.Port()
	if target == "" {
		target = map[string]string{"http": "80", "https": "443"}[u.Scheme]
	}
	sameHost := strings.EqualFold(u.Hostname(), host) || (thisMachine(u.Hostname()) && thisMachine(host))
	return target == port && sameHost
}

func thisMachine(host string) bool {
	ip := net.ParseIP(host)
	return host == "" || strings.EqualFold(host, "localhost") || (ip != nil && (ip.IsLoopback() || ip.IsUnspecified()))
}

func cleanList(items []string) []string {
	out := []string{}
	for _, item := range items {
		if item = strings.TrimSpace(item); item != "" && !slices.Contains(out, item) {
			out = append(out, item)
		}
	}
	return out
}

// AllowsModel mówi, czy z odpowiedzi tego modelu wolno tworzyć mapę.
func (s Settings) AllowsModel(name string) bool {
	return len(s.SourceModels) == 0 || slices.ContainsFunc(s.SourceModels, func(pattern string) bool {
		return matches(strings.ToLower(pattern), strings.ToLower(name))
	})
}

// matches porównuje nazwę ze wzorem, w którym * zastępuje dowolny tekst.
func matches(pattern, name string) bool {
	first, rest, wildcard := strings.Cut(pattern, "*")
	if !wildcard {
		return pattern == name
	}
	if !strings.HasPrefix(name, first) {
		return false
	}
	name = name[len(first):]
	parts := strings.Split(rest, "*")
	last := len(parts) - 1
	for _, part := range parts[:last] {
		i := strings.Index(name, part)
		if i < 0 {
			return false
		}
		name = name[i+len(part):]
	}
	return strings.HasSuffix(name, parts[last])
}

// Excludes mówi, czy w rozmowie (treść zapytania w JSON) pojawia się folder wykluczonego projektu.
func (s Settings) Excludes(conversation []byte) bool {
	var folders []string
	for _, folder := range s.ExcludedProjects {
		folder = strings.TrimRight(unify(folder), "/")
		folders = append(folders, folder)
		if len(folder) > 1 && folder[1] == ':' { // C:\dev w Git Bash i WSL to /c/dev i /mnt/c/dev
			folders = append(folders, "/"+folder[:1]+folder[2:])
		}
	}
	if len(folders) == 0 {
		return false
	}

	dec := json.NewDecoder(bytes.NewReader(conversation))
	for {
		token, err := dec.Token()
		if err != nil {
			return !errors.Is(err, io.EOF) // nie da się sprawdzić, więc bezpieczniej pominąć
		}
		if text, ok := token.(string); ok {
			text = unify(text)
			if slices.ContainsFunc(folders, func(folder string) bool { return mentions(text, folder) }) {
				return true
			}
		}
	}
}

// unify sprowadza ścieżki do jednej postaci: małe litery i pojedyncze ukośniki.
// Odwrotny ukośnik bywa w rozmowach podwojony, gdy ścieżka jest częścią kodu lub JSON-a.
func unify(text string) string {
	var b strings.Builder
	b.Grow(len(text))
	slash := false
	for _, r := range strings.ToLower(text) {
		isSlash := r == '/' || r == '\\'
		if isSlash && !slash {
			b.WriteByte('/')
		} else if !isSlash {
			b.WriteRune(r)
		}
		slash = isSlash
	}
	return b.String()
}

// mentions szuka folderu w tekście, ale nie myli C:\dev\bank z C:\dev\bank2.
func mentions(text, folder string) bool {
	for {
		i := strings.Index(text, folder)
		if i < 0 {
			return false
		}
		text = text[i+len(folder):]
		next, _ := utf8.DecodeRuneInString(text)
		if text == "" || !(unicode.IsLetter(next) || unicode.IsDigit(next) || next == '-' || next == '_') {
			return true
		}
	}
}

// Store udostępnia bieżące ustawienia i zapisuje nowe na dysku.
type Store struct {
	path    string
	saving  sync.Mutex
	current atomic.Pointer[Settings]
}

// Open wczytuje ustawienia. Gdy pliku jeszcze nie ma, zaczyna od wartości domyślnych.
func Open(path string) (*Store, error) {
	s := Default()
	data, err := os.ReadFile(path)
	switch {
	case errors.Is(err, fs.ErrNotExist):
	case err != nil:
		return nil, err
	default:
		dec := json.NewDecoder(bytes.NewReader(data))
		dec.DisallowUnknownFields()
		if err := dec.Decode(&s); err != nil {
			return nil, fmt.Errorf("błąd w pliku %s: %w", path, err)
		}
		if s, err = s.Clean(); err != nil {
			return nil, fmt.Errorf("błąd w pliku %s: %w", path, err)
		}
	}
	store := &Store{path: path}
	store.current.Store(&s)
	return store, nil
}

// Get zwraca bieżące ustawienia. List w wyniku nie wolno zmieniać.
func (s *Store) Get() Settings { return *s.current.Load() }

// Save sprawdza ustawienia, zapisuje je i od razu zaczyna ich używać.
func (s *Store) Save(next Settings) (Settings, error) {
	next, err := next.Clean()
	if err != nil {
		return next, err
	}
	data, err := json.MarshalIndent(next, "", "  ")
	if err != nil {
		return next, err
	}
	s.saving.Lock()
	defer s.saving.Unlock()
	// Zapis przez plik tymczasowy: przerwany zapis nie zniszczy działających ustawień.
	temporary := s.path + ".tmp"
	if err := os.WriteFile(temporary, append(data, '\n'), 0o600); err != nil {
		return next, err
	}
	if err := os.Rename(temporary, s.path); err != nil {
		return next, err
	}
	s.current.Store(&next)
	return next, nil
}
