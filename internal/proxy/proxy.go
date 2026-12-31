// Package proxy przepuszcza ruch do serwera docelowego bez zmian i oddaje kopie rozmów do analizy.
package proxy

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log"
	"net/http"
	"net/http/httputil"
	"net/url"
	"sync"
	"sync/atomic"
	"time"
)

// Cancelled to opis zapytania, z którego zrezygnowało narzędzie, a nie serwer.
const Cancelled = "przerwane przez narzędzie"

// Exchange to zakończone zapytanie. Z nagłówków ma tylko numery sesji, bo w innych są klucze dostępu.
type Exchange struct {
	Start    time.Time
	Duration time.Duration
	Method   string
	Path     string
	Session  string // numer sesji Claude Code; inne narzędzia go nie wysyłają
	Agent    string // numer podagenta, pusty w głównej rozmowie
	Status   int
	Problem  string // pusty, gdy odpowiedź dotarła w całości

	Copied   bool // czy poniżej jest pełna kopia rozmowy
	Request  []byte
	Response []byte
	Encoding string // kompresja odpowiedzi, np. gzip

	held *atomic.Int64
}

// Release oddaje pamięć zajętą przez kopię. Trzeba je wywołać dla każdego odebranego Exchange.
func (ex *Exchange) Release() {
	if ex.held != nil { // nil, gdy Exchange nie pochodzi z proxy, np. w testach
		ex.held.Add(-int64(len(ex.Request) + len(ex.Response)))
	}
	ex.Copied, ex.Request, ex.Response = false, nil, nil
}

// Proxy przekazuje każde zapytanie pod bieżący adres serwera docelowego.
type Proxy struct {
	target    func() string
	wantsCopy func(method, path string) bool
	done      func(*Exchange)
	transport http.RoundTripper

	// Say tłumaczy komunikaty samego Morphyona. Można je podmienić przed pierwszym zapytaniem.
	Say func(polish string) string

	held    atomic.Int64 // pamięć zajęta przez kopie, które trwają lub czekają na analizę
	maxHeld int64
}

// New tworzy proxy. target podaje adres serwera docelowego, wantsCopy decyduje, czy zrobić kopię zapytania,
// a done odbiera zakończone zapytania i nie może blokować, bo wstrzymałoby ruch.
func New(target func() string, wantsCopy func(method, path string) bool, done func(*Exchange)) *Proxy {
	transport := http.DefaultTransport.(*http.Transport).Clone()
	transport.DisableCompression = true // inaczej Go samo prosi o gzip i rozpakowuje odpowiedź
	transport.MaxIdleConns = 0
	transport.MaxIdleConnsPerHost = 100
	return &Proxy{target: target, wantsCopy: wantsCopy, done: done, transport: transport, maxHeld: 256 << 20,
		Say: func(polish string) string { return polish }}
}

