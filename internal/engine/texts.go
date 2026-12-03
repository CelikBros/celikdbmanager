package engine

import (
	"fmt"
	"sort"
	"strings"
)

// Languages are the languages every product text exists in.
var Languages = []string{"en", "tr"}

// Texts holds a driver's own product texts: language, then key, then the text.
// Every key starts with the driver's identifier and a dot, and has an entry in
// every language.
type Texts map[string]map[Text]string

// checkTexts refuses a driver whose texts are incomplete: a key missing in one
// language, a key outside the driver's own prefix, or a label the driver uses
// (a level, a form field, a choice) that has no text.
func checkTexts(d Driver) error {
	id := d.Info().ID
	texts := d.Texts()
	for lang := range texts {
		known := false
		for _, l := range Languages {
			known = known || l == lang
		}
		if !known {
			return fmt.Errorf("driver %q has texts in the unknown language %q", id, lang)
		}
	}
	keys := make(map[Text]bool)
	for _, entries := range texts {
		for key := range entries {
			keys[key] = true
		}
	}
	sorted := make([]string, 0, len(keys))
	for key := range keys {
		sorted = append(sorted, string(key))
	}
	sort.Strings(sorted)
	for _, key := range sorted {
		if !strings.HasPrefix(key, id+".") {
			return fmt.Errorf("driver %q has the text %q without its %q prefix", id, key, id+".")
		}
		for _, lang := range Languages {
			if strings.TrimSpace(texts[lang][Text(key)]) == "" {
				return fmt.Errorf("driver %q has no %q text for %q", id, lang, key)
			}
		}
	}

	var used []Text
	for _, level := range d.Hierarchy() {
		used = append(used, level.Title)
	}
	for _, f := range d.ConnectionForm() {
		used = append(used, f.Label)
		if f.Help != "" {
			used = append(used, f.Help)
		}
		for _, c := range f.Choices {
			used = append(used, c.Label)
		}
	}
	for _, key := range used {
		if !keys[key] {
			return fmt.Errorf("driver %q uses the text %q, which it does not ship", id, key)
		}
	}
	return nil
}
