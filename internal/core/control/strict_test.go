package control

import (
	"bytes"
	"encoding/json"
	"strings"
	"testing"
	"unicode/utf8"
)

// esc writes JSON's escapes of four hexadecimal digits: "~u" in s stands for
// a backslash and "u". (The sources spell them so, so that no tool that
// reads them as text takes them for its own escapes.)
func esc(s string) string { return strings.ReplaceAll(s, "~u", `\`+"u") }

// The package's own reading of JSON is compared with encoding/json's: where
// encoding/json reads a string as text (valid UTF-8, no escaped half
// surrogate, which it would replace with U+FFFD), unquote reads the same
// bytes; elsewhere unquote refuses.
var stringSeeds = []string{
	`""`, `"a"`, `"stub-engine-Pw-81fq2"`, esc(`"~u0073tub"`), `"\"\\\/\b\f\n\r\t"`, esc(`"~u00e9~u20ac"`),
	esc(`"~ud83d~ude00"`), esc(`"~uD83D~uDE00"`), "\"\xc3\xa9\xe2\x82\xac\xf0\x9f\x98\x80\"", esc(`"~ud800"`), esc(`"~udc00"`),
	esc(`"~ud800~u0041"`), esc(`"~ud800x"`), esc(`"~ud83d~ude00~ud800"`), "\"a\xffb\"", "\"\xc3\"", "\"\xed\xa0\x80\"",
	esc(`"~u0000"`), esc(`"~uffff"`), esc(`"~ufffd"`), "\"\xef\xbf\xbd\"", esc(`"\\u0041"`), esc(`"x~u00"`), `"\x"`, "\"\x01\"",
}

func checkUnquote(t *testing.T, raw string) {
	t.Helper()
	got, ok := unquote([]byte(raw))
	var want string
	if json.Unmarshal([]byte(raw), &want) != nil {
		if ok {
			t.Fatalf("%q: read as %q where encoding/json refuses it", raw, got)
		}
		return
	}
	// encoding/json takes it: unquote must read the same, unless the token
	// holds what is not text, which encoding/json replaces with U+FFFD.
	if ok && string(got) != want {
		t.Fatalf("%q: read as %q, encoding/json reads %q", raw, got, want)
	}
	if !ok && textOnly(raw) {
		t.Fatalf("%q: refused, encoding/json reads %q", raw, want)
	}
	if ok && !utf8.Valid(got) {
		t.Fatalf("%q: read as %q, which is not UTF-8", raw, got)
	}
}

// textOnly reports whether a string token encoding/json takes holds only
// text: UTF-8, and every escaped surrogate half of a pair (a high one followed
// at once by a low one).
func textOnly(raw string) bool {
	if !utf8.ValidString(raw) {
		return false
	}
	// Every character of the token in order: an escape of four digits as the
	// value it escapes, anything else as 0.
	var r []rune
	for i := 0; i < len(raw); i++ {
		if raw[i] != '\\' || i+1 >= len(raw) {
			r = append(r, 0)
			continue
		}
		if raw[i+1] == 'u' {
			v, ok := hex4([]byte(raw), i+2)
			if !ok {
				return false
			}
			r = append(r, v)
			i += 5
		} else {
			// Any other escape is two characters.
			r = append(r, 0)
			i++
		}
	}
	for i := 0; i < len(r); i++ {
		switch {
		case r[i] >= 0xd800 && r[i] < 0xdc00:
			if i+1 >= len(r) || r[i+1] < 0xdc00 || r[i+1] > 0xdfff {
				return false
			}
			i++
		case r[i] >= 0xdc00 && r[i] <= 0xdfff:
			return false
		}
	}
	return true
}

func TestUnquoteReadsWhatEncodingJSONReads(t *testing.T) {
	for _, s := range stringSeeds {
		checkUnquote(t, s)
	}
	for _, c := range []struct {
		raw  string
		want string
		ok   bool
	}{
		{esc(`"~ud83d~ude00"`), "\xf0\x9f\x98\x80", true},
		{esc(`"~u0041~u00e9"`), "A\xc3\xa9", true},
		{esc(`"~u0073tub-engine-Pw-81fq~u0032"`), "stub-engine-Pw-81fq2", true},
		{esc(`"\\u0041"`), esc("~u0041"), true},
		{esc(`"~ud800"`), "", false},
		{esc(`"~udc00~ud800"`), "", false},
		{esc(`"~ud800~u0041"`), "", false},
		{esc(`"~ud800\n"`), "", false},
		{"\"a\xff\"", "", false},
		{esc(`"~uffff"`), "\xef\xbf\xbf", true},
		{esc(`"~ufffd"`), "\xef\xbf\xbd", true},
		{"\"x\x1f\"", "", false},
		{`"\q"`, "", false},
		{esc(`"~u12"`), "", false},
		{esc(`"~u12g4"`), "", false},
		{`"a"x`, "", false},
		{`x"a"`, "", false},
		{`"`, "", false},
	} {
		got, ok := unquote([]byte(c.raw))
		if ok != c.ok || string(got) != c.want {
			t.Errorf("%q: %q %v, want %q %v", c.raw, got, ok, c.want, c.ok)
		}
	}
}

