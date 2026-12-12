package main

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"strings"
)

// The licences the notices recognise, each by its text, and the name each
// is written with (the standard short identifiers of these licences). Any
// other text fails the build: the notices never guess.
const (
	idMIT        = "MIT"
	idBSD2       = "BSD-2-Clause"
	idBSD3       = "BSD-3-Clause"
	idISC        = "ISC"
	idApache2    = "Apache-2.0"
	idMPL2       = "MPL-2.0"
	maxWildcard  = 12 // words a name in a short licence's text may take
	maxSurround  = 60 // words a short licence's file may hold besides its terms
	wildcard     = "%"
	termsEndText = "end of terms and conditions"
)

// shortLicences are the licences whose terms are a fixed text with a few
// names in it (the holder, the authors): their words, as words() gives
// them, with % where a name of 1 to maxWildcard words stands.
var shortLicences = []struct{ id, terms string }{
	{idMIT, "permission is hereby granted free of charge to any person obtaining a copy of this software and " +
		"associated documentation files the software to deal in the software without restriction including " +
		"without limitation the rights to use copy modify merge publish distribute sublicense and or sell copies " +
		"of the software and to permit persons to whom the software is furnished to do so subject to the " +
		"following conditions the above copyright notice and this permission notice shall be included in all " +
		"copies or substantial portions of the software the software is provided as is without warranty of any " +
		"kind express or implied including but not limited to the warranties of merchantability fitness for a " +
		"particular purpose and noninfringement in no event shall the authors or copyright holders be liable " +
		"for any claim damages or other liability whether in an action of contract tort or otherwise arising " +
		"from out of or in connection with the software or the use or other dealings in the software"},
	{idBSD2, "redistribution and use in source and binary forms with or without modification are permitted " +
		"provided that the following conditions are met redistributions of source code must retain the above " +
		"copyright notice this list of conditions and the following disclaimer redistributions in binary form " +
		"must reproduce the above copyright notice this list of conditions and the following disclaimer in the " +
		"documentation and or other materials provided with the distribution " + bsdDisclaimer},
	{idBSD3, "redistribution and use in source and binary forms with or without modification are permitted " +
		"provided that the following conditions are met redistributions of source code must retain the above " +
		"copyright notice this list of conditions and the following disclaimer redistributions in binary form " +
		"must reproduce the above copyright notice this list of conditions and the following disclaimer in the " +
		"documentation and or other materials provided with the distribution neither the % nor the names of % " +
		"contributors may be used to endorse or promote products derived from this software without specific " +
		"prior written permission " + bsdDisclaimer},
	{idISC, "permission to use copy modify % distribute this software for any purpose with or without fee is " +
		"hereby granted provided that the above copyright notice and this permission notice appear in all " +
		"copies the software is provided as is and % disclaims all warranties with regard to this software " +
		"including all implied warranties of merchantability and fitness in no event shall % be liable for any " +
		"special direct indirect or consequential damages or any damages whatsoever resulting from loss of use " +
		"data or profits whether in an action of contract negligence or other tortious action arising out of " +
		"or in connection with the use or performance of this software"},
}

const bsdDisclaimer = "this software is provided by % as is and any express or implied warranties including but " +
	"not limited to the implied warranties of merchantability and fitness for a particular purpose are " +
	"disclaimed in no event shall % be liable for any direct indirect incidental special exemplary or " +
	"consequential damages including but not limited to procurement of substitute goods or services loss of " +
	"use data or profits or business interruption however caused and on any theory of liability whether in " +
	"contract strict liability or tort including negligence or otherwise arising in any way out of the use of " +
	"this software even if advised of the possibility of such damage"

// The long licences are never changed by those who use them, so they are
// recognised by the SHA-256 of their words (words(), joined by one space):
// the whole file for MPL-2.0 (with its exhibits); for Apache-2.0 the text
// up to and with "END OF TERMS AND CONDITIONS", and after it nothing or the
// appendix as the licence ships it (its fields not filled in). Each sum was
// taken from copies of the text shipped by unrelated projects, which agree
// (two of MPL-2.0, three of the Apache-2.0 terms, many of its appendix);
// licences_test.go checks them against the copies the installed screen
// packages and the module cache hold, wherever those declare the licence.
const (
	sumMPL2            = "20fbd4b03947fe82eeae31865a37a96fccfa40af5b6a1cb1de7027fec28692be"
	sumApache2Terms    = "1b673385abcb370fd23a11dcb09d5c7dac9a78dc8c05554e337596f2b2c814a5"
	sumApache2Appendix = "08586989914ed01f1fc48929b08145d71e556db176513eb2cc5e239664ff2716"
)

