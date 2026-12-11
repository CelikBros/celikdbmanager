package standalone

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/CelikBros/celikdbmanager/internal/core/coretest"
)

// A write takes its steps in the order writeSteps names (on Windows without
// the directory's flush): the temporary file is flushed and closed before it
// replaces the store, and at the replace it holds the whole new store. That a
// flush is a flush to the disk, the program cannot see from inside; this
// holds the order of the steps and that each comes before the replace.
func TestAWriteTakesItsStepsInOrder(t *testing.T) {
	s, dir := newStore(t)
	key, err := s.SetUp(adminPassword)
	if err != nil {
		t.Fatal(err)
	}
	var took []string
	var atReplace storeFile
	writeStep = func(step string) error {
		took = append(took, step)
		if step == "replace" {
			names, _ := filepath.Glob(filepath.Join(dir, ".store-*.tmp"))
			if len(names) != 1 {
				return fmt.Errorf("at the replace: %v", names)
			}
			data, err := os.ReadFile(names[0])
			if err != nil {
				return err
			}
			return json.Unmarshal(data, &atReplace)
		}
		return nil
	}
	_, err = s.Create(key, Draft{Name: "main", Driver: coretest.ID, Values: map[string]string{}})
	writeStep = nil
	if err != nil {
		t.Fatal(err)
	}
	want := writeSteps
	if runtime.GOOS == "windows" {
		want = writeSteps[:len(writeSteps)-1]
	}
	if strings.Join(took, " ") != strings.Join(want, " ") {
		t.Fatalf("the steps: %v, want %v", took, want)
	}
	if len(atReplace.Connections) != 1 || atReplace.Connections[0].Name != "main" || atReplace.List == nil {
		t.Fatalf("the temporary file at the replace: %+v", atReplace)
	}
}
