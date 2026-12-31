package proxy

import (
	"bufio"
	"bytes"
	"compress/gzip"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"maps"
	"net"
	"net/http"
	"net/http/httptest"
	"reflect"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"
)

// start stawia Morphyona przed udawanym serwerem docelowym.
func start(t testing.TB, server http.HandlerFunc) (front, back string, done chan *Exchange, p *Proxy) {
	t.Helper()
	upstream := httptest.NewServer(server)
	t.Cleanup(upstream.Close)
	done = make(chan *Exchange, 1000)
	p = New(func() string { return upstream.URL }, func(string, string) bool { return true }, func(ex *Exchange) { done <- ex })
	morpheon := httptest.NewServer(p)
	t.Cleanup(morpheon.Close)
	return morpheon.URL, upstream.URL, done, p
}

func wait[T any](t testing.TB, what string, ch <-chan T) T {
	t.Helper()
	select {
	case v := <-ch:
		return v
	case <-time.After(5 * time.Second):
		t.Fatalf("nie doczekano się: %s", what)
		panic("")
	}
}

// raw wysyła gołe bajty i zwraca gołą odpowiedź, więc klient Go niczego tu nie dopisuje.
func raw(t *testing.T, address, request string) string {
	t.Helper()
	conn, err := net.Dial("tcp", strings.TrimPrefix(address, "http://"))
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	conn.SetDeadline(time.Now().Add(5 * time.Second))
	io.WriteString(conn, request)
	answer, err := io.ReadAll(conn)
	if err != nil {
		t.Fatal(err)
	}
	return string(answer)
}

// sameOrder układa nagłówki alfabetycznie, bo ich kolejność w HTTP nie ma znaczenia.
func sameOrder(answer string) string {
	head, body, _ := strings.Cut(answer, "\r\n\r\n")
	lines := strings.Split(head, "\r\n")
	slices.Sort(lines[1:])
	return strings.Join(lines, "\r\n") + "\r\n\r\n" + body
}

// echo odsyła zapytanie. Najpierw czyta je w całości, bo serwer Go po rozpoczęciu odpowiedzi przestaje czytać.
func echo(w http.ResponseWriter, r *http.Request) {
	body, _ := io.ReadAll(r.Body)
	w.Header().Set("Content-Type", "text/event-stream")
	w.Write(body)
}

func TestRequestReachesServerUnchanged(t *testing.T) {
	type seen struct {
		uri, body string
		header    http.Header
	}
	got := make(chan seen, 1)
	front, _, _, _ := start(t, func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		got <- seen{r.RequestURI, string(body), r.Header}
	})

	body := `{"model":"claude-opus-5-6",  "messages":[{"role":"user","content":"zażółć \u0142 <&>"}]}` + "\n"
	uri := "/model/a%2Fb/v1/messages?beta=true&x=1;2&%zz"
	raw(t, front, "POST "+uri+" HTTP/1.1\r\n"+
		"Host: morpheon\r\n"+
		"anthropic-version: 2023-06-01\r\n"+
		"anthropic-beta: pierwsza,druga\r\n"+
		"x-api-key: klucz\r\n"+
		"Authorization: Bearer token\r\n"+
		"X-Forwarded-For: 10.0.0.7\r\n"+
		"x-claude-code-session-id: sesja\r\n"+
		"Content-Length: "+fmt.Sprint(len(body))+"\r\n"+
		"Connection: close\r\n\r\n"+body)

	r := wait(t, "zapytanie na serwerze", got)
	if r.uri != uri {
		t.Errorf("adres %q, oczekiwano %q", r.uri, uri)
	}
	if r.body != body {
		t.Errorf("treść %q, oczekiwano %q", r.body, body)
	}
	want := http.Header{
		"Anthropic-Version":        {"2023-06-01"},
		"Anthropic-Beta":           {"pierwsza,druga"},
		"X-Api-Key":                {"klucz"},
		"Authorization":            {"Bearer token"},
		"X-Forwarded-For":          {"10.0.0.7"},
		"X-Claude-Code-Session-Id": {"sesja"},
		"Content-Length":           {fmt.Sprint(len(body))},
	}
	if !reflect.DeepEqual(r.header, want) {
		t.Errorf("nagłówki\n%v\noczekiwano\n%v", r.header, want)
	}
}

