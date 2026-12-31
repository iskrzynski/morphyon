package panel

import (
	"net/http"
	"testing"
)

func logIn(t *testing.T, panel http.Handler, password string) map[string]string {
	t.Helper()
	w := ask(panel, "POST", "/api/login", `{"name":"admin","password":"`+password+`"}`, nil)
	cookies := w.Result().Cookies()
	if w.Code != 200 || len(cookies) != 1 {
		t.Fatalf("logowanie: status %d, %s", w.Code, w.Body)
	}
	if c := cookies[0]; !c.HttpOnly || c.SameSite != http.SameSiteStrictMode {
		t.Errorf("ciasteczko bez zabezpieczeń: %v", c)
	}
	return map[string]string{"Cookie": cookies[0].Name + "=" + cookies[0].Value}
}

func TestNothingWithoutLogin(t *testing.T) {
	panel, store, _ := openLocked(t)
	for _, c := range [][2]string{{"GET", "/api/settings"}, {"PUT", "/api/settings"}, {"POST", "/api/check/server"}, {"GET", "/api/traffic"},
		{"GET", "/api/runs"}, {"GET", "/api/runs/1"}, {"PUT", "/api/password"}, {"POST", "/api/logout"}, {"GET", "/api/nieznane"}} {
		for name, header := range map[string]map[string]string{"bez ciasteczka": nil, "zmyślone": {"Cookie": "morpheon=abc"}, "puste": {"Cookie": "morpheon="}} {
			if w := ask(panel, c[0], c[1], good, header); w.Code != http.StatusUnauthorized {
				t.Errorf("%s %s (%s): status %d", c[0], c[1], name, w.Code)
			}
		}
	}
	if store.Get().Server != "" {
		t.Error("ustawienia zmienione bez logowania")
	}
	if w := ask(panel, "GET", "/", "", nil); w.Code != 200 {
		t.Errorf("strona logowania: status %d", w.Code)
	}
}

func TestLogin(t *testing.T) {
	panel, _, _ := openLocked(t)
	for _, body := range []string{`{"name":"admin","password":"zle"}`, `{"name":"inny","password":"admin"}`, `{}`} {
		if w := ask(panel, "POST", "/api/login", body, nil); w.Code != 400 || len(w.Result().Cookies()) != 0 {
			t.Errorf("%s: status %d", body, w.Code)
		}
	}
	session := logIn(t, panel, "admin")
	if w := ask(panel, "GET", "/api/runs", "", session); w.Code != 200 {
		t.Errorf("po zalogowaniu: status %d", w.Code)
	}
	ask(panel, "POST", "/api/logout", "", session)
	if w := ask(panel, "GET", "/api/runs", "", session); w.Code != http.StatusUnauthorized {
		t.Errorf("po wylogowaniu: status %d", w.Code)
	}
}

func TestPasswordChange(t *testing.T) {
	panel, _, _ := openLocked(t)
	other, session := logIn(t, panel, "admin"), logIn(t, panel, "admin")
	for _, body := range []string{`{"current":"zle","next":"dobre-haslo"}`, `{"current":"admin","next":"krótkie"}`} {
		if w := ask(panel, "PUT", "/api/password", body, session); w.Code != 400 {
			t.Errorf("%s: status %d", body, w.Code)
		}
	}
	w := ask(panel, "PUT", "/api/password", `{"current":"admin","next":"dobre-haslo"}`, session)
	if w.Code != 200 || len(w.Result().Cookies()) != 1 {
		t.Fatalf("zmiana hasła: status %d, %s", w.Code, w.Body)
	}
	if w := ask(panel, "GET", "/api/runs", "", other); w.Code != http.StatusUnauthorized {
		t.Errorf("druga przeglądarka nadal zalogowana: status %d", w.Code)
	}
	if w := ask(panel, "POST", "/api/login", `{"name":"admin","password":"admin"}`, nil); w.Code != 400 {
		t.Errorf("stare hasło: status %d", w.Code)
	}
	logIn(t, panel, "dobre-haslo")
}