func (p *Proxy) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	// Domyślnie serwer Go zamyka zapytanie, gdy tylko zacznie wysyłać odpowiedź. Zapytanie może wtedy
	// jeszcze iść do serwera i przy dużym ruchu część odpowiedzi się urywa (TestManyToolsAtOnce).
	http.NewResponseController(w).EnableFullDuplex()

	ex := &Exchange{Start: time.Now(), Method: r.Method, Path: r.URL.Path, held: &p.held,
		Session: r.Header.Get("X-Claude-Code-Session-Id"), Agent: r.Header.Get("X-Claude-Code-Agent-Id")}
	var request, response *recorder
	if p.wantsCopy(r.Method, r.URL.Path) {
		request, response = &recorder{proxy: p}, &recorder{proxy: p}
	}
	var once sync.Once
	finish := func(status int, problem string) {
		once.Do(func() {
			ex.Status, ex.Problem, ex.Duration = status, problem, time.Since(ex.Start)
			if request != nil {
				ex.keep(request, response)
			}
			p.done(ex)
		})
	}

	target, err := url.Parse(p.target())
	if err != nil || target.Host == "" {
		finish(http.StatusServiceUnavailable, "brak adresu serwera")
		reply(w, http.StatusServiceUnavailable, p.Say("Morphyon nie ma jeszcze adresu serwera docelowego. Administrator ustawia go w panelu."))
		return
	}

	forward := httputil.ReverseProxy{
		Transport:     p.transport,
		FlushInterval: -1, // każdy fragment odpowiedzi idzie do narzędzia od razu
		Rewrite: func(pr *httputil.ProxyRequest) {
			pr.SetURL(target)
			// ReverseProxy usuwa nietypowe parametry i nagłówki wcześniejszych proxy. Przywracamy oryginał.
			pr.Out.URL.RawQuery = pr.In.URL.RawQuery
			for _, name := range []string{"Forwarded", "X-Forwarded-For", "X-Forwarded-Host", "X-Forwarded-Proto"} {
				if values, ok := pr.In.Header[name]; ok {
					pr.Out.Header[name] = values
				}
			}
			if pr.Out.Body != nil && request != nil {
				pr.Out.Body = &watched{ReadCloser: pr.Out.Body, copy: request}
			}
		},
		ModifyResponse: func(res *http.Response) error {
			// Wartość nil sprawia, że serwer Go nie dopisze tych nagłówków, gdy nie przysłał ich serwer.
			w.Header()["Date"], w.Header()["Content-Type"] = nil, nil
			if res.StatusCode == http.StatusSwitchingProtocols {
				finish(res.StatusCode, "") // dalej idzie WebSocket, którego nie podglądamy
				return nil
			}
			ex.Encoding = res.Header.Get("Content-Encoding")
			res.Body = &watched{ReadCloser: res.Body, copy: response, end: func(problem string) {
				finish(res.StatusCode, problem)
			}}
			return nil
		},
		ErrorHandler: func(w http.ResponseWriter, r *http.Request, err error) {
			problem := Cancelled
			if !errors.Is(err, context.Canceled) {
				problem = "serwer nie odpowiada"
				log.Printf("%s: %v", problem, err)
			}
			finish(http.StatusBadGateway, problem)
			reply(w, http.StatusBadGateway, p.Say("Morphyon nie może połączyć się z serwerem docelowym. Administrator sprawdzi adres w panelu."))
		},
	}
	forward.ServeHTTP(w, r)
}

// keep przenosi do ex obie kopie, a niepełne odrzuca.
func (ex *Exchange) keep(request, response *recorder) {
	req, fullRequest := request.take()
	res, fullResponse := response.take()
	if fullRequest && fullResponse {
		ex.Copied, ex.Request, ex.Response = true, req, res
		return
	}
	ex.held.Add(-int64(len(req) + len(res)))
}

// reply wysyła błąd samego Morphyona w postaci, którą rozumieją narzędzia Anthropic i OpenAI.
func reply(w http.ResponseWriter, status int, message string) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	json.NewEncoder(w).Encode(map[string]any{
		"type":  "error",
		"error": map[string]string{"type": "api_error", "message": message},
	})
}

// watched podgląda treść w trakcie przesyłania.
type watched struct {
	io.ReadCloser
	copy *recorder            // nil, gdy kopii nie robimy
	end  func(problem string) // nil dla zapytania; wywoływane po końcu odpowiedzi
}

func (b *watched) Read(p []byte) (int, error) {
	n, err := b.ReadCloser.Read(p)
	if b.copy != nil {
		b.copy.add(p[:n])
	}
	if err != nil && b.end != nil {
		switch {
		case err == io.EOF:
			b.end("")
		case errors.Is(err, context.Canceled):
			b.end(Cancelled)
		default:
			b.end("serwer przerwał odpowiedź")
		}
	}
	return n, err
}

func (b *watched) Close() error {
	if b.end != nil {
		b.end(Cancelled) // bez znaczenia, jeśli odpowiedź już się skończyła
	}
	return b.ReadCloser.Close()
}

// recorder zbiera przechodzące bajty. Gdy brakuje pamięci, porzuca kopię, a ruch idzie dalej.
// Zapytanie czyta inna gorutyna niż odpowiedź i może to robić jeszcze po jej końcu, stąd blokada.
type recorder struct {
	proxy  *Proxy
	mu     sync.Mutex
	data   []byte
	closed bool // kopia porzucona albo już oddana
}

func (c *recorder) add(p []byte) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.closed {
		return
	}
	size := int64(len(p))
	if c.proxy.held.Add(size) > c.proxy.maxHeld {
		c.proxy.held.Add(-size - int64(len(c.data)))
		c.data, c.closed = nil, true
		return
	}
	c.data = append(c.data, p...)
}

func (c *recorder) take() (data []byte, full bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	data, full = c.data, !c.closed
	c.data, c.closed = nil, true
	return data, full
}
