package language

import (
	"os"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"
)

func TestSay(t *testing.T) {
	for _, c := range []struct{ got, want string }{
		{Polish.Say("Serwer działa."), "Serwer działa."},
		{English.Say("Serwer działa."), "The server is running."},
		{English.Say("Nie ma serwera o nazwie %s.", "x"), "There is no server named x."},
		{English.Say("bez tłumaczenia 100%"), "bez tłumaczenia 100%"},
	} {
		if c.got != c.want {
			t.Errorf("„%s”, oczekiwano „%s”", c.got, c.want)
		}
	}
}

func TestTranslationsTakeTheSameValues(t *testing.T) {
	verbs := regexp.MustCompile(`%[a-z]`)
	for polish, text := range english {
		if !slices.Equal(verbs.FindAllString(polish, -1), verbs.FindAllString(text, -1)) {
			t.Errorf("inne wartości: „%s” i „%s”", polish, text)
		}
	}
}

// Każdy tekst, który widać w panelu, musi mieć tłumaczenie.
func TestEverythingIsTranslated(t *testing.T) {
	need := func(file, text string) {
		if _, ok := english[text]; !ok {
			t.Errorf("%s: brak tłumaczenia „%s”", file, text)
		}
	}
	read := func(file string) string {
		data, err := os.ReadFile(file)
		if err != nil {
			t.Fatal(err)
		}
		return strings.ReplaceAll(string(data), "\r\n", "\n")
	}

	const page = "../panel/static/index.html"
	html := regexp.MustCompile(`(?s)<!--.*?-->|<code[^>]*>.*?</code>|<option.*?</option>|<title>.*?</title>`).ReplaceAllString(read(page), "<>")
	for _, m := range regexp.MustCompile(`>([^<>]+)<|aria-label="([^"]+)"`).FindAllStringSubmatch(html, -1) {
		if text := strings.TrimSpace(m[1] + m[2]); regexp.MustCompile(`\pL`).MatchString(text) && text != "Morphyon" {
			need(page, text)
		}
	}
	const script = "../panel/static/app.js"
	for _, m := range regexp.MustCompile(`\bt\('([^']+)'`).FindAllStringSubmatch(read(script), -1) {
		need(script, m[1])
	}

	// W kodzie Go tekst dla użytkownika to każdy napis z polską literą, poza logami i błędami dla konsoli.
	literal := regexp.MustCompile(`"(?:[^"\\]|\\.)*"`)
	for _, file := range []string{"../panel/panel.go", "../panel/login.go", "../proxy/proxy.go", "../settings/settings.go", "../steps/steps.go", "../traffic/traffic.go"} {
		for line := range strings.Lines(read(file)) {
			if strings.Contains(line, "log.Printf(") || strings.Contains(line, "fmt.Errorf(") {
				continue
			}
			line, _, _ = strings.Cut(line, " // ")
			for _, quoted := range literal.FindAllString(line, -1) {
				text, err := strconv.Unquote(quoted)
				if err != nil {
					t.Fatal(err)
				}
				if strings.ContainsAny(text, "ąćęłńóśźżĄĆĘŁŃÓŚŹŻ") || strings.Contains(line, ".Say("+quoted) {
					need(file, text)
				}
			}
		}
	}
	// Napisy bez polskich liter, których powyższa zasada nie wychwyci.
	for _, text := range strings.Split("CZYTAJ SZUKAJ URUCHOM ZAPYTAJ INNE strona pliki konfiguracja dokument log kod test plik ok", " ") {
		need("działania", text)
	}
	for _, text := range []string{"to nie rozmowa", "nieczytelne zapytanie", "model spoza listy", "brak numeru sesji", "brak adresu serwera", "serwer nie odpowiada", "Najpierw wpisz adres."} {
		need("powody", text)
	}
}
