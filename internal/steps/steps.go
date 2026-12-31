// Package steps wybiera z rozmowy działania modelu i ich wyniki, bez udziału innego modelu.
//
// Wynik składa się wyłącznie ze słów z list w tym pliku. Kod, nazwy, adresy i hasła z rozmowy
// nie mogą więc trafić do bazy, nawet gdy program źle rozpozna polecenie.
package steps

import (
	"encoding/json"
	"slices"
	"strings"
)

// Rodzaje działań. Other to narzędzie spoza listy, np. z serwera MCP.
const (
	Read   = "CZYTAJ"
	Search = "SZUKAJ"
	Run    = "URUCHOM"
	Change = "ZMIEŃ"
	Ask    = "ZAPYTAJ"
	Other  = "INNE"
)

// Step to jedno działanie modelu, którego wynik jest już znany.
type Step struct {
	ID     string `json:"-"`      // numer wywołania nadany przez dostawcę modelu
	Action string `json:"action"` // jeden z rodzajów działań
	Detail string `json:"detail"` // polecenie z listy albo rodzaj pliku; może być pusty
	Failed bool   `json:"failed"`
}

type block struct {
	Type  string          `json:"type"`
	ID    string          `json:"id"`
	Name  string          `json:"name"`
	Input json.RawMessage `json:"input"`
	Of    string          `json:"tool_use_id"`
	Error bool            `json:"is_error"`
}

// Extract czyta zapytanie w formacie /v1/messages. Jest w nim cała dotychczasowa rozmowa,
// a wynik działania pojawia się dopiero w zapytaniu wysłanym po nim.
func Extract(request []byte) ([]Step, error) {
	var conversation struct {
		Messages []struct {
			Content json.RawMessage `json:"content"`
		} `json:"messages"`
	}
	if err := json.Unmarshal(request, &conversation); err != nil {
		return nil, err
	}
	calls := map[string]block{}
	found := []Step{}
	for _, message := range conversation.Messages {
		var blocks []block
		if json.Unmarshal(message.Content, &blocks) != nil {
			continue // zwykły tekst zamiast listy bloków
		}
		for _, b := range blocks {
			switch b.Type {
			case "tool_use":
				calls[b.ID] = b
			case "tool_result":
				if call, ok := calls[b.Of]; ok {
					action, detail := describe(call.Name, call.Input)
					found = append(found, Step{ID: b.Of, Action: action, Detail: detail, Failed: b.Error})
					delete(calls, b.Of)
				}
			}
		}
	}
	return found, nil
}

// describe zamienia narzędzie Claude Code na rodzaj działania.
func describe(tool string, input json.RawMessage) (action, detail string) {
	var in struct {
		File     string `json:"file_path"`
		Notebook string `json:"notebook_path"`
		Command  string `json:"command"`
	}
	json.Unmarshal(input, &in) // nieczytelne dane dają działanie bez szczegółów
	switch tool {
	case "Read":
		return Read, fileKind(in.File)
	case "WebFetch":
		return Read, "strona"
	case "Grep", "Glob", "LS":
		return Search, "pliki"
	case "WebSearch":
		return Search, "sieć"
	case "Edit", "MultiEdit", "Write":
		return Change, fileKind(in.File)
	case "NotebookEdit":
		return Change, fileKind(in.Notebook)
	case "Bash", "PowerShell":
		return command(in.Command)
	case "AskUserQuestion":
		return Ask, ""
	}
	return Other, ""
}

// Rodzaje plików rozpoznawane po rozszerzeniu.
var kinds = map[string]string{
	"konfiguracja": "json yaml yml toml ini env properties xml conf cfg mod sum lock gradle tf",
	"dokument":     "md txt rst adoc pdf doc docx odt",
	"log":          "log",
	"kod": "go java kt py js mjs cjs jsx ts tsx c h cpp hpp cs rs rb php swift scala groovy " +
		"sh ps1 bat sql html css scss vue svelte ipynb",
}

