package main

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"errors"
	"flag"
	"fmt"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"strings"
	"time"
)

// pack writes DIR as a gzip-compressed tar archive whose bytes depend on the
// files' names and contents only: entries in byte order of their names, the
// top folder named as DIR, every time the given one (the commit's time),
// owner and group 0 with no names, mode 0755 for folders and the named
// executables and 0644 for every other file, no extended headers, and a gzip
// header with no name, no time and the same compression level always. A
// link, a device or any other kind of entry is refused.
func pack(args []string) error {
	fl := flag.NewFlagSet("pack", flag.ExitOnError)
	mtime := fl.Int64("mtime", -1, "the time of every entry, in seconds since 1970 (the commit's time)")
	execs := fl.String("exec", "", "comma-separated paths, under DIR, of the files that are programs")
	out := fl.String("o", "", "the archive to write; it must not exist")
	_ = fl.Parse(args)
	if fl.NArg() != 1 || *mtime < 0 || *out == "" {
		usage()
	}
	data, err := packDir(fl.Arg(0), time.Unix(*mtime, 0).UTC(), strings.Split(*execs, ","))
	if err != nil {
		return err
	}
	return createNew(*out, data)
}

func packDir(dir string, mtime time.Time, execs []string) ([]byte, error) {
	root := filepath.Base(filepath.Clean(dir))
	if root == "." || root == string(filepath.Separator) || strings.ContainsAny(root, `\/`) {
		return nil, fmt.Errorf("%s is not a folder to pack", dir)
	}
	isExec := map[string]bool{}
	for _, e := range execs {
		if e != "" {
			isExec[path.Clean(e)] = true
		}
	}
	var buf bytes.Buffer
	gz, err := gzip.NewWriterLevel(&buf, gzip.BestCompression)
	if err != nil {
		return nil, err
	}
	tw := tar.NewWriter(gz)
	seenExec := map[string]bool{}
	// WalkDir visits entries in lexical order of their names, so the order
	// does not depend on the file system.
	err = filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(dir, p)
		if err != nil {
			return err
		}
		rel = filepath.ToSlash(rel)
		name := root
		if rel != "." {
			name = root + "/" + rel
		}
		hdr := &tar.Header{Name: name, ModTime: mtime, Format: tar.FormatUSTAR}
		switch {
		case d.Type().IsDir():
			hdr.Typeflag, hdr.Name, hdr.Mode = tar.TypeDir, name+"/", 0o755
			return tw.WriteHeader(hdr)
		case d.Type().IsRegular():
			content, err := os.ReadFile(p)
			if err != nil {
				return err
			}
			hdr.Typeflag, hdr.Size, hdr.Mode = tar.TypeReg, int64(len(content)), 0o644
			if isExec[rel] {
				hdr.Mode = 0o755
				seenExec[rel] = true
			}
			if err := tw.WriteHeader(hdr); err != nil {
				return err
			}
			_, err = tw.Write(content)
			return err
		default:
			return fmt.Errorf("%s is neither a folder nor a regular file", p)
		}
	})
	if err != nil {
		return nil, err
	}
	for e := range isExec {
		if !seenExec[e] {
			return nil, fmt.Errorf("the program %s is not in %s", e, dir)
		}
	}
	if err := tw.Close(); err != nil {
		return nil, err
	}
	if err := gz.Close(); err != nil {
		return nil, err
	}
	if buf.Len() == 0 {
		return nil, errors.New("the archive is empty")
	}
	return buf.Bytes(), nil
}
