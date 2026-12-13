package transfer

import (
	"os"

	"github.com/CelikBros/celikdbmanager/internal/engine"
)

// handedFiles are a command's files (engine.CommandFile) as LocalRunner hands
// them to the program: on Linux as files in memory the program inherits
// (handFiles in handed_linux.go), elsewhere as private files in the data
// directory (writeFiles).
type handedFiles struct {
	// paths is the path the program is told for each file, by its name.
	paths map[string]string
	// extra are the descriptors the program inherits (exec.Cmd.ExtraFiles):
	// the one at index i is the program's descriptor 3+i. The runner's own
	// copies are closed once the program has started (started).
	extra []*os.File
	// disk are the files written in the data directory, removed by release.
	disk []string
}

// started closes the runner's copies of the descriptors the program inherited:
// the program holds its own from its start.
func (h *handedFiles) started() {
	for _, f := range h.extra {
		_ = f.Close()
	}
	h.extra = nil
}

// release closes what is still open and removes every file written, whatever
// happened to the run.
func (h *handedFiles) release() {
	h.started()
	for _, p := range h.disk {
		_ = os.Remove(p)
	}
	h.disk = nil
}

// writeFiles writes each file as a private file in dir (WritePrivate: mode
// 0600, a name of the runner's own making with EndingPrivate). A file that
// could not be written leaves none of them behind.
func writeFiles(dir string, files []engine.CommandFile) (*handedFiles, error) {
	h := &handedFiles{paths: make(map[string]string, len(files))}
	for _, f := range files {
		p, err := WritePrivate(dir, []byte(f.Content.Reveal()))
		if err != nil {
			h.release()
			return nil, err
		}
		h.disk = append(h.disk, p)
		h.paths[f.Name] = p
	}
	return h, nil
}
