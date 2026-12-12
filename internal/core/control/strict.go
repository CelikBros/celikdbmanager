package control

import (
	"encoding/json"
	"errors"
	"io"
	"mime"
	"net"
	"net/http"
	"strings"
	"unicode/utf16"
	"unicode/utf8"
)

// This file reads a request strictly: one content type, a bounded body read
// into a buffer the package owns (so that it can be cleared), and one JSON
// object whose members are found without decoding their values, so that a
// password or a binding is decoded once, into bytes the package clears, and
// never into a Go string.
//
// What this clears is only the buffers this package owns. Other copies of a
// request's bytes are beyond it: the HTTP server reads each connection
// through a read buffer of its own (net/http's per-connection bufio.Reader,
// which the server keeps in a pool and reuses), and that buffer keeps the
// request's bytes, a password among them, until a later read overwrites them;
// and the drivers hold the password the registry hands them, as a Go string,
// for the life of the sign-in (panel.Signin.Resolve, engine.Secret).

// track, when set (tests only), is told of every buffer the package makes for
// a request's body or for a string decoded from it, at its whole capacity, so
// that a test can see that each is clear once the request is answered.
var track func([]byte)

// alloc makes a buffer of length n and capacity c (see track).
func alloc(n, c int) []byte {
	b := make([]byte, n, c)
	if track != nil {
		track(b[:c])
	}
	return b
}

// errTooLarge, errTimeout and errUnreadable are why a body was not read.
var (
	errTooLarge   = errors.New("the body is larger than the control API takes")
	errTimeout    = errors.New("the body did not arrive in time")
	errUnreadable = errors.New("the body could not be read")
)

// checkContentType accepts exactly one Content-Type header naming
// application/json, with no parameter but charset=utf-8 (RFC 8259, section
// 11: JSON has no charset parameter of its own; utf-8 is let through because
// some clients add it, and is the only encoding JSON may be exchanged in,
// section 8.1).
func checkContentType(r *http.Request) bool {
	values := r.Header.Values("Content-Type")
	if len(values) != 1 {
		return false
	}
	media, params, err := mime.ParseMediaType(values[0])
	if err != nil || media != "application/json" {
		return false
	}
	for k, v := range params {
		if k != "charset" || !strings.EqualFold(v, "utf-8") {
			return false
		}
	}
	return true
}

// readBody reads the whole body into a buffer of the package's own, at most
// MaxBody bytes. The buffer never leaves a copy behind: when it must grow,
// the old one is cleared, and a body whose length is announced is read into a
// buffer of exactly that size and one byte more. The caller clears what it
// returns. On an error nothing is returned and what was read is cleared.
func readBody(r *http.Request) ([]byte, error) {
	if r.ContentLength > MaxBody {
		return nil, errTooLarge
	}
	size := 4096
	if r.ContentLength >= 0 {
		size = int(r.ContentLength) + 1
	}
	buf := alloc(0, size)
	for {
		if len(buf) == cap(buf) {
			grown := alloc(len(buf), min(2*cap(buf), MaxBody+1))
			copy(grown, buf)
			clear(buf)
			buf = grown
		}
		n, err := r.Body.Read(buf[len(buf):cap(buf)])
		buf = buf[:len(buf)+n]
		if len(buf) > MaxBody {
			clear(buf)
			return nil, errTooLarge
		}
		if errors.Is(err, io.EOF) {
			return buf, nil
		}
		if err != nil {
			clear(buf)
			var netErr net.Error
			if errors.As(err, &netErr) && netErr.Timeout() {
				return nil, errTimeout
			}
			var tooBig *http.MaxBytesError
			if errors.As(err, &tooBig) {
				return nil, errTooLarge
			}
			return nil, errUnreadable
		}
	}
}

// member is one member of a JSON object: its key, decoded, and its value as
// it stands in the body (a slice of the body, not a copy).
type member struct {
	key string
	raw []byte
}

// members returns the members of the JSON object data holds, in order. It
// must be called only on data that json.Valid accepts, which holds exactly one
// JSON value and nothing after it but blanks; it reports false when that value
// is not an object. Every index is checked all the same, so that a disagreement
// with json.Valid is a refusal, never a panic.
//
// A key is decoded as encoding/json decodes it (escapes and all); a value is
// not decoded at all.
func members(data []byte) ([]member, bool) {
	i := skipBlanks(data, 0)
	if i >= len(data) || data[i] != '{' {
		return nil, false
	}
	i = skipBlanks(data, i+1)
	if i < len(data) && data[i] == '}' {
		return []member{}, true
	}
	var out []member
	for {
		end, ok := stringEnd(data, i)
		if !ok {
			return nil, false
		}
		var key string
		if json.Unmarshal(data[i:end], &key) != nil {
			return nil, false
		}
		i = skipBlanks(data, end)
		if i >= len(data) || data[i] != ':' {
			return nil, false
		}
		i = skipBlanks(data, i+1)
		vend, ok := valueEnd(data, i)
		if !ok {
			return nil, false
		}
		out = append(out, member{key: key, raw: data[i:vend]})
		i = skipBlanks(data, vend)
		if i >= len(data) {
			return nil, false
		}
		switch data[i] {
		case ',':
			i = skipBlanks(data, i+1)
		case '}':
			return out, true
		default:
			return nil, false
		}
	}
}

