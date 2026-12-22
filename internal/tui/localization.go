package tui

import (
	_ "embed"
	"encoding/csv"
	"slices"
	"strings"
	"sync/atomic"

	"github.com/rock-lab/fedlite/internal/i18n"
)

//go:embed ui_text.csv
var uiTextCSV string

func init() {
	i18n.SetLookup(uiText)
}

var uiLanguages, uiMessages = loadUIText()
var uiLanguage atomic.Int32

func loadUIText() ([]string, map[string][]string) {
	rows, err := csv.NewReader(strings.NewReader(uiTextCSV)).ReadAll()
	if err != nil {
		panic(err)
	}
	catalog := make(map[string][]string, len(rows)-1)
	for _, row := range rows[1:] {
		catalog[row[0]] = row[1:]
	}
	return rows[0][1:], catalog
}

func setUILanguage(lang string) {
	uiLanguage.Store(int32(max(0, slices.Index(uiLanguages, lang))))
}

// uiText looks up a stable message ID. Blank translations use the English column.
func uiText(id string) string {
	row := uiMessages[id]
	if row == nil {
		return id
	}
	if translated := row[uiLanguage.Load()]; translated != "" {
		return translated
	}
	return row[0]
}

func uiLanguageOptions() []cmdNode {
	names := uiMessages["language_name"]
	options := make([]cmdNode, 0, len(uiLanguages))
	for i, lang := range uiLanguages {
		name := lang
		if names[i] != "" {
			name = names[i]
		}
		options = append(options, cmdNode{Name: lang, Desc: name, AutoGo: true})
	}
	return options
}

// Mood labels are used by the affect engine as well as the UI. Translate only
// when displaying them so stored snapshots and provider prompts keep their format.
func localizedMood(label string) string {
	first, second, paired := strings.Cut(label, " & ")
	translate := func(word string) string {
		id := "mood_" + word
		if uiMessages[id] == nil {
			return word
		}
		return uiText(id)
	}
	if paired {
		return translate(first) + uiText("mood_join") + translate(second)
	}
	return translate(first)
}
