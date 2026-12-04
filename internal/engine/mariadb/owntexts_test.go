package mariadb

import (
	"strings"
	"testing"
)

// TestTheDriversOwnQuestionsHoldUnderEverySetting checks the texts of
// owntexts.go for what the sixth review's H rests on, for MariaDB and MySQL:
// every SELECT carries LIMIT 1 and asks each value unconverted; on MariaDB each
// question runs without the person's max_statement_time (reading's first
// form excepted, which asks it); no text holds a string, a double quote, "||"
// or a backslash, which sql_mode reads otherwise. The lab test of the same
// review proves the server's side.
func TestTheDriversOwnQuestionsHoldUnderEverySetting(t *testing.T) {
	for _, maria := range []bool{true, false} {
		c := &console{s: &session{mariadb: maria}}
		texts := map[string]string{
			"refresh": c.refreshText(), "warnings": c.warningsText(), "clear": c.clearText(),
			"reading": c.readingText(false), "reading held": c.readingText(true), "place": c.placeText(),
		}
		for name, text := range texts {
			for _, bad := range []string{"'", `"`, "||", `\`} {
				if strings.Contains(text, bad) {
					t.Errorf("%s (MariaDB %v) holds %s: %s", name, maria, bad, text)
				}
			}
			upper := strings.ToUpper(text)
			if maria && name != "reading" && !strings.HasPrefix(upper, "SET STATEMENT MAX_STATEMENT_TIME=0") {
				t.Errorf("%s runs under the person's max_statement_time: %s", name, text)
			}
			if !maria && strings.Contains(upper, "SET STATEMENT") {
				t.Errorf("%s on MySQL: %s", name, text)
			}
			_, query, _ := strings.Cut(upper, "SELECT ")
			if query == "" {
				continue
			}
			if !strings.HasSuffix(upper, " LIMIT 1") {
				t.Errorf("%s (MariaDB %v) does not end in LIMIT 1: %s", name, maria, text)
			}
			if name == "clear" {
				continue
			}
			list, _, _ := strings.Cut(strings.TrimSuffix(query, " LIMIT 1"), " FROM ")
			for _, value := range splitTop(list) {
				if !strings.HasPrefix(value, "CONVERT(") || !strings.HasSuffix(value, " USING BINARY)") {
					t.Errorf("%s (MariaDB %v) asks %s converted", name, maria, value)
				}
			}
		}
	}
}

// splitTop splits a select list at its top-level commas.
func splitTop(list string) []string {
	var out []string
	depth, start := 0, 0
	for i, r := range list {
		switch r {
		case '(':
			depth++
		case ')':
			depth--
		case ',':
			if depth == 0 {
				out = append(out, strings.TrimSpace(list[start:i]))
				start = i + 1
			}
		}
	}
	return append(out, strings.TrimSpace(list[start:]))
}
