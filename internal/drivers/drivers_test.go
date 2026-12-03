package drivers

import (
	"flag"
	"os"
	"strings"
	"testing"
)

var update = flag.Bool("update", false, "rewrite docs/FEATURES.md from the drivers' answers")

func TestEveryDriverRegisters(t *testing.T) {
	reg, err := Registry()
	if err != nil {
		t.Fatal(err)
	}
	if len(reg.Drivers()) != len(All()) {
		t.Fatalf("%d drivers registered, %d built in", len(reg.Drivers()), len(All()))
	}
}

// The table in the documents is the drivers' own answers and nothing else.
func TestTheFeatureTableInTheDocumentsIsTheGeneratedOne(t *testing.T) {
	const path = "../../docs/FEATURES.md"
	want := FeaturesDocument()
	if *update {
		if err := os.WriteFile(path, []byte(want), 0o644); err != nil {
			t.Fatal(err)
		}
		return
	}
	got, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("%v (run: go test ./internal/drivers -update)", err)
	}
	// A Windows checkout may hand the file over with CRLF line ends.
	if strings.ReplaceAll(string(got), "\r\n", "\n") != want {
		t.Fatal("docs/FEATURES.md differs from the drivers' answers (run: go test ./internal/drivers -update)")
	}
}