// grantWords are words of a grant or a disclaimer: the text around a short
// licence's terms (a title, the copyright lines, a pointer to more) holds
// none, so that a second licence beside the first is never taken for a
// title.
var grantWords = map[string]bool{
	"permission": true, "permitted": true, "granted": true, "licensed": true,
	"redistribution": true, "redistributions": true,
	"warranty": true, "warranties": true, "liable": true,
}

// words is a licence text as a list of words: ASCII letters lower-cased,
// every run of other bytes (spaces, line ends, punctuation, markup, bytes
// beyond ASCII) a separator; left out are words of digits only (years,
// clause and version numbers), words of one letter (list markers such as
// "(a)", which some copies of a licence drop) and an address's scheme
// ("http" or "https", which copies differ in). So line wrapping, list
// markers, quotes and the copyright years do not count.
func words(text []byte) []string {
	var out []string
	var w []byte
	digits := true
	flush := func() {
		if len(w) > 1 && !digits && string(w) != "http" && string(w) != "https" {
			out = append(out, string(w))
		}
		w, digits = w[:0], true
	}
	for _, c := range text {
		switch {
		case c >= 'A' && c <= 'Z':
			w, digits = append(w, c+'a'-'A'), false
		case c >= 'a' && c <= 'z':
			w, digits = append(w, c), false
		case c >= '0' && c <= '9':
			w = append(w, c)
		default:
			flush()
		}
	}
	flush()
	return out
}

func sumOf(w []string) string {
	s := sha256.Sum256([]byte(strings.Join(w, " ")))
	return hex.EncodeToString(s[:])
}

// recognise names the licence of a licence file's text, or says why it
// cannot: no known licence's terms are there, or the terms of one are there
// more than once or with other text that is not a title, copyright lines or
// a short pointer (a second licence beside the first is such text: it is
// longer than maxSurround words or holds words of a grant).
func recognise(text []byte) (string, error) {
	w := words(text)
	for _, l := range shortLicences {
		terms := termWords(l.terms)
		starts := matches(terms, w)
		switch {
		case len(starts) == 0:
			continue
		case len(starts) > 1:
			return "", fmt.Errorf("it holds the %s terms more than once", l.id)
		}
		start, end := starts[0][0], starts[0][1]
		around := append(append([]string{}, w[:start]...), w[end:]...)
		if len(around) > maxSurround {
			return "", fmt.Errorf("it holds the %s terms and %d words besides, more than a title and copyright lines", l.id, len(around))
		}
		for _, a := range around {
			if grantWords[a] {
				return "", fmt.Errorf("it holds the %s terms and, besides them, words of another grant or disclaimer (%q)", l.id, a)
			}
		}
		return l.id, nil
	}
	switch {
	case sumOf(w) == sumMPL2:
		return idMPL2, nil
	case apache2(w):
		return idApache2, nil
	}
	return "", errors.New("its text is none of the licences recognised (" + strings.Join(knownLicences(), ", ") + ")")
}

func knownLicences() []string {
	out := []string{}
	for _, l := range shortLicences {
		out = append(out, l.id)
	}
	return append(out, idApache2, idMPL2)
}

// termWords is a short licence's terms read by the rules of words(), each %
// kept.
func termWords(terms string) []string {
	var out []string
	for _, f := range strings.Fields(terms) {
		if f == wildcard {
			out = append(out, f)
			continue
		}
		out = append(out, words([]byte(f))...)
	}
	return out
}

// apache2 says whether w is the Apache-2.0 terms, followed by nothing or by
// its unfilled appendix.
func apache2(w []string) bool {
	end := strings.Fields(termsEndText)
	for i := 0; i+len(end) <= len(w); i++ {
		if strings.Join(w[i:i+len(end)], " ") != termsEndText {
			continue
		}
		cut := i + len(end)
		if sumOf(w[:cut]) != sumApache2Terms {
			return false
		}
		return cut == len(w) || sumOf(w[cut:]) == sumApache2Appendix
	}
	return false
}

// matches finds every place where terms match w: the start and the end of
// each match, a % taking 1 to maxWildcard words (the shortest that lets the
// rest match).
func matches(terms, w []string) [][2]int {
	var out [][2]int
	for s := 0; s < len(w); s++ {
		if terms[0] != wildcard && w[s] != terms[0] {
			continue
		}
		if e := matchAt(terms, w, 0, s); e >= 0 {
			out = append(out, [2]int{s, e})
		}
	}
	return out
}

func matchAt(terms, w []string, ti, wi int) int {
	for ti < len(terms) {
		if terms[ti] == wildcard {
			for n := 1; n <= maxWildcard && wi+n <= len(w); n++ {
				if e := matchAt(terms, w, ti+1, wi+n); e >= 0 {
					return e
				}
			}
			return -1
		}
		if wi >= len(w) || w[wi] != terms[ti] {
			return -1
		}
		ti, wi = ti+1, wi+1
	}
	return wi
}
