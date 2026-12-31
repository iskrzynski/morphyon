package traffic

import (
	"errors"
	"sync/atomic"
	"testing"
	"time"

	"morpheon/internal/proxy"
	"morpheon/internal/settings"
	"morpheon/internal/steps"
)

func conversation(body string) *proxy.Exchange {
	return &proxy.Exchange{Method: "POST", Path: "/v1/messages", Session: "s", Status: 200, Copied: true, Request: []byte(body)}
}

// working to rozmowa z jednym działaniem.
func working(model string) *proxy.Exchange {
	return conversation(`{"model":"` + model + `","messages":[
		{"role":"assistant","content":[{"type":"tool_use","id":"a","name":"Bash","input":{"command":"go test"}}]},
		{"role":"user","content":[{"type":"tool_result","tool_use_id":"a"}]}]}`)
}

func ignore(string, string, string, time.Time, []steps.Step) error { return nil }

func TestIsConversation(t *testing.T) {
	for path, want := range map[string]bool{
		"/v1/messages":              true,
		"/anthropic/v1/messages":    true,
		"/v1/chat/completions":      true,
		"/v1/responses":             true,
		"/v1/messages/count_tokens": false,
		"/v1/models":                false,
		"/v1/embeddings":            false,
	} {
		if got := IsConversation("POST", path); got != want {
			t.Errorf("%s: %v, oczekiwano %v", path, got, want)
		}
	}
	if IsConversation("HEAD", "/v1/messages") {
		t.Error("HEAD to nie rozmowa")
	}
}

func TestJudge(t *testing.T) {
	allowed := settings.Settings{Collect: true, SourceModels: []string{"claude-*"}, ExcludedProjects: []string{`C:\dev\bank`}}
	off := allowed
	off.Collect = false
	good := `{"model":"claude-opus-5-6","system":"C:\\dev\\sklep"}`

	for name, c := range map[string]struct {
		settings settings.Settings
		change   func(*proxy.Exchange)
		body     string
		skipped  string
	}{
		"nadaje się":          {allowed, nil, good, ""},
		"inny format":         {allowed, func(ex *proxy.Exchange) { ex.Path = "/v1/responses" }, good, "format jeszcze nieobsługiwany"},
		"inne narzędzie":      {allowed, func(ex *proxy.Exchange) { ex.Session = "" }, good, "brak numeru sesji"},
		"zbieranie wyłączone": {off, nil, good, "zbieranie wyłączone"},
		"inny model":          {allowed, nil, `{"model":"gpt-5"}`, "model spoza listy"},
		"wykluczony projekt":  {allowed, nil, `{"model":"claude-opus-5-6","system":"C:\\dev\\bank"}`, "wykluczony projekt"},
		"nie JSON":            {allowed, nil, `model=claude`, "nieczytelne zapytanie"},
		"błąd serwera":        {allowed, func(ex *proxy.Exchange) { ex.Status = 529 }, good, "brak pełnej odpowiedzi"},
		"urwana":              {allowed, func(ex *proxy.Exchange) { ex.Problem = "serwer przerwał odpowiedź" }, good, "brak pełnej odpowiedzi"},
		"bez kopii":           {allowed, func(ex *proxy.Exchange) { ex.Copied, ex.Request = false, nil }, good, "brak pamięci na kopię"},
		"lista modeli":        {allowed, func(ex *proxy.Exchange) { ex.Method, ex.Path = "GET", "/v1/models" }, "", "to nie rozmowa"},
	} {
		t.Run(name, func(t *testing.T) {
			ex := conversation(c.body)
			if c.change != nil {
				c.change(ex)
			}
			l := &Log{current: func() settings.Settings { return c.settings }}
			if _, skipped := l.judge(ex); skipped != c.skipped {
				t.Errorf("powód %q, oczekiwano %q", skipped, c.skipped)
			}
		})
	}
}