// Odpowiedź przez Morphyona musi być taka sama jak odpowiedź prosto z serwera, łącznie z kompletem nagłówków.
func TestResponseReachesToolUnchanged(t *testing.T) {
	var packed bytes.Buffer
	zip := gzip.NewWriter(&packed)
	io.WriteString(zip, `{"ok":true}`)
	zip.Close()

	for name, c := range map[string]struct {
		status int
		header http.Header
		body   string
	}{
		"zwykła": {200, http.Header{"Content-Type": {"application/json"}, "Request-Id": {"req_1"}}, `{"content": [ ]}`},
		"limit": {429, http.Header{"Content-Type": {"application/json"}, "Retry-After": {"17"}, "X-Should-Retry": {"true"},
			"Anthropic-Ratelimit-Unified-Status": {"rejected"}}, `{"type":"error","error":{"type":"rate_limit_error"}}`},
		"błąd zapytania":      {400, http.Header{"Content-Type": {"application/json"}}, `{"error":{"message":"bound to a different conversation"}}`},
		"przeciążenie":        {529, http.Header{"X-Should-Retry": {"false"}, "Content-Type": {"text/plain"}}, "Overloaded\n"},
		"spakowana":           {200, http.Header{"Content-Encoding": {"gzip"}, "Content-Type": {"application/json"}}, packed.String()},
		"strumień Bedrock":    {200, http.Header{"Content-Type": {"application/vnd.amazon.eventstream"}}, "\x00\x00\x00\x8b\xff\x00"},
		"bez typu treści":     {200, http.Header{"Content-Type": nil}, "<html>"},
		"przekierowanie":      {307, http.Header{"Location": {"https://inny.example/v1/models"}, "Content-Type": {"text/plain"}}, "dalej"},
		"powtórzony nagłówek": {200, http.Header{"Set-Cookie": {"a=1", "b=2"}, "Content-Type": {"text/plain"}}, "ok"},
		"bez treści":          {204, http.Header{}, ""},
	} {
		for _, method := range []string{"POST", "HEAD"} {
			t.Run(name+" "+method, func(t *testing.T) {
				front, back, _, _ := start(t, func(w http.ResponseWriter, r *http.Request) {
					w.Header()["Date"] = nil
					maps.Copy(w.Header(), c.header)
					w.WriteHeader(c.status)
					io.WriteString(w, c.body)
				})
				request := method + " /v1/messages HTTP/1.1\r\nHost: x\r\nContent-Length: 0\r\nConnection: close\r\n\r\n"
				direct, through := sameOrder(raw(t, back, request)), sameOrder(raw(t, front, request))
				if direct != through {
					t.Errorf("prosto z serwera:\n%q\nprzez Morphyona:\n%q", direct, through)
				}
			})
		}
	}
}

func TestStreamIsNotBuffered(t *testing.T) {
	events := []string{
		"event: message_start\ndata: {}\n\n",
		"event: ping\ndata: {\"type\": \"ping\"}\n\n",
		"event: message_stop\ndata: {}\n\n",
	}
	received := make(chan bool)
	front, _, _, _ := start(t, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		for _, event := range events {
			io.WriteString(w, event)
			w.(http.Flusher).Flush()
			select {
			case <-received: // następne zdarzenie dopiero, gdy poprzednie dotarło do narzędzia
			case <-time.After(5 * time.Second):
				return
			}
		}
	})
	res, err := http.Post(front+"/v1/messages?beta=true", "application/json", strings.NewReader(`{"stream":true}`))
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	for _, event := range events {
		got := make([]byte, len(event))
		if _, err := io.ReadFull(res.Body, got); err != nil || string(got) != event {
			t.Fatalf("dotarło %q (%v), oczekiwano %q", got, err, event)
		}
		received <- true
	}
}

// Urwana odpowiedź nie może wyglądać na zakończoną, bo narzędzie nie ponowiłoby zapytania.
func TestCutResponseStaysCut(t *testing.T) {
	front, _, done, _ := start(t, func(w http.ResponseWriter, r *http.Request) {
		io.WriteString(w, "event: message_start\n\n")
		w.(http.Flusher).Flush()
		panic(http.ErrAbortHandler)
	})
	res, err := http.Post(front+"/v1/messages", "application/json", strings.NewReader("{}"))
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	if _, err := io.ReadAll(res.Body); err == nil {
		t.Error("narzędzie nie zauważyło, że odpowiedź się urwała")
	}
	if ex := wait(t, "opis zapytania", done); ex.Problem != "serwer przerwał odpowiedź" {
		t.Errorf("problem: %q", ex.Problem)
	}
}

