package panel

import (
	"crypto/rand"
	"log"
	"net/http"
	"sync"
	"time"

	"morpheon/internal/database"
	"morpheon/internal/language"
)

const (
	cookieName  = "morpheon"
	loginLasts  = 12 * time.Hour
	minPassword = 8
)

// logins pamięta zalogowane przeglądarki. Ponowne uruchomienie Morphyona wylogowuje wszystkich.
type logins struct {
	db       *database.DB
	language func() language.Language

	checking sync.Mutex // hasła sprawdzamy po jednym, co spowalnia zgadywanie
	mu       sync.Mutex
	active   map[string]login // klucz to losowa wartość z ciasteczka
}

type login struct {
	name  string
	until time.Time
}

func (l *logins) start(w http.ResponseWriter, name string) {
	key := rand.Text()
	l.mu.Lock()
	for old, login := range l.active {
		if time.Now().After(login.until) {
			delete(l.active, old)
		}
	}
	l.active[key] = login{name, time.Now().Add(loginLasts)}
	l.mu.Unlock()
	http.SetCookie(w, &http.Cookie{Name: cookieName, Value: key, Path: "/", HttpOnly: true, SameSite: http.SameSiteStrictMode})
}

// who zwraca nazwę zalogowanego konta albo pusty tekst.
func (l *logins) who(r *http.Request) string {
	cookie, err := r.Cookie(cookieName)
	if err != nil {
		return ""
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	if login, ok := l.active[cookie.Value]; ok && time.Now().Before(login.until) {
		return login.name
	}
	return ""
}

// require wpuszcza dalej tylko zalogowanych.
func (l *logins) require(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if l.who(r) == "" {
			send(w, http.StatusUnauthorized, map[string]any{"message": l.language().Say("Zaloguj się.")})
			return
		}
		next.ServeHTTP(w, r)
	})
}

// check odpowiada błędem i zwraca false, gdy hasło jest złe.
func (l *logins) check(w http.ResponseWriter, name, password, wrong string) bool {
	l.checking.Lock()
	ok, err := l.db.CheckPassword(name, password)
	l.checking.Unlock()
	switch {
	case err != nil:
		log.Printf("nie udało się sprawdzić hasła: %v", err)
		send(w, http.StatusInternalServerError, map[string]any{"message": l.language().Say("Nie udało się odczytać bazy: %s", err)})
	case !ok:
		send(w, http.StatusBadRequest, map[string]any{"message": l.language().Say(wrong)})
	}
	return ok && err == nil
}

func (l *logins) logIn(w http.ResponseWriter, r *http.Request) {
	var given struct {
		Name     string `json:"name"`
		Password string `json:"password"`
	}
	if receive(w, r, l.language(), &given) && l.check(w, given.Name, given.Password, "Zła nazwa lub hasło.") {
		l.start(w, given.Name)
		send(w, http.StatusOK, map[string]any{})
	}
}

func (l *logins) logOut(w http.ResponseWriter, r *http.Request) {
	if cookie, err := r.Cookie(cookieName); err == nil {
		l.mu.Lock()
		delete(l.active, cookie.Value)
		l.mu.Unlock()
	}
	send(w, http.StatusOK, map[string]any{})
}

// changePassword wylogowuje pozostałe przeglądarki, bo ktoś mógł w nich użyć starego hasła.
func (l *logins) changePassword(w http.ResponseWriter, r *http.Request) {
	var given struct {
		Current string `json:"current"`
		Next    string `json:"next"`
	}
	if !receive(w, r, l.language(), &given) {
		return
	}
	name := l.who(r)
	if !l.check(w, name, given.Current, "Obecne hasło jest inne.") {
		return
	}
	if len([]rune(given.Next)) < minPassword {
		send(w, http.StatusBadRequest, map[string]any{"message": l.language().Say("Nowe hasło musi mieć co najmniej 8 znaków.")})
		return
	}
	if err := l.db.SetPassword(name, given.Next); err != nil {
		log.Printf("nie udało się zmienić hasła: %v", err)
		send(w, http.StatusInternalServerError, map[string]any{"message": l.language().Say("Nie udało się zapisać hasła: %s", err)})
		return
	}
	l.mu.Lock()
	clear(l.active)
	l.mu.Unlock()
	l.start(w, name)
	send(w, http.StatusOK, map[string]any{})
}