func fileKind(path string) string {
	name := strings.ToLower(path[strings.LastIndexAny(path, `/\`)+1:])
	extension := name[strings.LastIndex(name, ".")+1:]
	for kind, extensions := range kinds {
		if slices.Contains(strings.Fields(extensions), extension) {
			if kind == "kod" && (strings.Contains(name, "test") || strings.Contains(name, "spec")) {
				return "test"
			}
			return kind
		}
	}
	return "plik"
}

type program struct {
	action string
	uses   string // podpolecenia, które wolno zapisać
}

var programs = map[string]program{
	"go":        {Run, "test build vet run generate mod fmt get install"},
	"npm":       {Run, "test install ci run"},
	"pnpm":      {Run, "test install run"},
	"yarn":      {Run, "test install run"},
	"npx":       {Run, ""},
	"node":      {Run, ""},
	"mvn":       {Run, "test verify package install compile clean"},
	"mvnw":      {Run, "test verify package install compile clean"},
	"gradle":    {Run, "test build check clean"},
	"gradlew":   {Run, "test build check clean"},
	"python":    {Run, "pytest unittest pip"},
	"python3":   {Run, "pytest unittest pip"},
	"py":        {Run, "pytest unittest pip"},
	"pytest":    {Run, ""},
	"pip":       {Run, "install"},
	"uv":        {Run, "run sync pip"},
	"cargo":     {Run, "test build check run clippy fmt"},
	"dotnet":    {Run, "test build run restore publish"},
	"make":      {Run, "test build install clean"},
	"git":       {Run, "status diff log show add commit push pull fetch checkout switch branch merge rebase stash restore clone"},
	"gh":        {Run, "pr issue run api"},
	"docker":    {Run, "build run compose ps logs exec pull push"},
	"podman":    {Run, "build run compose ps logs exec pull push"},
	"kubectl":   {Run, "get describe apply logs delete rollout"},
	"helm":      {Run, "install upgrade template lint"},
	"terraform": {Run, "init plan apply validate fmt"},
	"curl":      {Run, ""},

	"cat":         {Read, ""},
	"head":        {Read, ""},
	"tail":        {Read, ""},
	"sed":         {Read, ""},
	"get-content": {Read, ""},

	"ls":            {Search, ""},
	"find":          {Search, ""},
	"grep":          {Search, ""},
	"rg":            {Search, ""},
	"get-childitem": {Search, ""},
	"select-string": {Search, ""},

	"rm":          {Change, ""},
	"mv":          {Change, ""},
	"cp":          {Change, ""},
	"mkdir":       {Change, ""},
	"set-content": {Change, ""},
	"remove-item": {Change, ""},
}

// command opisuje pierwszy znany program w poleceniu, np. „cd sklep && go test ./...” to „go test”.
func command(line string) (action, detail string) {
	parts := strings.FieldsFunc(line, func(r rune) bool { return strings.ContainsRune("&|;\n", r) })
	for _, part := range parts {
		words := strings.Fields(part)
		for len(words) > 0 && strings.Contains(words[0], "=") { // zmienne przed poleceniem
			words = words[1:]
		}
		if len(words) == 0 {
			continue
		}
		name := strings.ToLower(words[0][strings.LastIndexAny(words[0], `/\`)+1:])
		for _, ending := range []string{".exe", ".cmd", ".bat"} {
			name = strings.TrimSuffix(name, ending)
		}
		known, ok := programs[name]
		if !ok {
			continue
		}
		if (name == "cat" && strings.Contains(part, "<<")) || (name == "sed" && slices.Contains(words, "-i")) {
			return Change, name // tak zapisuje się pliki z konsoli
		}
		uses := strings.Fields(known.uses)
		for _, word := range words[1:] {
			if slices.Contains(uses, word) {
				return known.action, name + " " + word
			}
		}
		return known.action, name
	}
	return Run, ""
}
