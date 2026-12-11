package httpapi

import (
	"crypto/rand"
	"encoding/binary"
	"encoding/json"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"testing"

	"golang.org/x/crypto/argon2"
	"golang.org/x/crypto/chacha20poly1305"

	"github.com/CelikBros/celikdbmanager/internal/core/standalone"
)

// --- stores written by hand -------------------------------------------------
//
// Some tests need a store the program never writes: one past its bounds, or
// one whose record was changed and sealed again by somebody who holds the
// password. Such a store is written here by hand, as that person could: the
// list is sealed again under the data key opened with adminPassword.
//
// The store package's own sealing is not reachable from this package (it
// exports none, and a test file of another package is not compiled with this
// one), and an export only for tests would be a way to seal a store that the
// program does not need. So the file's format is written out here a second
// time, from the store package's description of it (listAD, dataKeyAD). If
// the two drift apart, the store does not open (store_changed at the sign-in)
// and the tests that use this fail; they cannot pass with a seal the program
// would not check.

// storedSecret is a sealed secret as the store file holds it.
type storedSecret struct {
	Nonce  []byte `json:"nonce"`
	Sealed []byte `json:"sealed"`
}

// handFile is the store file as it is written.
type handFile struct {
	Format int `json:"format"`
	Key    struct {
		KDF    string `json:"kdf"`
		Params struct {
			Time      uint32 `json:"time"`
			MemoryKiB uint32 `json:"memory_kib"`
			Threads   uint8  `json:"threads"`
		} `json:"params"`
		Salt   []byte `json:"salt"`
		Nonce  []byte `json:"nonce"`
		Sealed []byte `json:"sealed"`
	} `json:"key"`
	Connections []storedRecord `json:"connections"`
	List        *storedSecret  `json:"list"`
}

// setUpStore sets the store in dir up through the API with adminPassword, and
// saves n connections through it (see env.connection); it returns their
// identifiers. The sign-in it made is ended.
func setUpStore(t *testing.T, dir string, n int) []string {
	t.Helper()
	first := newEnvAt(t, dir, nil)
	first.setUp()
	var ids []string
	for range n {
		ids = append(ids, first.connection())
	}
	first.auth.EndAll()
	return ids
}

// rewriteStore reads the store file in dir (set up with adminPassword), puts
// the connections change returns in the place of its connections, seals the
// list again under its data key, and writes it back. With raw, the file is
// written without the escaping encoding/json does of '<', as a hand would.
func rewriteStore(t *testing.T, dir string, raw bool, change func([]storedRecord) []storedRecord) {
	t.Helper()
	path := filepath.Join(dir, standalone.StoreFile)
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var f handFile
	if err := json.Unmarshal(data, &f); err != nil {
		t.Fatal(err)
	}
	if f.Format != standalone.FormatVersion || f.Key.KDF != "argon2id" {
		t.Fatalf("a store of format %d, key %q", f.Format, f.Key.KDF)
	}
	p := f.Key.Params
	wrapping := argon2.IDKey([]byte(adminPassword), f.Key.Salt, p.Time, p.MemoryKiB, p.Threads, chacha20poly1305.KeySize)
	key := openSealed(t, wrapping, f.Key.Nonce, f.Key.Sealed, []byte("cdm-data-key\x00"+strconv.Itoa(f.Format)))
	f.Connections = change(f.Connections)
	nonce := make([]byte, chacha20poly1305.NonceSizeX)
	if _, err := rand.Read(nonce); err != nil {
		t.Fatal(err)
	}
	aead, err := chacha20poly1305.NewX(key)
	if err != nil {
		t.Fatal(err)
	}
	f.List = &storedSecret{Nonce: nonce, Sealed: aead.Seal(nil, nonce, nil, handListAD(f))}
	if data, err = json.Marshal(f); err != nil {
		t.Fatal(err)
	}
	if raw {
		data = []byte(strings.ReplaceAll(string(data), `<`, "<"))
	}
	if err := os.WriteFile(path, data, 0o600); err != nil {
		t.Fatal(err)
	}
}

func openSealed(t *testing.T, key, nonce, sealed, ad []byte) []byte {
	t.Helper()
	aead, err := chacha20poly1305.NewX(key)
	if err != nil {
		t.Fatal(err)
	}
	plain, err := aead.Open(nil, nonce, sealed, ad)
	if err != nil {
		t.Fatalf("the data key did not open with adminPassword: %v", err)
	}
	return plain
}

// handListAD is the store's list's associated data: the format, then each
// connection's identifier, name, version, driver, values sorted by key (with
// their number) and secrets sorted by field (with their number), each text
// led by its length.
func handListAD(f handFile) []byte {
	text := func(b []byte, s string) []byte {
		return append(binary.AppendUvarint(b, uint64(len(s))), s...)
	}
	sorted := func(n int, each func(func(string))) []string {
		keys := make([]string, 0, n)
		each(func(k string) { keys = append(keys, k) })
		sort.Strings(keys)
		return keys
	}
	b := binary.AppendUvarint([]byte("cdm-list\x00"), uint64(f.Format))
	for _, c := range f.Connections {
		b = text(b, c.ID)
		b = text(b, c.Name)
		b = binary.AppendUvarint(b, c.Version)
		b = text(b, c.Driver)
		keys := sorted(len(c.Values), func(add func(string)) {
			for k := range c.Values {
				add(k)
			}
		})
		b = binary.AppendUvarint(b, uint64(len(keys)))
		for _, k := range keys {
			b = text(text(b, k), c.Values[k])
		}
		fields := sorted(len(c.Secrets), func(add func(string)) {
			for k := range c.Secrets {
				add(k)
			}
		})
		b = binary.AppendUvarint(b, uint64(len(fields)))
		for _, k := range fields {
			b = text(text(text(b, k), string(c.Secrets[k].Nonce)), string(c.Secrets[k].Sealed))
		}
	}
	return b
}