func TestToolDisconnectStopsServer(t *testing.T) {
	stopped := make(chan bool, 1)
	front, _, done, _ := start(t, func(w http.ResponseWriter, r *http.Request) {
		io.ReadAll(r.Body)
		io.WriteString(w, "event: message_start\n\n")
		w.(http.Flusher).Flush()
		<-r.Context().Done()
		stopped <- true
	})
	ctx, cancel := context.WithCancel(context.Background())
	req, _ := http.NewRequestWithContext(ctx, "POST", front+"/v1/messages", strings.NewReader("{}"))
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	res.Body.Read(make([]byte, 5))
	cancel()
	res.Body.Close()
	wait(t, "przerwanie na serwerze", stopped)
	if ex := wait(t, "opis zapytania", done); ex.Problem != Cancelled {
		t.Errorf("problem: %q", ex.Problem)
	}
}

func TestCopyIsExactAndMemoryIsReturned(t *testing.T) {
	answer := strings.Repeat("odpowiedź ", 10_000)
	front, _, done, p := start(t, func(w http.ResponseWriter, r *http.Request) {
		io.ReadAll(r.Body)
		w.WriteHeader(201)
		io.WriteString(w, answer)
	})
	question := strings.Repeat("pytanie ", 50_000)
	res, err := http.Post(front+"/v1/messages?beta=true", "application/json", strings.NewReader(question))
	if err != nil {
		t.Fatal(err)
	}
	io.Copy(io.Discard, res.Body)
	res.Body.Close()

	ex := wait(t, "opis zapytania", done)
	if !ex.Copied || string(ex.Request) != question || string(ex.Response) != answer {
		t.Errorf("kopia różni się od ruchu (pełna: %v, %d i %d bajtów)", ex.Copied, len(ex.Request), len(ex.Response))
	}
	if ex.Method != "POST" || ex.Path != "/v1/messages" || ex.Status != 201 || ex.Problem != "" {
		t.Errorf("zły opis: %s %s %d %q", ex.Method, ex.Path, ex.Status, ex.Problem)
	}
	if held := p.held.Load(); held != int64(len(question)+len(answer)) {
		t.Errorf("policzona pamięć: %d", held)
	}
	ex.Release()
	if held := p.held.Load(); held != 0 {
		t.Errorf("po oddaniu zostało %d bajtów", held)
	}
}

func TestFullMemoryDropsCopyNotTraffic(t *testing.T) {
	front, _, done, p := start(t, echo)
	p.maxHeld = 50_000 // część kopii się zmieści, a całość nie
	sent := strings.Repeat("x", 100_000)
	res, err := http.Post(front+"/v1/messages", "application/json", strings.NewReader(sent))
	if err != nil {
		t.Fatal(err)
	}
	got, _ := io.ReadAll(res.Body)
	res.Body.Close()
	if string(got) != sent {
		t.Errorf("dotarło %d bajtów z %d", len(got), len(sent))
	}
	if ex := wait(t, "opis zapytania", done); ex.Copied || ex.Problem != "" {
		t.Errorf("kopia: %v, problem: %q", ex.Copied, ex.Problem)
	}
	if held := p.held.Load(); held != 0 {
		t.Errorf("w pamięci zostało %d bajtów", held)
	}
}

func TestMorphyonErrorsAreReadableForTools(t *testing.T) {
	gone := httptest.NewServer(http.NotFoundHandler())
	gone.Close()
	for name, c := range map[string]struct {
		target string
		status int
	}{
		"serwer nie działa": {gone.URL, http.StatusBadGateway},
		"brak adresu":       {"", http.StatusServiceUnavailable},
	} {
		t.Run(name, func(t *testing.T) {
			done := make(chan *Exchange, 1)
			morpheon := httptest.NewServer(New(func() string { return c.target },
				func(string, string) bool { return true }, func(ex *Exchange) { done <- ex }))
			defer morpheon.Close()
			res, err := http.Post(morpheon.URL+"/v1/messages", "application/json", strings.NewReader("{}"))
			if err != nil {
				t.Fatal(err)
			}
			defer res.Body.Close()
			var body struct {
				Type  string
				Error struct{ Type, Message string }
			}
			if err := json.NewDecoder(res.Body).Decode(&body); err != nil {
				t.Fatal(err)
			}
			if res.StatusCode != c.status || body.Type != "error" || body.Error.Message == "" {
				t.Errorf("status %d, treść %+v", res.StatusCode, body)
			}
			if ex := wait(t, "opis zapytania", done); ex.Problem == "" || ex.Status != c.status {
				t.Errorf("opis: %d %q", ex.Status, ex.Problem)
			}
		})
	}
}

