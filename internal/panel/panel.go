// Package panel to strona z przebiegami, ruchem i ustawieniami Morphyona, dostępna tylko na tym komputerze.
package panel

import (
	"bytes"
	"context"
	"crypto/tls"
	"embed"
	"encoding/json"
	"errors"
	"io"
	"io/fs"
	"log"
	"net"
	"net/http"
	"strconv"
	"strings"
	"syscall"
	"time"

	"morpheon/internal/database"
	"morpheon/internal/language"
	"morpheon/internal/settings"
	"morpheon/internal/traffic"
)

//go:embed static
var static embed.FS

// New tworzy panel. listening to adres, pod którym proxy działa teraz.
// Adres zmieniony w ustawieniach zacznie obowiązywać po ponownym uruchomieniu.
func New(store *settings.Store, requests *traffic.Log, db *database.DB, listening string) http.Handler {
	pages, err := fs.Sub(static, "static")
	if err != nil {
		panic(err) // pliki są wbudowane w program, więc to błąd w kodzie
	}
	page, err := fs.ReadFile(pages, "index.html")
	if err != nil {
		panic(err)
	}
	spoken := func() language.Language { return store.Get().Language }
	users := &logins{db: db, language: spoken, active: map[string]login{}}
	mux := http.NewServeMux() // wszystko tutaj wymaga zalogowania
	mux.HandleFunc("POST /api/logout", users.logOut)
	mux.HandleFunc("PUT /api/password", users.changePassword)
	mux.HandleFunc("GET /api/settings", func(w http.ResponseWriter, r *http.Request) {
		send(w, http.StatusOK, map[string]any{"settings": store.Get(), "listening": listening})
	})
	mux.HandleFunc("PUT /api/settings", func(w http.ResponseWriter, r *http.Request) {
		var next settings.Settings
		if !receive(w, r, spoken(), &next) {
			return
		}
		saved, err := store.Save(next)
		var wrong settings.Errors
		switch {
		case errors.As(err, &wrong):
			send(w, http.StatusBadRequest, map[string]any{"fields": wrong})
		case err != nil:
			log.Printf("nie udało się zapisać ustawień: %v", err)
			send(w, http.StatusInternalServerError, map[string]any{"message": spoken().Say("Nie udało się zapisać pliku ustawień: %s", err)})
		default:
			send(w, http.StatusOK, map[string]any{"settings": saved, "listening": listening})
		}
	})
	mux.HandleFunc("POST /api/check/{what}", func(w http.ResponseWriter, r *http.Request) {
		var question struct {
			URL string `json:"url"`
		}
		if !receive(w, r, spoken(), &question) {
			return
		}
		address, problem := settings.CleanURL(question.URL)
		if address == "" {
			problem = "Najpierw wpisz adres."
		}
		switch {
		case problem != "":
			send(w, http.StatusOK, result{Message: spoken().Say(problem)})
		case r.PathValue("what") == "server":
			send(w, http.StatusOK, checkServer(r.Context(), spoken(), address))
		case r.PathValue("what") == "local":
			send(w, http.StatusOK, checkLocal(r.Context(), spoken(), address))
		default:
			http.NotFound(w, r)
		}
	})
	mux.HandleFunc("GET /api/traffic", func(w http.ResponseWriter, r *http.Request) {
		send(w, http.StatusOK, requests.Summary())
	})
	mux.HandleFunc("GET /api/runs", func(w http.ResponseWriter, r *http.Request) {
		runs, err := db.Runs()
		sendFromDatabase(w, spoken(), runs, err)
	})
	mux.HandleFunc("GET /api/runs/{id}", func(w http.ResponseWriter, r *http.Request) {
		id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
		if err != nil {
			http.NotFound(w, r)
			return
		}
		list, err := db.Steps(id)
		sendFromDatabase(w, spoken(), list, err)
	})

	open := http.NewServeMux() // strona bez danych i samo logowanie
	open.Handle("/", http.FileServerFS(pages))
	open.HandleFunc("GET /{$}", func(w http.ResponseWriter, r *http.Request) {
		// Język musi być znany jeszcze przed zalogowaniem, dlatego jest od razu w stronie.
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.Write(bytes.Replace(page, []byte(`<html lang="pl">`), []byte(`<html lang="`+string(spoken())+`">`), 1))
	})
	open.HandleFunc("GET /en.json", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.Write(language.File)
	})
	open.HandleFunc("POST /api/login", users.logIn)
	open.Handle("/api/", users.require(mux))
	return protect(open, spoken)
}

// Local mówi, czy host oznacza wyłącznie ten komputer.
func Local(host string) bool {
	ip := net.ParseIP(host)
	return strings.EqualFold(host, "localhost") || (ip != nil && ip.IsLoopback())
}