func eventually(t *testing.T, what string, ready func() bool) {
	t.Helper()
	for deadline := time.Now().Add(5 * time.Second); time.Now().Before(deadline); time.Sleep(time.Millisecond) {
		if ready() {
			return
		}
	}
	t.Fatalf("nie doczekano się: %s", what)
}

func TestSummaryCountsConversations(t *testing.T) {
	l := New(settings.Default, ignore)
	l.Add(working("pierwszy"))
	failed := conversation(`{"model":"drugi"}`)
	failed.Status = 429
	l.Add(failed)
	cancelled := conversation(`{"model":"trzeci"}`)
	cancelled.Problem = proxy.Cancelled
	l.Add(cancelled)
	l.Add(&proxy.Exchange{Method: "HEAD", Path: "/api/hello", Status: 404})

	eventually(t, "wszystkie wpisy", func() bool { return len(l.Summary().Entries) == 4 })
	s := l.Summary()
	if s.Conversations != 3 || s.Failed != 1 || s.Saved != 1 {
		t.Errorf("rozmowy %d, błędy %d, zapisane %d; oczekiwano 3, 1, 1", s.Conversations, s.Failed, s.Saved)
	}
	if s.Entries[0].Path != "/api/hello" || s.Entries[3].Model != "pierwszy" {
		t.Errorf("zła kolejność wpisów: %+v", s.Entries)
	}
}

func TestOnlyLatestEntriesAreKept(t *testing.T) {
	l := New(settings.Default, ignore)
	for range visible + 50 {
		l.record(conversation(`{}`), "", "")
	}
	if s := l.Summary(); len(s.Entries) != visible || s.Conversations != visible+50 {
		t.Errorf("wpisy %d, rozmowy %d", len(s.Entries), s.Conversations)
	}
}

func TestErrorInReviewDoesNotStopMorphyon(t *testing.T) {
	var calls atomic.Int32
	l := New(func() settings.Settings {
		if calls.Add(1) == 1 {
			panic("błąd w pierwszej rozmowie")
		}
		return settings.Default()
	}, ignore)
	l.Add(conversation(`{"model":"pierwszy"}`))
	l.Add(working("drugi"))
	eventually(t, "druga rozmowa", func() bool { return l.Summary().Saved == 1 })
}

func TestActionsAreSaved(t *testing.T) {
	var got []steps.Step
	var from string
	broken := false
	l := &Log{current: settings.Default, save: func(session, agent, model string, _ time.Time, list []steps.Step) error {
		if broken {
			return errors.New("dysk pełny")
		}
		from, got = session+"/"+agent+"/"+model, list
		return nil
	}}
	ex := working("claude")
	ex.Agent = "podagent"
	l.review(ex)
	if from != "s/podagent/claude" || len(got) != 1 || got[0].Detail != "go test" {
		t.Errorf("zapisano %+v z %s", got, from)
	}
	l.review(conversation(`{"model":"claude","messages":[{"role":"user","content":"hej"}]}`))
	broken = true
	l.review(working("claude"))
	entries := l.Summary().Entries
	if entries[0].Skipped != "błąd zapisu do bazy" || entries[1].Skipped != "bez działań" || entries[2].Skipped != "" {
		t.Errorf("wpisy: %+v", entries)
	}
}

func TestFullQueueDoesNotBlockTraffic(t *testing.T) {
	stuck := make(chan bool)
	l := New(func() settings.Settings { <-stuck; return settings.Default() }, ignore)
	finished := make(chan bool)
	go func() {
		for range waiting + 10 {
			l.Add(conversation(`{}`))
		}
		finished <- true
	}()
	select {
	case <-finished:
	case <-time.After(5 * time.Second):
		t.Fatal("pełna kolejka wstrzymała ruch")
	}
	if entries := l.Summary().Entries; len(entries) == 0 || entries[0].Skipped != "kolejka pełna" {
		t.Errorf("wpisy: %+v", entries)
	}
	close(stuck)
}
