package postgres

import (
	"strings"

	"github.com/CelikBros/celikdbmanager/internal/engine"
)

// This file reads SQL text only as far as two questions need: where one
// statement ends, and what kind of statement it is. It follows "Lexical
// Structure" in the documentation (strings, quoted identifiers, dollar-quoted
// strings, comments). It is not a parser, and it is written to fail in one
// direction: whatever it does not recognise is classed as unknown, and an
// unknown statement is asked about like a destructive one.

type tokenKind int

const (
	tokWord tokenKind = iota + 1
	tokString
	tokQuoted
	tokOther
)

type token struct {
	kind tokenKind
	// word is the upper-case text of a tokWord, the character of a tokOther.
	word       string
	start, end int
}

func isWordStart(c byte) bool {
	return c == '_' || c >= 0x80 || (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z')
}

func isWordPart(c byte) bool {
	return isWordStart(c) || c == '$' || (c >= '0' && c <= '9')
}

// lex cuts a script into tokens, leaving out white space and comments.
// backslashes says whether a backslash escapes inside a plain string, which is
// so only when the connection's standard_conforming_strings is off.
func lex(script string, backslashes bool) []token {
	var tokens []token
	n := len(script)
	i := 0
	// str reads a quoted run that starts at i with the given quote.
	str := func(quote byte, escapes bool) int {
		j := i + 1
		for j < n {
			switch {
			case escapes && script[j] == '\\':
				j += 2
			case script[j] == quote:
				if j+1 < n && script[j+1] == quote {
					j += 2
				} else {
					return j + 1
				}
			default:
				j++
			}
		}
		return n
	}
	for i < n {
		c := script[i]
		switch {
		case c == ' ' || c == '\t' || c == '\n' || c == '\r' || c == '\f' || c == '\v':
			i++
		case c == '-' && i+1 < n && script[i+1] == '-':
			for i < n && script[i] != '\n' {
				i++
			}
		case c == '/' && i+1 < n && script[i+1] == '*':
			// Block comments nest.
			depth := 1
			i += 2
			for i < n && depth > 0 {
				switch {
				case script[i] == '/' && i+1 < n && script[i+1] == '*':
					depth++
					i += 2
				case script[i] == '*' && i+1 < n && script[i+1] == '/':
					depth--
					i += 2
				default:
					i++
				}
			}
		case c == '\'':
			end := str('\'', backslashes)
			tokens = append(tokens, token{kind: tokString, start: i, end: end})
			i = end
		case c == '"':
			end := str('"', false)
			tokens = append(tokens, token{kind: tokQuoted, start: i, end: end})
			i = end
		case c == '$':
			// A dollar-quoted string: $tag$ ... $tag$, the tag empty or
			// shaped like a name without a dollar sign.
			j := i + 1
			for j < n && isWordPart(script[j]) && script[j] != '$' {
				j++
			}
			tagOK := j < n && script[j] == '$' && (j == i+1 || isWordStart(script[i+1]))
			if tagOK {
				tag := script[i : j+1]
				end := n
				if k := strings.Index(script[j+1:], tag); k >= 0 {
					end = j + 1 + k + len(tag)
				}
				tokens = append(tokens, token{kind: tokString, start: i, end: end})
				i = end
			} else {
				tokens = append(tokens, token{kind: tokOther, word: "$", start: i, end: i + 1})
				i++
			}
		case isWordStart(c):
			j := i + 1
			for j < n && isWordPart(script[j]) {
				j++
			}
			word := strings.ToUpper(script[i:j])
			// E'...' is a string in which a backslash always escapes.
			if word == "E" && j < n && script[j] == '\'' {
				i = j
				end := str('\'', true)
				tokens = append(tokens, token{kind: tokString, start: j - 1, end: end})
				i = end
				continue
			}
			tokens = append(tokens, token{kind: tokWord, word: word, start: i, end: j})
			i = j
		case c >= '0' && c <= '9':
			j := i + 1
			for j < n && (isWordPart(script[j]) || script[j] == '.') {
				j++
			}
			tokens = append(tokens, token{kind: tokOther, word: "0", start: i, end: j})
			i = j
		default:
			tokens = append(tokens, token{kind: tokOther, word: string(c), start: i, end: i + 1})
			i++
		}
	}
	return tokens
}

// split cuts a script into statements at the semicolons that end them. A
// semicolon inside parentheses, or inside the body of a routine written between
// BEGIN ATOMIC and END, does not end a statement.
func split(script string, backslashes bool) []engine.Statement {
	tokens := lex(script, backslashes)
	var out []engine.Statement
	var current []token
	flush := func() {
		if len(current) > 0 {
			start, end := current[0].start, current[len(current)-1].end
			out = append(out, engine.Statement{Text: script[start:end], Offset: start, Effect: classify(current)})
		}
		current = nil
	}
	parens, body := 0, 0
	for i, t := range tokens {
		if t.kind == tokOther {
			switch t.word {
			case "(":
				parens++
			case ")":
				if parens > 0 {
					parens--
				}
			case ";":
				if parens == 0 && body == 0 {
					flush()
					continue
				}
			}
		}
		if t.kind == tokWord && len(current) > 0 && current[0].word == "CREATE" {
			switch {
			case t.word == "ATOMIC" && i > 0 && tokens[i-1].kind == tokWord && tokens[i-1].word == "BEGIN":
				body = 1
			case body > 0 && t.word == "CASE":
				body++
			case body > 0 && t.word == "END":
				body--
			}
		}
		current = append(current, t)
	}
	flush()
	return out
}

// classify says what one statement does, from its words. See the top of the
// file: doubt is always EffectUnknown.
func classify(tokens []token) engine.Effect {
	if len(tokens) == 0 || tokens[0].kind != tokWord {
		return engine.EffectUnknown
	}
	// has reports whether the statement holds one of the words, anywhere.
	// top does the same for words outside every pair of parentheses.
	scan := func(topOnly bool, words ...string) bool {
		depth := 0
		for _, t := range tokens {
			if t.kind == tokOther {
				if t.word == "(" {
					depth++
				} else if t.word == ")" && depth > 0 {
					depth--
				}
				continue
			}
			if t.kind != tokWord || (topOnly && depth > 0) {
				continue
			}
			for _, w := range words {
				if t.word == w {
					return true
				}
			}
		}
		return false
	}
	has := func(words ...string) bool { return scan(false, words...) }
	top := func(words ...string) bool { return scan(true, words...) }

	switch tokens[0].word {
	case "SELECT", "VALUES", "TABLE":
		// SELECT ... INTO makes a table.
		if top("INTO") {
			return engine.EffectStructure
		}
		return engine.EffectRead
	case "WITH":
		// A WITH query may change rows in any of its parts; telling which
		// rows would take a parser.
		if has("INSERT", "UPDATE", "DELETE", "MERGE") {
			return engine.EffectUnknown
		}
		if top("INTO") {
			return engine.EffectStructure
		}
		return engine.EffectRead
	case "SHOW":
		return engine.EffectRead
	case "EXPLAIN":
		// EXPLAIN ANALYZE runs the statement it explains.
		if has("ANALYZE", "ANALYSE") {
			return engine.EffectUnknown
		}
		return engine.EffectRead
	case "INSERT", "MERGE":
		return engine.EffectWrite
	case "UPDATE", "DELETE":
		if top("WHERE") {
			return engine.EffectWrite
		}
		return engine.EffectDestructive
	case "TRUNCATE", "DROP":
		return engine.EffectDestructive
	case "ALTER":
		if has("DROP") {
			return engine.EffectDestructive
		}
		return engine.EffectStructure
	case "CREATE", "COMMENT", "GRANT", "REVOKE", "REINDEX", "CLUSTER", "VACUUM", "ANALYZE", "ANALYSE", "REFRESH":
		return engine.EffectStructure
	case "BEGIN", "START", "COMMIT", "END", "ROLLBACK", "ABORT", "SAVEPOINT", "RELEASE":
		return engine.EffectTransaction
	case "SET", "RESET", "DISCARD", "LISTEN", "UNLISTEN", "DEALLOCATE":
		return engine.EffectSession
	}
	return engine.EffectUnknown
}
