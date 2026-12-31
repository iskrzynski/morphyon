package steps

import (
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"testing"
)

func TestExtract(t *testing.T) {
	got, err := Extract([]byte(`{"messages":[
		{"role":"user","content":"napraw testy"},
		{"role":"assistant","content":[
			{"type":"text","text":"Sprawdzam."},
			{"type":"tool_use","id":"a","name":"Bash","input":{"command":"cd sklep && go test ./..."}},
			{"type":"tool_use","id":"b","name":"Read","input":{"file_path":"C:\\dev\\sklep\\app.yaml"}}]},
		{"role":"user","content":[
			{"type":"tool_result","tool_use_id":"b","content":"port: 1"},
			{"type":"tool_result","tool_use_id":"a","is_error":true,"content":[{"type":"text","text":"FAIL"}]},
			{"type":"tool_result","tool_use_id":"nieznany","content":""}]},
		{"role":"assistant","content":[{"type":"tool_use","id":"c","name":"Edit","input":{"file_path":"x.go"}}]}]}`))
	want := []Step{
		{ID: "b", Action: Read, Detail: "konfiguracja"},
		{ID: "a", Action: Run, Detail: "go test", Failed: true},
	}
	if err != nil || !slices.Equal(got, want) {
		t.Errorf("kroki %+v (%v), oczekiwano %+v", got, err, want)
	}
}

func TestDescribe(t *testing.T) {
	for _, c := range []struct{ tool, input, want string }{
		{"Read", `{"file_path":"/dev/koszyk_test.go"}`, "CZYTAJ test"},
		{"Read", `{"file_path":"/dev/latest.json"}`, "CZYTAJ konfiguracja"},
		{"Read", `{"file_path":"/dev/Makefile"}`, "CZYTAJ plik"},
		{"Write", `{"file_path":"README.md"}`, "ZMIEŃ dokument"},
		{"NotebookEdit", `{"notebook_path":"a.ipynb"}`, "ZMIEŃ kod"},
		{"Grep", `{"pattern":"haslo"}`, "SZUKAJ pliki"},
		{"AskUserQuestion", `{}`, "ZAPYTAJ "},
		{"mcp__firma__klienci", `{"file_path":"x.go"}`, "INNE "},
		{"Bash", `{"command":"FOO=bar ./gradlew.bat clean test"}`, "URUCHOM gradlew clean"},
		{"Bash", `{"command":"git -C C:/dev/bank status"}`, "URUCHOM git status"},
		{"Bash", `{"command":"git commit -m \"go test; rm\""}`, "URUCHOM git commit"},
		{"Bash", `{"command":"npm run wdroz-bank"}`, "URUCHOM npm run"},
		{"Bash", `{"command":"grep -rn haslo . | head"}`, "SZUKAJ grep"},
		{"Bash", `{"command":"cat > a.go <<'EOF'\npackage a\nEOF"}`, "ZMIEŃ cat"},
		{"Bash", `{"command":"sed -i s/a/b/ x"}`, "ZMIEŃ sed"},
		{"Bash", `{"command":"sed -n 1,5p x"}`, "CZYTAJ sed"},
		{"Bash", `{"command":"./wdroz-bank.sh --haslo=tajne"}`, "URUCHOM "},
		{"Bash", `{"command":""}`, "URUCHOM "},
		{"PowerShell", `{"command":"Get-Content C:\\dev\\x"}`, "CZYTAJ get-content"},
		{"Bash", `"nieczytelne"`, "URUCHOM "},
	} {
		if action, detail := describe(c.tool, json.RawMessage(c.input)); action+" "+detail != c.want {
			t.Errorf("%s %s: „%s %s”, oczekiwano „%s”", c.tool, c.input, action, detail, c.want)
		}
	}
}

// Cokolwiek jest w rozmowie, dalej przechodzą tylko słowa z list.
func TestNothingFromConversationLeaks(t *testing.T) {
	const secret = "TAJNE"
	var messages []string
	for i, tool := range []string{"Read", "Write", "Edit", "NotebookEdit", "Bash", "PowerShell", "Grep", "WebFetch", secret} {
		for j, value := range []string{secret, secret + ".go", "x." + secret, "go " + secret, "git status " + secret, secret + " && npm run " + secret, "cat " + secret} {
			value, _ := json.Marshal(value)
			id := fmt.Sprintf("%d-%d", i, j)
			messages = append(messages,
				fmt.Sprintf(`{"role":"assistant","content":[{"type":"tool_use","id":"%s","name":"%s","input":{"file_path":%s,"notebook_path":%[3]s,"command":%[3]s}}]}`, id, tool, value),
				fmt.Sprintf(`{"role":"user","content":[{"type":"tool_result","tool_use_id":"%s","content":"%s"}]}`, id, secret))
		}
	}
	found, err := Extract([]byte(`{"messages":[` + strings.Join(messages, ",") + `]}`))
	if err != nil || len(found) != len(messages)/2 {
		t.Fatalf("kroków %d, oczekiwano %d (%v)", len(found), len(messages)/2, err)
	}
	for _, step := range found {
		if strings.Contains(strings.ToUpper(step.Action+step.Detail), secret) {
			t.Errorf("treść rozmowy w kroku: %+v", step)
		}
	}
}

func TestUnreadableRequest(t *testing.T) {
	if _, err := Extract([]byte(`{"messages":`)); err == nil {
		t.Error("brak błędu")
	}
}
