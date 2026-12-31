// Package traffic przegląda w tle kopie rozmów i oddaje do zapisu działania modelu. Treści nie zapisuje.
package traffic

import (
	"encoding/json"
	"log"
	"net/http"
	"strings"
	"sync"
	"time"

	"morpheon/internal/proxy"
	"morpheon/internal/settings"
	"morpheon/internal/steps"
)

const (
	waiting = 256 // tyle zapytań może czekać na przejrzenie
	visible = 100 // tyle ostatnich zapytań widać w panelu
)

// Entry opisuje jedno zapytanie w panelu.
type Entry struct {
	Time    time.Time `json:"time"`
	Method  string    `json:"method"`
	Path    string    `json:"path"`
	Model   string    `json:"model"`
	Status  int       `json:"status"`
	Problem string    `json:"problem"` // pusty, gdy odpowiedź dotarła w całości
	Millis  int64     `json:"ms"`
	Skipped string    `json:"skipped"` // dlaczego nic nie zapisano; pusty, gdy zapisano
}

// Summary to stan od uruchomienia Morphyona.
type Summary struct {
	Conversations int     `json:"conversations"`
	Failed        int     `json:"failed"` // rozmowy zakończone błędem
	Saved         int     `json:"saved"`  // rozmowy, z których działania są w bazie
	Entries       []Entry `json:"entries"`
}

// Save zapisuje działania z jednej sesji.
type Save func(session, agent, model string, at time.Time, list []steps.Step) error

// Log odbiera od proxy zakończone zapytania.
type Log struct {
	current func() settings.Settings
	save    Save
	queue   chan *proxy.Exchange

	mu    sync.Mutex
	state Summary
}

// New zaczyna przeglądać zapytania według bieżących ustawień.
func New(current func() settings.Settings, save Save) *Log {
	l := &Log{current: current, save: save, queue: make(chan *proxy.Exchange, waiting), state: Summary{Entries: []Entry{}}}
	go func() {
		for ex := range l.queue {
			l.review(ex)
		}
	}()
	return l
}

// IsConversation rozpoznaje rozmowę po adresie: format Anthropic, OpenAI Chat i OpenAI Responses.
func IsConversation(method, path string) bool {
	return method == http.MethodPost && (strings.HasSuffix(path, "/messages") ||
		strings.HasSuffix(path, "/chat/completions") || strings.HasSuffix(path, "/responses"))
}

// Add nigdy nie blokuje. Gdy przeglądanie nie nadąża, rozmowa przepada, a ruch idzie dalej.
func (l *Log) Add(ex *proxy.Exchange) {
	select {
	case l.queue <- ex:
	default:
		l.record(ex, "", "kolejka pełna")
		ex.Release()
	}
}

// Summary zwraca liczniki i ostatnie zapytania, od najnowszego.
func (l *Log) Summary() Summary {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.state
}

func (l *Log) review(ex *proxy.Exchange) {
	defer ex.Release()
	defer func() {
		if problem := recover(); problem != nil { // błąd przeglądania nie może zatrzymać proxy
			log.Printf("nie udało się przejrzeć rozmowy: %v", problem)
		}
	}()
	model, skipped := l.judge(ex)
	if skipped == "" {
		skipped = l.keep(ex, model)
	}
	l.record(ex, model, skipped)
}

// keep zapisuje działania z rozmowy. Zwraca powód, jeśli nic nie zapisano.
func (l *Log) keep(ex *proxy.Exchange, model string) (skipped string) {
	list, err := steps.Extract(ex.Request)
	switch {
	case err != nil:
		return "nieczytelne zapytanie"
	case len(list) == 0:
		return "bez działań"
	}
	if err := l.save(ex.Session, ex.Agent, model, ex.Start, list); err != nil {
		log.Printf("nie udało się zapisać działań: %v", err)
		return "błąd zapisu do bazy"
	}
	return ""
}

// judge odczytuje nazwę modelu i mówi, dlaczego rozmowę trzeba pominąć. Pusty powód oznacza, że nie trzeba.
func (l *Log) judge(ex *proxy.Exchange) (model, skipped string) {
	if !IsConversation(ex.Method, ex.Path) {
		return "", "to nie rozmowa"
	}
	var request struct {
		Model string `json:"model"`
	}
	err := json.Unmarshal(ex.Request, &request)
	s := l.current()
	switch {
	case !s.Collect:
		skipped = "zbieranie wyłączone"
	case ex.Problem != "" || ex.Status != http.StatusOK:
		skipped = "brak pełnej odpowiedzi"
	case !ex.Copied:
		skipped = "brak pamięci na kopię"
	case err != nil:
		skipped = "nieczytelne zapytanie"
	case !s.AllowsModel(request.Model):
		skipped = "model spoza listy"
	case s.Excludes(ex.Request):
		skipped = "wykluczony projekt"
	case !strings.HasSuffix(ex.Path, "/messages"):
		skipped = "format jeszcze nieobsługiwany"
	case ex.Session == "":
		skipped = "brak numeru sesji"
	}
	return request.Model, skipped
}

func (l *Log) record(ex *proxy.Exchange, model, skipped string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if IsConversation(ex.Method, ex.Path) {
		l.state.Conversations++
		if ex.Problem != proxy.Cancelled && (ex.Problem != "" || ex.Status >= 400) {
			l.state.Failed++
		}
	}
	if skipped == "" {
		l.state.Saved++
	}
	// Nowa lista za każdym razem, więc wynik Summary można bezpiecznie czytać bez blokady.
	older := l.state.Entries[:min(len(l.state.Entries), visible-1)]
	l.state.Entries = append([]Entry{{
		Time:    ex.Start,
		Method:  ex.Method,
		Path:    ex.Path,
		Model:   model,
		Status:  ex.Status,
		Problem: ex.Problem,
		Millis:  ex.Duration.Milliseconds(),
		Skipped: skipped,
	}}, older...)
}
