package main

import (
	"archive/tar"
	"bytes"
	"fmt"
	"io"
	"sort"
)

// linuxUnits are the service units a Linux archive carries under its top
// folder, from release/systemd: the stand-alone mode's service, and the panel
// mode's service with its two socket units (release/RELEASE.md, "The service
// units").
var linuxUnits = []string{
	"systemd/celikdbmanager.service",
	"systemd/celikdbmanager-panel.service",
	"systemd/celikdbmanager-panel-http.socket",
	"systemd/celikdbmanager-panel-control.socket",
}

// maxUnit bounds a unit file read from an archive.
const maxUnit = 64 << 10

// unitCheck collects the units an archive holds while it is read.
type unitCheck map[string]bool

// isUnit says whether rel, a name under the top folder, is one of linuxUnits.
func isUnit(rel string) bool {
	for _, u := range linuxUnits {
		if rel == u {
			return true
		}
	}
	return false
}

// take checks one unit's entry: a regular file of mode 0644, of text with
// LF line ends only (systemd.syntax(7) reads a line to its newline; a carriage
// return would be part of a value).
func (u unitCheck) take(rel string, hdr *tar.Header, r io.Reader) error {
	if hdr.Mode != 0o644 {
		return fmt.Errorf("the unit %s has mode %o, not 644", rel, hdr.Mode)
	}
	if hdr.Size <= 0 || hdr.Size > maxUnit {
		return fmt.Errorf("the unit %s is empty or larger than 64 KiB", rel)
	}
	data, err := io.ReadAll(io.LimitReader(r, maxUnit))
	if err != nil {
		return err
	}
	if bytes.IndexByte(data, '\r') >= 0 {
		return fmt.Errorf("the unit %s has carriage returns", rel)
	}
	u[rel] = true
	return nil
}

// missing says which units a Linux archive lacks, none for another system.
func (u unitCheck) missing(goos string) []string {
	if goos != "linux" {
		return nil
	}
	var out []string
	for _, name := range linuxUnits {
		if !u[name] {
			out = append(out, name)
		}
	}
	sort.Strings(out)
	return out
}