// protect przyjmuje polecenia tylko od strony panelu. Inaczej obca strona otwarta w tej samej
// przeglądarce mogłaby podmienić adres serwera i przejąć klucze dostępu użytkowników.
func protect(next http.Handler, spoken func() language.Language) http.Handler {
	sameOrigin := http.NewCrossOriginProtection().Handler(next)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		host := r.Host
		if name, _, err := net.SplitHostPort(host); err == nil {
			host = name
		}
		if !Local(host) {
			http.Error(w, spoken().Say("Panel działa tylko pod adresem 127.0.0.1."), http.StatusForbidden)
			return
		}
		h := w.Header()
		h.Set("Content-Security-Policy", "default-src 'none'; script-src 'self'; style-src 'self'; img-src 'self'; "+
			"connect-src 'self'; base-uri 'none'; form-action 'none'; frame-ancestors 'none'")
		h.Set("X-Content-Type-Options", "nosniff")
		h.Set("Cache-Control", "no-store")
		sameOrigin.ServeHTTP(w, r)
	})
}

func receive(w http.ResponseWriter, r *http.Request, l language.Language, into any) bool {
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<20))
	dec.DisallowUnknownFields()
	if err := dec.Decode(into); err != nil {
		send(w, http.StatusBadRequest, map[string]any{"message": l.Say("Nieczytelne dane: %s", err)})
		return false
	}
	return true
}

func sendFromDatabase(w http.ResponseWriter, l language.Language, body any, err error) {
	if err != nil {
		log.Printf("nie udało się odczytać bazy: %v", err)
		send(w, http.StatusInternalServerError, map[string]any{"message": l.Say("Nie udało się odczytać bazy: %s", err)})
		return
	}
	send(w, http.StatusOK, body)
}

func send(w http.ResponseWriter, status int, body any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	json.NewEncoder(w).Encode(body)
}

// result to wynik sprawdzenia połączenia.
type result struct {
	OK      bool     `json:"ok"`
	Message string   `json:"message"`
	Models  []string `json:"models"`
}

var client = &http.Client{
	Timeout: 5 * time.Second,
	// Przekierowanie zgłaszamy, bo proxy też za nim nie pójdzie.
	CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
}

// checkServer pyta serwer docelowy o listę modeli, bez klucza. Żadnego modelu nie uruchamia.
func checkServer(ctx context.Context, l language.Language, address string) result {
	status, _, problem := get(ctx, l, address+"/v1/models")
	switch {
	case problem != "":
		return result{Message: problem}
	case status == http.StatusOK:
		return result{OK: true, Message: l.Say("Serwer działa.")}
	case status == http.StatusUnauthorized || status == http.StatusForbidden:
		return result{OK: true, Message: l.Say("Serwer działa i wymaga klucza. Klucz wysyła narzędzie, tutaj go nie wpisuj.")}
	}
	return result{Message: l.Say("Serwer odpowiada, ale na pytanie o listę modeli zwraca HTTP %d. Sprawdź, czy to właściwy adres.", status)}
}

// checkLocal pobiera listę modeli. Żadnego modelu nie uruchamia.
func checkLocal(ctx context.Context, l language.Language, address string) result {
	status, body, problem := get(ctx, l, address+"/v1/models")
	if problem != "" {
		return result{Message: problem}
	}
	var list struct {
		Data []struct {
			ID string `json:"id"`
		} `json:"data"`
	}
	if err := json.Unmarshal(body, &list); status != http.StatusOK || err != nil {
		return result{Message: l.Say("Serwer odpowiada, ale nie podaje listy modeli (HTTP %d).", status)}
	}
	models := []string{}
	for _, model := range list.Data {
		models = append(models, model.ID)
	}
	return result{OK: true, Message: l.Say("Serwer działa. Dostępne modele: %d.", len(models)), Models: models}
}

func get(ctx context.Context, l language.Language, address string) (status int, body []byte, problem string) {
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, address, nil)
	if err != nil {
		return 0, nil, explain(l, err)
	}
	response, err := client.Do(request)
	if err != nil {
		return 0, nil, explain(l, err)
	}
	defer response.Body.Close()
	if target := response.Header.Get("Location"); target != "" && response.StatusCode/100 == 3 {
		return 0, nil, l.Say("Serwer przekierowuje pod inny adres. Wpisz ten właściwy: %s", target)
	}
	body, err = io.ReadAll(io.LimitReader(response.Body, 1<<20))
	if err != nil {
		return 0, nil, explain(l, err)
	}
	return response.StatusCode, body, ""
}

// connectionRefused to kod błędu Windows; w Go jest tylko jego odpowiednik dla innych systemów.
const connectionRefused = syscall.Errno(10061)

// explain zamienia typowe błędy połączenia na zrozumiałe zdania.
func explain(l language.Language, err error) string {
	var unknownHost *net.DNSError
	var badCertificate *tls.CertificateVerificationError
	var timeout net.Error
	switch {
	case errors.As(err, &unknownHost):
		return l.Say("Nie ma serwera o nazwie %s.", unknownHost.Name)
	case errors.As(err, &badCertificate):
		return l.Say("Certyfikat tego serwera nie jest zaufany.")
	case errors.Is(err, syscall.ECONNREFUSED), errors.Is(err, connectionRefused):
		return l.Say("Pod tym adresem nic nie działa.")
	case errors.As(err, &timeout) && timeout.Timeout():
		return l.Say("Serwer nie odpowiedział w ciągu 5 sekund.")
	}
	return l.Say("Brak połączenia: %s", err)
}