func FuzzUnquote(f *testing.F) {
	for _, s := range stringSeeds {
		f.Add(s)
	}
	f.Fuzz(func(t *testing.T, s string) {
		// A token as members hands it over: a string, without blanks around.
		if !json.Valid([]byte(s)) || len(s) < 2 || s[0] != '"' || s[len(s)-1] != '"' {
			return
		}
		checkUnquote(t, s)
	})
}

var objectSeeds = []string{
	`{}`, ` { } `, `{"a":1}`, `{"a":"x","b":[1,{"c":"]}"}],"d":{"e":null}}`, `{"a\"b":"}","c":"\\"}`,
	esc(`{"bind~u0069ng":true,"x":-1.5e3}`), `[]`, `"x"`, `1`, `{"a":{"b":{"c":[[[]]]}}}`, `{"a":"\""}`,
	`{"":""}`, "{\n\t\"a\" :\r\n 1 }", `{"a":false,"b":true,"c":null}`, `{"a":"\\","b":"[{"}`,
}

// checkMembers compares members with encoding/json's reading of an object.
func checkMembers(t *testing.T, data string) {
	t.Helper()
	if !json.Valid([]byte(data)) {
		return
	}
	got, ok := members([]byte(data))
	var want map[string]json.RawMessage
	err := json.Unmarshal([]byte(data), &want)
	isObject := err == nil && want != nil
	if ok != isObject {
		t.Fatalf("%q: an object %v, encoding/json says %v (%v)", data, ok, isObject, err)
	}
	if !ok {
		return
	}
	keys := map[string]int{}
	for _, m := range got {
		keys[m.key]++
	}
	if len(keys) != len(want) {
		t.Fatalf("%q: keys %v, encoding/json reads %d", data, keys, len(want))
	}
	for _, m := range got {
		w, found := want[m.key]
		if !found {
			t.Fatalf("%q: key %q unknown to encoding/json", data, m.key)
		}
		// With a key given once, the value is the same text.
		if keys[m.key] == 1 && !bytes.Equal(bytes.TrimSpace(w), m.raw) {
			t.Fatalf("%q: %q holds %q, encoding/json reads %q", data, m.key, m.raw, w)
		}
	}
}

func TestMembersReadsWhatEncodingJSONReads(t *testing.T) {
	for _, s := range objectSeeds {
		checkMembers(t, s)
	}
	got, ok := members([]byte(esc(`{"a":1,"~u0061":2}`)))
	if !ok || len(got) != 2 || got[0].key != "a" || got[1].key != "a" || string(got[1].raw) != "2" {
		t.Fatalf("a key given twice: %+v %v", got, ok)
	}
	// Input json.Valid refuses is never read as an object, and never panics.
	for _, s := range []string{`{`, `{"a"`, `{"a":`, `{"a":1`, `{"a":1,`, `{"a" 1}`, `{"a":"}`, `{"a":[}`, `{1:2}`, `{"a":1]`, `{"a":{"b":"\"}}`} {
		if _, ok := members([]byte(s)); ok {
			t.Errorf("%q was read as an object", s)
		}
	}
}

func FuzzMembers(f *testing.F) {
	for _, s := range objectSeeds {
		f.Add(s)
	}
	f.Fuzz(func(t *testing.T, s string) {
		_, _ = members([]byte(s)) // never panics, whatever it is given
		checkMembers(t, s)
	})
}
