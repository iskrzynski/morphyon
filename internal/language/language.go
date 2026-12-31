// Package language tłumaczy teksty panelu. Kluczem tłumaczenia jest tekst polski.
package language

import (
	_ "embed"
	"encoding/json"
	"fmt"
)

// Language to język panelu, taki jak w ustawieniach.
type Language string

const (
	Polish  Language = "pl"
	English Language = "en"
)

// File to tłumaczenia na angielski. Tego samego pliku używa strona panelu.
//
//go:embed en.json
var File []byte

var english = func() map[string]string {
	var texts map[string]string
	if err := json.Unmarshal(File, &texts); err != nil {
		panic(err) // plik jest wbudowany w program, więc to błąd w kodzie
	}
	return texts
}()

// Known mówi, czy panel ma taki język.
func (l Language) Known() bool { return l == Polish || l == English }

// Say tłumaczy tekst i wstawia do niego wartości. Tekst bez tłumaczenia zostaje po polsku.
func (l Language) Say(polish string, values ...any) string {
	text := polish
	if translated, ok := english[polish]; ok && l == English {
		text = translated
	}
	if len(values) == 0 {
		return text
	}
	return fmt.Sprintf(text, values...)
}