// skipBlanks returns the index of the first byte at or after i that is not
// JSON whitespace (RFC 8259, section 2).
func skipBlanks(data []byte, i int) int {
	for i < len(data) && (data[i] == ' ' || data[i] == '\t' || data[i] == '\n' || data[i] == '\r') {
		i++
	}
	return i
}

// stringEnd returns the index just after the JSON string that starts at i.
func stringEnd(data []byte, i int) (int, bool) {
	if i >= len(data) || data[i] != '"' {
		return 0, false
	}
	for j := i + 1; j < len(data); j++ {
		switch data[j] {
		case '\\':
			j++
		case '"':
			return j + 1, true
		}
	}
	return 0, false
}

// valueEnd returns the index just after the JSON value that starts at i.
func valueEnd(data []byte, i int) (int, bool) {
	if i >= len(data) {
		return 0, false
	}
	switch data[i] {
	case '"':
		return stringEnd(data, i)
	case '{', '[':
		depth := 0
		for j := i; j < len(data); j++ {
			switch data[j] {
			case '"':
				end, ok := stringEnd(data, j)
				if !ok {
					return 0, false
				}
				j = end - 1
			case '{', '[':
				depth++
			case '}', ']':
				depth--
				if depth == 0 {
					return j + 1, true
				}
			}
		}
		return 0, false
	}
	// A number, true, false or null: up to the next delimiter.
	j := i
	for j < len(data) && strings.IndexByte(",}] \t\n\r", data[j]) < 0 {
		j++
	}
	return j, j > i
}

// unquote decodes a JSON string token (quotes included) into new bytes, by
// RFC 8259, section 7. It is stricter than encoding/json, which puts U+FFFD in
// place of what is not text: it refuses a byte that is not UTF-8 and an
// escaped surrogate that is not half of a pair. The result is never longer
// than the token, so the buffer it is decoded into is made once and never
// grows: no copy of a password is left behind in a buffer that was replaced.
// On a refusal what was decoded is cleared.
func unquote(raw []byte) ([]byte, bool) {
	if len(raw) < 2 || raw[0] != '"' || raw[len(raw)-1] != '"' {
		return nil, false
	}
	s := raw[1 : len(raw)-1]
	out := alloc(0, len(s))
	fail := func() ([]byte, bool) {
		clear(out[:cap(out)])
		return nil, false
	}
	for i := 0; i < len(s); {
		c := s[i]
		switch {
		case c == '\\':
			if i+1 >= len(s) {
				return fail()
			}
			switch s[i+1] {
			case '"', '\\', '/':
				out = append(out, s[i+1])
			case 'b':
				out = append(out, '\b')
			case 'f':
				out = append(out, '\f')
			case 'n':
				out = append(out, '\n')
			case 'r':
				out = append(out, '\r')
			case 't':
				out = append(out, '\t')
			case 'u':
				r, ok := hex4(s, i+2)
				if !ok {
					return fail()
				}
				i += 6
				if utf16.IsSurrogate(r) {
					if r >= 0xdc00 || i+1 >= len(s) || s[i] != '\\' || s[i+1] != 'u' {
						return fail()
					}
					lo, ok := hex4(s, i+2)
					if !ok {
						return fail()
					}
					r = utf16.DecodeRune(r, lo)
					if r == utf8.RuneError {
						return fail()
					}
					i += 6
				}
				out = utf8.AppendRune(out, r)
				continue
			default:
				return fail()
			}
			i += 2
		case c < 0x20:
			return fail()
		case c < utf8.RuneSelf:
			out = append(out, c)
			i++
		default:
			r, size := utf8.DecodeRune(s[i:])
			if r == utf8.RuneError && size <= 1 {
				return fail()
			}
			out = append(out, s[i:i+size]...)
			i += size
		}
	}
	return out, true
}

// hex4 reads four hexadecimal digits at s[i:].
func hex4(s []byte, i int) (rune, bool) {
	if i+4 > len(s) {
		return 0, false
	}
	var r rune
	for _, c := range s[i : i+4] {
		r <<= 4
		switch {
		case c >= '0' && c <= '9':
			r |= rune(c - '0')
		case c >= 'a' && c <= 'f':
			r |= rune(c - 'a' + 10)
		case c >= 'A' && c <= 'F':
			r |= rune(c - 'A' + 10)
		default:
			return 0, false
		}
	}
	return r, true
}