func TestWebSocketPassesThrough(t *testing.T) {
	front, _, _, _ := start(t, func(w http.ResponseWriter, r *http.Request) {
		conn, rw, err := w.(http.Hijacker).Hijack()
		if err != nil {
			return
		}
		defer conn.Close()
		io.WriteString(conn, "HTTP/1.1 101 Switching Protocols\r\nConnection: Upgrade\r\nUpgrade: websocket\r\n\r\n")
		line, _ := rw.ReadString('\n')
		io.WriteString(conn, "echo "+line)
	})
	conn, err := net.Dial("tcp", strings.TrimPrefix(front, "http://"))
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	conn.SetDeadline(time.Now().Add(5 * time.Second))
	io.WriteString(conn, "GET /v1/realtime HTTP/1.1\r\nHost: x\r\nConnection: Upgrade\r\nUpgrade: websocket\r\n\r\n")
	in := bufio.NewReader(conn)
	res, err := http.ReadResponse(in, nil)
	if err != nil || res.StatusCode != 101 {
		t.Fatalf("odpowiedź %v, błąd %v", res, err)
	}
	io.WriteString(conn, "cześć\n")
	if line, err := in.ReadString('\n'); line != "echo cześć\n" {
		t.Errorf("wróciło %q (%v)", line, err)
	}
}

func TestManyToolsAtOnce(t *testing.T) {
	front, _, done, p := start(t, echo)
	const tools, questions = 100, 20
	// Każde narzędzie trzyma swoje połączenie, inaczej test wyczerpałby porty komputera.
	client := &http.Client{Transport: &http.Transport{MaxIdleConnsPerHost: tools}}
	defer client.CloseIdleConnections()
	var all sync.WaitGroup
	for i := range tools {
		all.Go(func() {
			sent := strings.Repeat(fmt.Sprintf("narzędzie %d ", i), 2_000)
			for range questions {
				res, err := client.Post(front+"/v1/messages", "application/json", strings.NewReader(sent))
				if err != nil {
					t.Error(err)
					return
				}
				got, err := io.ReadAll(res.Body)
				res.Body.Close()
				if err != nil || string(got) != sent {
					t.Errorf("narzędzie %d dostało %d bajtów z %d (%v)", i, len(got), len(sent), err)
				}
				ex := wait(t, "opis zapytania", done)
				if ex.Problem == "" && (!ex.Copied || !bytes.Equal(ex.Request, ex.Response)) {
					t.Error("kopia pomieszała rozmowy")
				}
				ex.Release()
			}
		})
	}
	all.Wait()
	if held := p.held.Load(); held != 0 {
		t.Errorf("w pamięci zostało %d bajtów", held)
	}
}

// go test -bench . ./internal/proxy pokazuje, ile czasu dodaje Morphyon przy rozmowie o wielkości 1 MB.
func BenchmarkDelay(b *testing.B) {
	front, back, done, _ := start(b, func(w http.ResponseWriter, r *http.Request) {
		io.Copy(io.Discard, r.Body)
		io.WriteString(w, `{"ok":true}`)
	})
	go func() {
		for ex := range done {
			ex.Release()
		}
	}()
	body := bytes.Repeat([]byte("x"), 1<<20)
	for name, address := range map[string]string{"prosto": back, "przez Morphyona": front} {
		b.Run(name, func(b *testing.B) {
			for b.Loop() {
				res, err := http.Post(address+"/v1/messages", "application/json", bytes.NewReader(body))
				if err != nil {
					b.Fatal(err)
				}
				io.Copy(io.Discard, res.Body)
				res.Body.Close()
			}
		})
	}
}
