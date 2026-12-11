package main

import (
	"bytes"
	"debug/elf"
	"encoding/binary"
	"fmt"
	"sort"
	"strings"
)

const (
	// screensVar is the variable that embeds the screens
	// (internal/webui/webui.go: //go:embed all:dist).
	screensVar = "github.com/CelikBros/celikdbmanager/internal/webui.dist"
	// screensDir is the folder the variable embeds; the embedded names
	// start with it.
	screensDir = "dist"
	// maxEmbedded bounds the number of embedded entries read.
	maxEmbedded = 100000
)

// embeddedScreens reads the files and folders the program embeds as its
// screens, from the program itself, without starting it: the paths under
// screensDir of the files, with their contents, and of the folders ("" for
// screensDir itself).
//
// The layout read is the toolchain's own: embed.FS is one pointer to a
// []file, and a file is a name string, a data string and a 16-byte hash
// (GOROOT/src/embed/embed.go, types FS and file); the compiler writes the
// slice header and, just past it, the entries, a folder's name (screensDir
// itself among them) ending in "/" with no data
// (GOROOT/src/cmd/compile/internal/staticdata/embed.go, WriteEmbed). A Go
// string is a data pointer and a length (8 bytes each here). The hash is
// not read: the compiler makes it with a function of its own
// (GOROOT/src/cmd/internal/hash), which is not the one embed.go names. The
// archive check runs only with the toolchain the program was built with
// (inspectProgram), every size read is bounded, and what is read is
// compared byte for byte with the archive (sameScreens): a misread makes the
// check refuse, never pass.
func embeddedScreens(f *elf.File) (files map[string][]byte, dirs map[string]bool, err error) {
	addr, err := elfSymbol(f, screensVar)
	if err != nil {
		return nil, nil, err
	}
	ptr, err := elfRead(f, addr, 8)
	if err != nil {
		return nil, nil, err
	}
	sliceAt := binary.LittleEndian.Uint64(ptr)
	header, err := elfRead(f, sliceAt, 24)
	if err != nil {
		return nil, nil, err
	}
	data, n := binary.LittleEndian.Uint64(header[:8]), binary.LittleEndian.Uint64(header[8:16])
	if n == 0 || n > maxEmbedded {
		return nil, nil, fmt.Errorf("the embedded screens' list is not in the layout of this toolchain (%d entries)", n)
	}
	const entry = 48
	list, err := elfRead(f, data, n*entry)
	if err != nil {
		return nil, nil, err
	}
	files, dirs = map[string][]byte{}, map[string]bool{}
	for i := uint64(0); i < n; i++ {
		e := list[i*entry : (i+1)*entry]
		name, err := elfBytes(f, binary.LittleEndian.Uint64(e[0:8]), binary.LittleEndian.Uint64(e[8:16]), 4096)
		if err != nil {
			return nil, nil, err
		}
		content, err := elfBytes(f, binary.LittleEndian.Uint64(e[16:24]), binary.LittleEndian.Uint64(e[24:32]), 64<<20)
		if err != nil {
			return nil, nil, err
		}
		rel, ok := strings.CutPrefix(string(name), screensDir+"/")
		if !ok {
			return nil, nil, fmt.Errorf("the program embeds %q, not a name under %s", name, screensDir)
		}
		if rel == "" || strings.HasSuffix(rel, "/") {
			dirs[strings.TrimSuffix(rel, "/")] = true
			continue
		}
		files[rel] = content
	}
	return files, dirs, nil
}

// sameScreens refuses a program whose embedded screens are not exactly the
// archive's screens/: the same folders, the same files, the same bytes.
func sameScreens(f *elf.File, files map[string][]byte, dirs map[string]bool) error {
	embFiles, embDirs, err := embeddedScreens(f)
	if err != nil {
		return fmt.Errorf("the program's embedded screens cannot be read: %w", err)
	}
	if d := diff(keys(embFiles), keys(files)); d != "" {
		return fmt.Errorf("the archive's screens are not the files the program embeds: %s", d)
	}
	for name, content := range embFiles {
		if !bytes.Equal(content, files[name]) {
			return fmt.Errorf("the archive's file %q under screens/ differs from the file the program embeds", name)
		}
	}
	if d := diff(keys(embDirs), keys(dirs)); d != "" {
		return fmt.Errorf("the archive's screens are not the folders the program embeds: %s", d)
	}
	return nil
}

func keys[V any](m map[string]V) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

// diff names the first name the embedded set has and the archive lacks, or
// the other way round; "" when both lists are the same.
func diff(embedded, archive []string) string {
	in := map[string]bool{}
	for _, a := range archive {
		in[a] = true
	}
	for _, e := range embedded {
		if !in[e] {
			return fmt.Sprintf("the program embeds %q, the archive lacks it", e)
		}
		delete(in, e)
	}
	for _, a := range archive {
		if in[a] {
			return fmt.Sprintf("the archive holds %q, the program does not embed it", a)
		}
	}
	return ""
}

// elfSymbol is the address of a symbol of the program.
func elfSymbol(f *elf.File, name string) (uint64, error) {
	syms, err := f.Symbols()
	if err != nil {
		return 0, fmt.Errorf("no symbol table: %w", err)
	}
	for _, s := range syms {
		if s.Name == name {
			return s.Value, nil
		}
	}
	return 0, fmt.Errorf("no symbol %s", name)
}

// elfBytes reads n bytes at addr, at most limit; no bytes need no address.
func elfBytes(f *elf.File, addr, n, limit uint64) ([]byte, error) {
	if n > limit {
		return nil, fmt.Errorf("%d bytes at %#x is more than %d", n, addr, limit)
	}
	if n == 0 {
		return []byte{}, nil
	}
	return elfRead(f, addr, n)
}
