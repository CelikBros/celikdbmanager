package transfer

import (
	"bytes"
	"errors"
	"io"
	"strings"
	"testing"
	"testing/iotest"

	"github.com/CelikBros/celikdbmanager/internal/engine"
)

// The expanded file is bounded by "at most MaxExpanded": a file that expands
// to exactly the bound is read whole, one byte more is refused, whatever the
// sizes the reader is asked for.
func TestTheExpandedBoundIsAtMost(t *testing.T) {
	const bound = 100
	for _, c := range []struct {
		size    int
		refused bool
	}{{0, false}, {1, false}, {bound - 1, false}, {bound, false}, {bound + 1, true}, {3 * bound, true}} {
		for _, chunk := range []int{1, 7, bound, bound + 1, 4096} {
			for _, name := range []string{"plain", "one byte at a time", "data with EOF"} {
				var src io.Reader = strings.NewReader(strings.Repeat("x", c.size))
				switch name {
				case "one byte at a time":
					src = iotest.OneByteReader(src)
				case "data with EOF":
					src = iotest.DataErrReader(src)
				}
				b := &boundedReader{r: src, left: bound}
				var got bytes.Buffer
				buf := make([]byte, chunk)
				var err error
				for {
					var n int
					n, err = b.Read(buf)
					got.Write(buf[:n])
					if err != nil {
						break
					}
				}
				if c.refused {
					if !errors.Is(err, ErrTooLarge) {
						t.Errorf("%d bytes, chunk %d, %s: %v, want refused", c.size, chunk, name, err)
					}
					if got.Len() > bound {
						t.Errorf("%d bytes, chunk %d, %s: %d bytes handed on past the bound", c.size, chunk, name, got.Len())
					}
					if _, again := b.Read(buf); !errors.Is(again, ErrTooLarge) {
						t.Errorf("%d bytes, chunk %d, %s: a read after the refusal gave %v", c.size, chunk, name, again)
					}
					continue
				}
				if err != io.EOF || got.Len() != c.size {
					t.Errorf("%d bytes, chunk %d, %s: read %d bytes, ended with %v; want all and EOF", c.size, chunk, name, got.Len(), err)
				}
			}
		}
	}
}

// A version is new enough at the check's least, or in one of its older
// release series at that series' least: the leading numbers name the series,
// the last is compared.
func TestAVersionIsNewEnoughByItsSeries(t *testing.T) {
	check := engine.VersionCheck{Pattern: `^p ([0-9]+)\.([0-9]+)\.([0-9]+)$`, Least: []int{11, 4, 2},
		Series: [][]int{{10, 6, 18}, {10, 11, 8}}}
	for version, want := range map[string]bool{
		"11.4.2": true, "11.4.1": false, "12.0.0": true, "10.11.8": true, "10.11.14": true, "10.11.7": false,
		"10.6.18": true, "10.6.17": false, "10.10.20": false, "10.5.30": false, "11.3.9": false,
	} {
		if found, ok := Version("p "+version, check); ok != want || found != version {
			t.Errorf("%s: read %q, new enough %v, want %v", version, found, ok, want)
		}
	}
	var old *OldError
	err := error(&OldError{Program: "p", Found: "10.11.7", Least: "11.4.2", Series: seriesText(check.Series)})
	if !errors.As(err, &old) || !strings.Contains(err.Error(), "10.6.18, 10.11.8") {
		t.Errorf("the words: %v", err)
	}
}
