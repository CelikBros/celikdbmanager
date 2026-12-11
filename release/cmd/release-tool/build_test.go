package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

// The tests in this file run release/build.sh itself with stand-ins for the
// version control, the toolchains and the release tool on PATH: what the
// script does with the output folder when a check refuses the archive is the
// script's own, and no stand-in decides it.

// stubs writes the stand-ins into bin and the tree of a commit into root.
// The release tool's stand-in refuses the archive when CDM_TEST_REFUSE is
// set, after it has written the checksum and the manifest (the real check
// writes them only after it passes; a stand-in that writes them first proves
// that the script removes them too).
func stubs(t *testing.T, bin, root string) {
	t.Helper()
	script := func(name, body string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(bin, name), []byte("#!/bin/sh\n"+body), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	// arg prints the value after -o.
	const arg = `arg() { want=$1; shift; while [ $# -gt 0 ]; do [ "$1" = "$want" ] && { printf '%s' "$2"; return; }; shift; done; }
`
	script("git", arg+`case "$1" in
rev-parse) case "$2" in --show-toplevel) printf '%s\n' "$CDM_TEST_ROOT" ;; *) echo 0123456789abcdef0123456789abcdef01234567 ;; esac ;;
status|ls-files) ;;
log) echo 1700000000 ;;
*) echo "git stand-in: $*" >&2; exit 1 ;;
esac
`)
	script("go", arg+`case "$1" in
env) case "$2" in GOVERSION) echo go9.9.9 ;; GOEXE) echo ;; *) echo /none ;; esac ;;
build) o=$(arg -o "$@"); case "$o" in *release-tool*) cp "$CDM_TEST_BIN/tool" "$o" ;; *) echo program >"$o" ;; esac ;;
*) echo "go stand-in: $*" >&2; exit 1 ;;
esac
`)
	script("node", "echo v1\n")
	script("npm", `case "$1" in
--version) echo 1 ;;
ci) ;;
run) mkdir -p ../internal/webui/dist && echo screens >../internal/webui/dist/index.html && echo '{}' >"$CDM_BUNDLE_ACCOUNT" ;;
esac
`)
	script("tool", arg+`case "$1" in
notices|pack) o=$(arg -o "$@"); echo "$1" >"$o" ;;
manifest) for a; do :; done
	echo sum >"$a.sha256"; echo manifest >"${a%.tar.gz}.manifest"
	[ -z "$CDM_TEST_REFUSE" ] || { echo "refused: the archive" >&2; exit 1; } ;;
esac
`)
	writeTree(t, root, map[string]string{
		"go.mod":                                 "module x\n\ngo 9.9.9\n",
		"release/toolchain":                      "node=v1\nnpm=1\n",
		"LICENSE":                                "licence\n",
		"web/package.json":                       "{}\n",
		"release/systemd/celikdbmanager.service": "",
		"release/systemd/celikdbmanager-panel.service":        "",
		"release/systemd/celikdbmanager-panel-http.socket":    "",
		"release/systemd/celikdbmanager-panel-control.socket": "",
		"internal/webui/dist/.gitkeep":                        "",
		// The export's stand-in: the tree as it is, into the folder the
		// script names. What the real export checks is its own tests' matter.
		"release/export.sh": "mkdir \"$2\" && (cd \"$CDM_TEST_ROOT\" && tar -cf - .) | (cd \"$2\" && tar -xf -)\n",
	}, time.Now())
}

// TestABuildRefusedByItsCheckLeavesNothingInTheOutputFolder: the archive the
// check refuses is removed with its checksum and manifest, the output folder
// too when the run made it, and a file that was there before stays; the
// control, a run the check accepts, keeps its three files, and a run refused
// because they exist removes none of them.
func TestABuildRefusedByItsCheckLeavesNothingInTheOutputFolder(t *testing.T) {
	sh, err := exec.LookPath("sh")
	if err != nil {
		t.Skip("no sh on this computer")
	}
	script, err := filepath.Abs("../../build.sh")
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	bin, root, tmp := filepath.Join(dir, "bin"), filepath.Join(dir, "root"), filepath.Join(dir, "tmp")
	for _, d := range []string{bin, root, tmp} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	stubs(t, bin, root)
	build := func(out string, refuse bool) (string, error) {
		t.Helper()
		cmd := exec.Command(sh, filepath.ToSlash(script), "v1.2.3", filepath.ToSlash(out))
		cmd.Env = append(os.Environ(),
			"PATH="+bin+string(os.PathListSeparator)+os.Getenv("PATH"),
			"CDM_TEST_ROOT="+filepath.ToSlash(root),
			"CDM_TEST_BIN="+filepath.ToSlash(bin),
			"TMPDIR="+filepath.ToSlash(tmp))
		if refuse {
			cmd.Env = append(cmd.Env, "CDM_TEST_REFUSE=1")
		}
		got, err := cmd.CombinedOutput()
		return string(got), err
	}
	names := func(out string) []string {
		t.Helper()
		entries, err := os.ReadDir(out)
		if err != nil {
			t.Fatal(err)
		}
		var got []string
		for _, e := range entries {
			got = append(got, e.Name())
		}
		return got
	}
	files := []string{"celikdbmanager-v1.2.3-linux-amd64.manifest", "celikdbmanager-v1.2.3-linux-amd64.tar.gz",
		"celikdbmanager-v1.2.3-linux-amd64.tar.gz.sha256"}

	made := filepath.Join(dir, "made")
	if got, err := build(made, true); err == nil || !strings.Contains(got, "refused: the archive") {
		t.Fatalf("the refused build: %v\n%s", err, got)
	}
	if _, err := os.Stat(made); !os.IsNotExist(err) {
		t.Errorf("the output folder the refused run made is still there (%v): %v", err, names(made))
	}

	kept := filepath.Join(dir, "kept")
	if err := os.MkdirAll(kept, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(kept, "earlier"), nil, 0o644); err != nil {
		t.Fatal(err)
	}
	if got, err := build(kept, true); err == nil {
		t.Fatalf("the refused build in a folder that exists ran: %s", got)
	}
	if got := names(kept); !slices.Equal(got, []string{"earlier"}) {
		t.Errorf("after the refused run the folder holds %v, want only the file that was there", got)
	}
	if got, err := build(kept, false); err != nil {
		t.Fatalf("the control: %v\n%s", err, got)
	}
	want := append([]string{"earlier"}, files...)
	slices.Sort(want)
	if got := names(kept); !slices.Equal(got, want) {
		t.Errorf("after the accepted run the folder holds %v, want %v", got, want)
	}
	if got, err := build(kept, false); err == nil || !strings.Contains(got, "exists; the files of a version are never replaced") {
		t.Fatalf("a second run into the same folder: %v\n%s", err, got)
	}
	if got := names(kept); !slices.Equal(got, want) {
		t.Errorf("the run refused for files that exist left the folder %v, want %v", got, want)
	}
	entries, _ := os.ReadDir(tmp)
	if len(entries) != 0 {
		t.Errorf("the runs left %d entries in the temporary folder", len(entries))
	}
}
