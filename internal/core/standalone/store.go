// Package standalone is what the tool needs when it runs on its own: the
// first-run setup, the administrator password, the encrypted store of saved
// connections and the browser's sign-in.
//
// Inside CelikPanel none of this is used: the panel lets the person in and
// hands over the connections, and the tool stores nothing.
package standalone

import (
	"bytes"
	"crypto/rand"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"sync"

	"golang.org/x/crypto/argon2"
	"golang.org/x/crypto/chacha20poly1305"

	"github.com/CelikBros/celikdbmanager/internal/engine"
)

// FormatVersion is the version of the store file's format. It is part of the
// associated data of every sealed value, so a value sealed under one format is
// never read as another.
//
// Format 2 seals the list of connections as a whole (see listAD): which
// connections there are, in which order, and every field of each, its name and
// version included. It is the only format this version reads. Format 1, which
// sealed no name, version or list, was written only by versions from before
// the first release; such a store is refused when it is opened, and is not
// taken over: taking it over would seal, without a word, whatever had been
// changed in it outside the program.
const FormatVersion = 2

// StoreFile is the name of the store inside the data directory.
const StoreFile = "store.json"

// KDF holds the Argon2id parameters that turn the administrator password into
// the key that wraps the data key.
type KDF struct {
	Time      uint32 `json:"time"`
	MemoryKiB uint32 `json:"memory_kib"`
	Threads   uint8  `json:"threads"`
}

// RecommendedKDF is the second recommended option of RFC 9106, section 4, for
// when the first (2 GiB of memory) is too much: Argon2id, 3 passes, 64 MiB of
// memory, 4 lanes, a 128-bit salt and a 256-bit tag.
var RecommendedKDF = KDF{Time: 3, MemoryKiB: 64 * 1024, Threads: 4}

const (
	saltSize = 16
	keySize  = chacha20poly1305.KeySize // 32 bytes
)

// The bounds a stored KDF must lie within. They keep a damaged store file from
// asking for days of work or gigabytes of memory at every sign-in.
func (k KDF) valid() bool {
	return k.Time >= 1 && k.Time <= 16 && k.MemoryKiB >= 8*uint32(k.Threads) &&
		k.MemoryKiB <= 1024*1024 && k.Threads >= 1
}

// The bounds of the store. A person who saves connections by hand never meets
// them; without them a signed-in client could grow the store, every save
// (which rewrites the whole file), the program's memory and the list answer
// without end (the seventh review's finding: 40 connections with a 1 MB host
// made a 40 MB store and a 40 MB list answer).
//
// What each bounds:
//
//   - MaxSaved: how many connections a save may leave in the store. A store
//     that holds more already (made by an older version, or by hand) opens,
//     and every one of its connections can be read, edited and deleted; only a
//     new one is refused.
//   - MaxValueBytes, MaxSecretBytes: each value of a connection (its name, a
//     host, a port, a database, a user, a file path) and each secret, as sent.
//     A host name is at most 253 bytes, a path on Linux 4,096 with every
//     directory, a password a few dozen; the name the screens take is at most
//     200 characters (800 bytes).
//   - MaxRecordBytes: the whole connection as it is stored, measured as
//     encoding/json writes it without indentation, secrets sealed. Through the
//     API it is not met (a driver's form has a few fields, each at most
//     MaxValueBytes, which JSON escaping makes at most six times longer); it is
//     there for a driver with a form of many fields.
//   - MaxFields: how many values and secrets one connection holds together.
//     A driver's connection form has at most eight fields today, and the API
//     takes only a form's own fields, so 64
//     leaves eight times that room for a driver with a larger form. It bounds
//     what one connection's maps hold in memory, which its length on disk
//     does not: a map entry takes about 70 to 150 bytes of memory, and a
//     value written as "k":"" seven bytes of file (the eighth review's
//     finding: one connection of 1.15 million empty values was 16.1 MB of
//     file and 89 MiB of memory). A store with a connection past it is
//     refused at start (ErrTooManyFields); a save past it is refused.
//   - MaxStoreBytes: the store file, as written and as read, and what the
//     connections cost (recordCost). OpenStore reads at most this many bytes
//     of the file and refuses a larger one, and refuses a store whose
//     connections cost more, changing nothing; a save after which either the
//     file as written or the cost would pass it is refused. The cost bounds
//     the list answer and the memory the connections take (see recordCost).
//
// The worst store within the other bounds: 200 connections of 64 KiB each,
// each with MaxFields values and secrets, cost about 14.9 MiB, under
// MaxStoreBytes, so such a store always opens and saves.
//
// Measured (Windows 11, Go 1.27.1, 4 December 2026): the connections of a store
// hold at most 0.73 of their cost in memory (connections of 29 secrets each,
// the most for their cost among the shapes TestAStoresMemoryIsBoundedByItsCost
// measures), so about 11.7 MiB at most for a store at MaxStoreBytes, and a
// list's copy of them at most 0.43 of it. Eight lists at once of the store
// whose list answer is the largest that opens (260 connections made past the
// other bounds, about 16 MB of answer each) peaked at 279 to 372 MiB of heap
// objects and 380 to 452 MiB in the runtime's total, 122 MiB live while
// written (see httpapi's server.go).
const (
	MaxSaved       = 200
	MaxValueBytes  = 1024
	MaxSecretBytes = 4096
	MaxRecordBytes = 64 << 10
	MaxFields      = 64
	MaxStoreBytes  = 16 << 20
)

// TooLongError refuses a draft one of whose values, or which as a whole, is
// longer than the store takes. Field is the value's key ("name" for the name);
// it is empty when the connection as a whole is too long. The error never holds
// the value.
type TooLongError struct {
	Field string
	// Limit is the bound passed, in bytes.
	Limit int
	// Stored says that the value past the bound is not one the draft
	// carries but a secret stored for the connection (by an older version)
	// that the edit would keep: it must be sent again, within the bound.
	Stored bool
}

func (e *TooLongError) Error() string {
	switch {
	case e.Field == "":
		return fmt.Sprintf("the connection as stored would be longer than %d bytes", e.Limit)
	case e.Stored:
		return fmt.Sprintf("a stored secret is longer than %d bytes", e.Limit)
	}
	return fmt.Sprintf("a value is longer than %d bytes", e.Limit)
}

// Errors of the store.
var (
	// ErrTooManyFields: the connection holds more than MaxFields values and
	// secrets together. A save is refused, changing nothing; a store that
	// holds such a connection is refused at start, left as it is.
	ErrTooManyFields = errors.New("a connection holds more values than the store takes")
	// ErrTooManySaved: the store holds MaxSaved connections or more, so a
	// new one is not saved. Nothing was changed.
	ErrTooManySaved = errors.New("the store holds as many connections as it may")
	// ErrStoreFull: the save would make the store larger than MaxStoreBytes
	// (only a store that already passes the other bounds gets there).
	// Nothing was changed.
	ErrStoreFull = errors.New("the store is full")
	// ErrStoreTooLarge: the store file is larger than OpenStore reads.
	ErrStoreTooLarge = errors.New("the store file is too large")
	ErrNotSetUp      = errors.New("no administrator password has been set")
	ErrAlreadySetUp  = errors.New("the administrator password is already set")
	ErrWrongPassword = errors.New("the password is wrong")
	ErrUnknown       = errors.New("there is no such connection")
	ErrDamaged       = errors.New("a value in the store cannot be read with this key")
	ErrKeyDropped    = errors.New("the data key has been dropped")
	// ErrEditedElsewhere: an edit was made from a version of the
	// connection that is no longer the stored one.
	ErrEditedElsewhere = errors.New("the connection was changed since the edit began")
	// ErrStoreChanged: the password is right, but the saved connections are
	// not as this program last wrote them (a name, a setting, a secret, a
	// version, or which connections there are and in which order, changed
	// outside the program). Nothing is opened.
	ErrStoreChanged   = errors.New("the store of saved connections was changed outside the program")
	errBadStoreFormat = errors.New("the store file is not in a format this version reads")
)

// The file, as written. Byte slices are written as standard base64.
type storeFile struct {
	Format      int          `json:"format"`
	Key         *wrappedKey  `json:"key"`
	Connections []storedConn `json:"connections"`
	// List seals the connections as a whole with the data key (see listAD):
	// an empty text whose tag authenticates them. Absent before setup.
	List *sealedValue `json:"list,omitempty"`
}

// wrappedKey is the data key, sealed with a key derived from the
// administrator password. There is no separate password hash: a password is
// right exactly when it opens this seal.
type wrappedKey struct {
	KDF    string `json:"kdf"`
	Params KDF    `json:"params"`
	Salt   []byte `json:"salt"`
	Nonce  []byte `json:"nonce"`
	Sealed []byte `json:"sealed"`
}

type storedConn struct {
	ID   string `json:"id"`
	Name string `json:"name"`
	// Version counts the connection's saves: 1 when it is made, one more
	// with every edit. A store written before versions existed reads as 0.
	Version uint64                 `json:"version"`
	Driver  string                 `json:"driver"`
	Values  map[string]string      `json:"values"`
	Secrets map[string]sealedValue `json:"secrets"`
}

type sealedValue struct {
	Nonce  []byte `json:"nonce"`
	Sealed []byte `json:"sealed"`
}

// Connection is a saved connection as the screens see it: never a secret,
// only the keys of the secrets that are set.
type Connection struct {
	ID   string
	Name string
	// Version is the connection's version (see Update).
	Version    uint64
	Driver     string
	Values     map[string]string
	SecretsSet []string
}

// Draft is a connection to save. Secrets holds the secrets the request
// carries: a key present with an empty secret clears the stored value, a key
// that is absent keeps it (on an edit).
type Draft struct {
	Name    string
	Driver  string
	Values  map[string]string
	Secrets engine.Secrets
}

// Store is the store file and its contents in memory. The secrets in it stay
// sealed; they are opened one connection at a time with the data key of a
// signed-in session.
type Store struct {
	path string
	kdf  KDF

	mu   sync.Mutex
	file storeFile
	// cost is the sum of recordCost over file.Connections, plus baseCost.
	cost int
	// gen counts the data keys the store has had since it was opened: one
	// more at each change of the data key (a password change). A DataKey carries the generation it belongs
	// to, and one of another generation writes and opens nothing.
	gen uint64
}

// baseCost is what a store counts with no connection: the store file's fixed
// part (its format, the wrapped key and the list's seal, about 350 bytes as
// this program writes them, at most 365 with the largest parameters a key may
// have) and the list answer's brackets and newline (3 bytes), with room.
const baseCost = 512

// Cost returns what the saved connections cost against MaxStoreBytes (see
// recordCost).
func (s *Store) Cost() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.cost
}

// What a connection's memory counts beside its length as written (see
// recordCost). Measured with Go 1.27.1 on 4 December 2026 (a connection read
// from the store, and the copy a list of the connections makes of it):
//
//   - recordMemory: the connection itself, its place in the store's list,
//     its identifier and the headers of its two maps: about 210 bytes held by
//     the store and 140 by a copy, for a connection whose file text is 109
//     bytes.
//   - entryMemory: one entry of a map: its slot (key and value, 32 bytes for
//     a value, 64 for a secret's two lists) in a table that may be half
//     empty after it grew, its control byte, and a secret's two buffers. The
//     most measured was 175 bytes an entry, for 29 secrets; its file text is
//     seven bytes or more.
//   - groupEntries: a map with any entry holds a group of eight slots, so
//     such a map counts at least eight entries (one secret holds about 620
//     bytes).
//
// The texts themselves (keys, values, sealed secrets) take no more memory than
// their file text, which is counted already. TestAStoresMemoryIsBoundedByItsCost
// holds it, for the store's own copy and for a list's.
const (
	recordMemory = 256
	entryMemory  = 192
	groupEntries = 8
)

// entries is what a map of n entries counts (see groupEntries).
func entries(n int) int {
	if n == 0 {
		return 0
	}
	return max(n, groupEntries)
}

// recordCost is what a stored connection counts against MaxStoreBytes: its
// length as encoding/json writes it without indentation, plus 5, plus the
// memory it takes beside that text (recordMemory and entryMemory).
//
// It bounds the connection's entry in the list answer (httpapi's
// connectionJSON, written by encoding/json with the same escaping): that entry
// writes the same identifier, name, version, driver and values, and in place of
// the sealed secrets ("secrets":{"key":{"nonce":"…","sealed":"…"}} or null)
// the list of their keys ("secrets_set":["key"] or []), which is never longer
// but for its key's 4 more letters; and one comma between entries. With the
// list's brackets and the newline after it (counted in baseCost), the list
// answer is at most the store's cost, so at most MaxStoreBytes (16 MiB),
// whatever store opened. TestTheListOfConnectionsIsBoundedByTheStore holds it.
//
// It bounds the memory the connection takes, in the store and in each copy a
// list of the connections makes (see recordMemory), so the connections of a
// store that opened hold at most MaxStoreBytes, and so does each list's copy.
// TestAStoresMemoryIsBoundedByItsCost holds it.
//
// And it bounds the connection's part of the store file as written: its text
// and a comma. With the file's fixed part counted in baseCost, the store file
// as this program writes it is never longer than the store's cost: both are
// written by encoding/json with the same escaping (a quote is two bytes in
// both, a control character or U+2028 six, and so is "<").
// TestTheFileAsWrittenIsNeverLongerThanTheCost holds it.
func recordCost(c storedConn) (int, error) {
	_, cost, err := measure(c)
	return cost, err
}

// measure returns a connection's length as written (what MaxRecordBytes
// bounds) and its cost (see recordCost).
func measure(c storedConn) (text, cost int, err error) {
	data, err := json.Marshal(c)
	if err != nil {
		return 0, 0, err
	}
	return len(data), len(data) + 5 + recordMemory + entryMemory*(entries(len(c.Values))+entries(len(c.Secrets))), nil
}

// checkDraft refuses a draft with a value or a secret longer than the store
// takes (see MaxValueBytes). The connection as a whole, and how many values it
// holds, are checked once it is sealed (see checkRecord).
func checkDraft(d Draft) error {
	if len(d.Name) > MaxValueBytes {
		return &TooLongError{Field: "name", Limit: MaxValueBytes}
	}
	keys := make([]string, 0, len(d.Values))
	for k := range d.Values {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		if len(d.Values[k]) > MaxValueBytes {
			return &TooLongError{Field: k, Limit: MaxValueBytes}
		}
	}
	keys = keys[:0]
	for k := range d.Secrets {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		if len(d.Secrets[k].Reveal()) > MaxSecretBytes {
			return &TooLongError{Field: k, Limit: MaxSecretBytes}
		}
	}
	return nil
}

// checkRecord returns what a connection about to be stored counts (see
// recordCost), or refuses it when it holds more than MaxFields values and
// secrets, or when, as stored, it passes MaxRecordBytes.
func checkRecord(c storedConn) (int, error) {
	if len(c.Values)+len(c.Secrets) > MaxFields {
		return 0, ErrTooManyFields
	}
	text, cost, err := measure(c)
	if err != nil {
		return 0, err
	}
	if text > MaxRecordBytes {
		return 0, &TooLongError{Limit: MaxRecordBytes}
	}
	return cost, nil
}

// checkKept refuses an edit that would keep a stored secret longer than
// MaxSecretBytes (stored by an older version): the person must type it again,
// within the bound. The draft's own secrets were checked already (checkDraft).
// A sealed secret is its text and the 16 bytes of its tag.
func checkKept(kept map[string]sealedValue) error {
	keys := make([]string, 0, len(kept))
	for k := range kept {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		if len(kept[k].Sealed)-chacha20poly1305.Overhead > MaxSecretBytes {
			return &TooLongError{Field: k, Limit: MaxSecretBytes, Stored: true}
		}
	}
	return nil
}

// OpenStore reads the store in dir, or starts an empty one if there is none.
// kdf is used when the administrator password is set; a store already set up
// keeps the parameters it was set up with.
func OpenStore(dir string, kdf KDF) (*Store, error) {
	if !kdf.valid() {
		return nil, errors.New("the key derivation parameters are out of bounds")
	}
	s := &Store{path: filepath.Join(dir, StoreFile), kdf: kdf, file: storeFile{Format: FormatVersion}, cost: baseCost}
	removeLeftovers(dir)
	data, err := readBounded(s.path)
	if errors.Is(err, fs.ErrNotExist) {
		return s, nil
	}
	if errors.Is(err, ErrStoreTooLarge) {
		return nil, fmt.Errorf("the store file %s is larger than %s, the most this program reads; it was left as it is: %w",
			s.path, mib(MaxStoreBytes), ErrStoreTooLarge)
	}
	if err != nil {
		return nil, err
	}
	// The format is read first, so that a store of another format is told
	// as such, whatever else it holds. Nothing is asked for and nothing is
	// changed: the file is left as it is.
	var format struct {
		Format int `json:"format"`
	}
	if err := json.Unmarshal(data, &format); err != nil {
		return nil, fmt.Errorf("the store file %s cannot be read: %w", s.path, errBadStoreFormat)
	}
	switch {
	case format.Format == 1:
		return nil, fmt.Errorf("the store file %s was written by a version from before the first release (store format 1), "+
			"which this version does not read; move the file out of %s to start again without saved connections "+
			"(the program deletes nothing): %w", s.path, dir, errBadStoreFormat)
	case format.Format != FormatVersion:
		return nil, fmt.Errorf("the store file %s has store format %d, which this version does not read (it reads "+
			"format %d only); open it with the version that wrote it, or move the file out of %s to start again "+
			"without saved connections (the program deletes nothing): %w",
			s.path, format.Format, FormatVersion, dir, errBadStoreFormat)
	}
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.DisallowUnknownFields()
	var f storeFile
	if err := dec.Decode(&f); err != nil {
		return nil, fmt.Errorf("the store file %s cannot be read: %w", s.path, errBadStoreFormat)
	}
	if f.Key != nil && (f.Key.KDF != "argon2id" || !f.Key.Params.valid() || len(f.Key.Salt) != saltSize) {
		return nil, fmt.Errorf("the store file %s holds a key this version cannot open: %w", s.path, errBadStoreFormat)
	}
	// Connections are saved only with the data key, so a store without a key
	// holds none. One that does was changed outside the program: taken as it
	// is, its connections would be set up again under a new password.
	if f.Key == nil && (len(f.Connections) > 0 || f.List != nil) {
		return nil, fmt.Errorf("the store file %s holds saved connections but no key; it was changed outside the "+
			"program, and was left as it is: %w", s.path, ErrStoreChanged)
	}
	// What the connections count is checked as well as the file's size: a
	// file written by hand, without the escaping this program writes, is
	// shorter on disk than the answers that repeat it, and a connection of
	// many short values takes far more memory than file (see recordCost).
	for _, c := range f.Connections {
		if n := len(c.Values) + len(c.Secrets); n > MaxFields {
			return nil, fmt.Errorf("the store file %s holds a connection with %d values and secrets, more than %d, the most "+
				"this program opens; it was left as it is: %w", s.path, n, MaxFields, ErrTooManyFields)
		}
		cost, err := recordCost(c)
		if err != nil {
			return nil, fmt.Errorf("the store file %s cannot be read: %w", s.path, errBadStoreFormat)
		}
		s.cost += cost
	}
	if s.cost > MaxStoreBytes {
		return nil, fmt.Errorf("the store file %s holds connections that, as this program writes and holds them, "+
			"pass %s, the most it opens; it was left as it is: %w", s.path, mib(MaxStoreBytes), ErrStoreTooLarge)
	}
	s.file = f
	return s, nil
}

// readBounded reads a whole file of at most MaxStoreBytes, and answers
// ErrStoreTooLarge, having read no more than one byte past the bound, for a
// larger one.
func readBounded(path string) ([]byte, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	data, err := io.ReadAll(io.LimitReader(f, MaxStoreBytes+1))
	if err != nil {
		return nil, err
	}
	if len(data) > MaxStoreBytes {
		return nil, ErrStoreTooLarge
	}
	return data, nil
}

func mib(n int) string { return strconv.Itoa(n>>20) + " MiB" }

// IsSetUp reports whether the administrator password has been set.
func (s *Store) IsSetUp() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.file.Key != nil
}

// DataKey is the key that seals the stored secrets. It lives only in the
// memory of a signed-in session and is wiped when that session ends.
type DataKey struct {
	mu  sync.RWMutex
	key *[keySize]byte
	// gen is the store's generation of data keys this one belongs to (see
	// Store.gen).
	gen uint64
}

// Drop wipes the key. Every later use answers ErrKeyDropped.
func (k *DataKey) Drop() {
	k.mu.Lock()
	defer k.mu.Unlock()
	if k.key != nil {
		clear(k.key[:])
		k.key = nil
	}
}

// Format keeps the key out of anything printed.
func (*DataKey) Format(f fmt.State, _ rune) { _, _ = f.Write([]byte("[key]")) }

// use runs fn with the key, holding it against Drop meanwhile.
func (k *DataKey) use(fn func(key []byte) error) error {
	return k.useAt(func(key []byte, _ uint64) error { return fn(key) })
}

// useAt is use, and also hands fn the generation the key belongs to.
func (k *DataKey) useAt(fn func(key []byte, gen uint64) error) error {
	k.mu.RLock()
	defer k.mu.RUnlock()
	if k.key == nil {
		return ErrKeyDropped
	}
	return fn(k.key[:], k.gen)
}

// replace runs fn with the key held against every other use, and, when fn
// succeeds, puts the key and generation fn returns in the place of the old
// key, which is wiped. When fn fails the key stays as it was.
func (k *DataKey) replace(fn func(old []byte, gen uint64) (*[keySize]byte, uint64, error)) error {
	k.mu.Lock()
	defer k.mu.Unlock()
	if k.key == nil {
		return ErrKeyDropped
	}
	next, gen, err := fn(k.key[:], k.gen)
	if err != nil {
		return err
	}
	clear(k.key[:])
	k.key, k.gen = next, gen
	return nil
}

func derive(password string, salt []byte, p KDF) []byte {
	return argon2.IDKey([]byte(password), salt, p.Time, p.MemoryKiB, p.Threads, keySize)
}

// newDataKey makes a random data key.
func newDataKey() *[keySize]byte {
	data := new([keySize]byte)
	if _, err := rand.Read(data[:]); err != nil {
		panic(err) // crypto/rand does not fail on a supported system
	}
	return data
}

func dataKeyAD() []byte { return []byte("cdm-data-key\x00" + strconv.Itoa(FormatVersion)) }

// appendText appends a string preceded by its length.
func appendText(b []byte, s string) []byte {
	b = binary.AppendUvarint(b, uint64(len(s)))
	return append(b, s...)
}

// appendValues appends a connection's values: their number, then each key and
// value, sorted by key.
func appendValues(b []byte, values map[string]string) []byte {
	keys := make([]string, 0, len(values))
	for k := range values {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	b = binary.AppendUvarint(b, uint64(len(keys)))
	for _, k := range keys {
		b = appendText(b, k)
		b = appendText(b, values[k])
	}
	return b
}

// secretAD binds a sealed secret to the format and to the whole record it
// belongs to: the connection's identifier, the field, the driver and every
// value of the connection. A sealed value moved to another connection or field
// fails to open, and so does one whose record was changed outside the program:
// a stored password is never sent to a host, port or driver it was not saved
// for. The connection's name and version, which are not part of it, are sealed
// with the list (listAD), which covers this record and the sealed secret too.
//
// The encoding is unambiguous: every string is preceded by its length, the
// values by their number, and the values come sorted by key.
func secretAD(connID, field, driver string, values map[string]string) []byte {
	b := []byte("cdm-secret\x00")
	b = binary.AppendUvarint(b, FormatVersion)
	b = appendText(b, connID)
	b = appendText(b, field)
	b = appendText(b, driver)
	return appendValues(b, values)
}

// listAD is what the list's seal (storeFile.List) authenticates: the format,
// and, in the order of the file, every field of each connection: its
// identifier, name, version, driver and values, and each secret's field,
// nonce and sealed text, sorted by field. So the store as a whole is bound to
// the data key: a connection renamed, given another version, setting or
// secret, removed, added, put back or moved in the list outside the program
// makes the seal fail, and the store does not open (ErrStoreChanged). The
// encoding is unambiguous, as secretAD's is: each connection's part is
// self-delimiting and the text ends with the last one, so the number of
// connections needs no place of its own.
//
// Known and left: a store file put back whole from an older copy (its list
// sealed then, under the same data key) opens. The file alone cannot tell it
// from a restored backup, and nothing outside the file is kept to tell it. A
// password change makes a new data key, so a copy from before it opens with
// the password of that time only.
func listAD(f storeFile) []byte {
	b := []byte("cdm-list\x00")
	b = binary.AppendUvarint(b, uint64(f.Format))
	for _, c := range f.Connections {
		b = appendText(b, c.ID)
		b = appendText(b, c.Name)
		b = binary.AppendUvarint(b, c.Version)
		b = appendText(b, c.Driver)
		b = appendValues(b, c.Values)
		fields := make([]string, 0, len(c.Secrets))
		for field := range c.Secrets {
			fields = append(fields, field)
		}
		sort.Strings(fields)
		b = binary.AppendUvarint(b, uint64(len(fields)))
		for _, field := range fields {
			b = appendText(b, field)
			b = appendText(b, string(c.Secrets[field].Nonce))
			b = appendText(b, string(c.Secrets[field].Sealed))
		}
	}
	return b
}

// sealList seals f's connections with the data key (see listAD).
func sealList(key []byte, f storeFile) *sealedValue {
	nonce, sealed := seal(key, nil, listAD(f))
	return &sealedValue{Nonce: nonce, Sealed: sealed}
}

// listIntact says whether f's list seal opens with the data key.
func listIntact(key []byte, f storeFile) bool {
	if f.List == nil {
		return false
	}
	plain, err := open(key, f.List.Nonce, f.List.Sealed, listAD(f))
	return err == nil && len(plain) == 0
}

// SameSettings reports whether a connection's driver and values are what is
// stored for it. A stored secret is kept by an edit only then (see Update).
func (c Connection) SameSettings(driver string, values map[string]string) bool {
	return c.Driver == driver && maps.Equal(c.Values, values)
}

func random(n int) []byte {
	b := make([]byte, n)
	if _, err := rand.Read(b); err != nil {
		panic(err) // crypto/rand does not fail on a supported system
	}
	return b
}

func seal(key, plaintext, ad []byte) (nonce, sealed []byte) {
	aead, err := chacha20poly1305.NewX(key)
	if err != nil {
		panic(err) // the key always has the right size
	}
	nonce = random(chacha20poly1305.NonceSizeX)
	return nonce, aead.Seal(nil, nonce, plaintext, ad)
}

func open(key, nonce, sealed, ad []byte) ([]byte, error) {
	aead, err := chacha20poly1305.NewX(key)
	if err != nil {
		return nil, err
	}
	if len(nonce) != chacha20poly1305.NonceSizeX {
		return nil, ErrDamaged
	}
	return aead.Open(nil, nonce, sealed, ad)
}

// SetUp sets the administrator password: it makes a random data key, wraps it
// with a key derived from the password and writes the store. It returns the
// data key, unwrapped, for the session that set it up.
func (s *Store) SetUp(password string) (*DataKey, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.file.Key != nil {
		return nil, ErrAlreadySetUp
	}
	data := newDataKey()
	salt := random(saltSize)
	wrapping := derive(password, salt, s.kdf)
	nonce, sealed := seal(wrapping, data[:], dataKeyAD())
	clear(wrapping)

	// A store without a key holds no connection (see OpenStore).
	next := storeFile{Format: FormatVersion,
		Key: &wrappedKey{KDF: "argon2id", Params: s.kdf, Salt: salt, Nonce: nonce, Sealed: sealed}}
	if err := s.commit(data[:], next); err != nil {
		clear(data[:])
		return nil, err
	}
	return &DataKey{key: data, gen: s.gen}, nil
}

// errKeyMoved: the store's wrapped key changed while a password was being
// checked against it. Within Auth it cannot happen: setup, sign-in and a
// password change take turns.
var errKeyMoved = errors.New("the administrator password changed while it was being checked; try again")

// Unlock derives the wrapping key from the password and opens the data key
// with it. The derivation always runs in full, whether the password is right
// or wrong, so the time an attempt takes says nothing about the password.
//
// With the data key open, it checks the list's seal (see listAD): a store
// changed outside the program is refused with ErrStoreChanged, and nothing of
// it is opened.
func (s *Store) Unlock(password string) (*DataKey, error) {
	for range 3 {
		s.mu.Lock()
		wk := s.file.Key
		s.mu.Unlock()
		if wk == nil {
			return nil, ErrNotSetUp
		}
		wrapping := derive(password, wk.Salt, wk.Params)
		key, err := s.unlockWith(wk, wrapping)
		clear(wrapping)
		if !errors.Is(err, errKeyMoved) {
			return key, err
		}
	}
	return nil, errKeyMoved
}

// unlockWith opens the data key that wk wraps with the wrapping key derived
// for it, and checks the list's seal (see Unlock).
func (s *Store) unlockWith(wk *wrappedKey, wrapping []byte) (*DataKey, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.file.Key != wk {
		return nil, errKeyMoved
	}
	plain, err := open(wrapping, wk.Nonce, wk.Sealed, dataKeyAD())
	if err != nil || len(plain) != keySize {
		return nil, ErrWrongPassword
	}
	data := new([keySize]byte)
	copy(data[:], plain)
	clear(plain)
	if !listIntact(data[:], s.file) {
		clear(data[:])
		return nil, ErrStoreChanged
	}
	return &DataKey{key: data, gen: s.gen}, nil
}

// resealed returns a copy of conns whose secrets, sealed under the key old,
// are sealed again under the key next. A secret that does not open is carried
// over as it is: it did not open before either, and the person types it again
// (ErrDamaged). (The list's seal keeps a store changed outside the program
// from opening, so such a secret is one written and sealed again by somebody
// who holds the password.) The sealed texts keep
// their lengths, so the connections cost what they cost before.
func resealed(conns []storedConn, old []byte, next []byte) []storedConn {
	out := make([]storedConn, len(conns))
	for i, c := range conns {
		c.Values = copyValues(c.Values)
		secrets := make(map[string]sealedValue, len(c.Secrets))
		for field, v := range c.Secrets {
			plain, err := open(old, v.Nonce, v.Sealed, secretAD(c.ID, field, c.Driver, c.Values))
			if err != nil {
				secrets[field] = v
				continue
			}
			nonce, sealed := seal(next, plain, secretAD(c.ID, field, c.Driver, c.Values))
			clear(plain)
			secrets[field] = sealedValue{Nonce: nonce, Sealed: sealed}
		}
		c.Secrets = secrets
		out[i] = c
	}
	return out
}

// ChangePassword sets a new administrator password. key is the data key of
// the sign-in that asks; the present password has been checked already (see
// Auth.ChangePassword). It makes a new data key, seals every secret again under
// it, wraps it under the new password with a new salt (and the parameters the
// store was opened with), seals the list, and writes the store in one atomic
// replace (see write): after a crash at any point, the file on disk is the old
// store, which opens with the old password, or the new one, which opens with
// the new password. Only then is key changed to the new data key, so that the
// sign-in goes on; every other DataKey of the store opens and writes nothing
// from then on (ErrKeyDropped). When the write fails nothing changes.
//
// The key is held against every other use meanwhile, so no secret is sealed
// under the old data key into the new store.
func (s *Store) ChangePassword(key *DataKey, password string) error {
	salt := random(saltSize)
	wrapping := derive(password, salt, s.kdf)
	defer clear(wrapping)
	return key.replace(func(old []byte, gen uint64) (*[keySize]byte, uint64, error) {
		s.mu.Lock()
		defer s.mu.Unlock()
		if s.file.Key == nil {
			return nil, 0, ErrNotSetUp
		}
		if gen != s.gen {
			return nil, 0, ErrKeyDropped
		}
		data := newDataKey()
		next := storeFile{Format: FormatVersion, Connections: resealed(s.file.Connections, old, data[:])}
		nonce, sealed := seal(wrapping, data[:], dataKeyAD())
		next.Key = &wrappedKey{KDF: "argon2id", Params: s.kdf, Salt: salt, Nonce: nonce, Sealed: sealed}
		if err := s.commit(data[:], next); err != nil {
			clear(data[:])
			return nil, 0, err
		}
		s.gen++
		return data, s.gen, nil
	})
}

// commit seals next's list with the data key, writes it, and makes it the
// store's content. The caller holds s.mu.
func (s *Store) commit(key []byte, next storeFile) error {
	next.List = sealList(key, next)
	if err := s.write(next); err != nil {
		return err
	}
	s.file = next
	return nil
}

// Connections returns the saved connections, ordered by name.
func (s *Store) Connections() []Connection {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]Connection, 0, len(s.file.Connections))
	for _, c := range s.file.Connections {
		out = append(out, c.public())
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out
}

// Connection returns one saved connection.
func (s *Store) Connection(id string) (Connection, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	i := s.find(id)
	if i < 0 {
		return Connection{}, ErrUnknown
	}
	return s.file.Connections[i].public(), nil
}

func (c storedConn) public() Connection {
	values := make(map[string]string, len(c.Values))
	for k, v := range c.Values {
		values[k] = v
	}
	set := make([]string, 0, len(c.Secrets))
	for k := range c.Secrets {
		set = append(set, k)
	}
	sort.Strings(set)
	return Connection{ID: c.ID, Name: c.Name, Version: c.Version, Driver: c.Driver, Values: values, SecretsSet: set}
}

func (s *Store) find(id string) int {
	for i, c := range s.file.Connections {
		if c.ID == id {
			return i
		}
	}
	return -1
}

func newID() string {
	return fmt.Sprintf("%x", random(16))
}

// Create saves a new connection. Empty secrets are not stored. A draft that
// passes a bound of the store (see MaxSaved) is refused, changing nothing.
func (s *Store) Create(key *DataKey, d Draft) (Connection, error) {
	if err := checkDraft(d); err != nil {
		return Connection{}, err
	}
	c := storedConn{ID: newID(), Name: d.Name, Version: 1, Driver: d.Driver, Values: copyValues(d.Values), Secrets: map[string]sealedValue{}}
	// The key is held from the sealing to the write, so that a password
	// change (which changes the data key) comes wholly before or after.
	err := key.useAt(func(k []byte, gen uint64) error {
		for field, secret := range d.Secrets {
			if secret.Empty() {
				continue
			}
			nonce, sealed := seal(k, []byte(secret.Reveal()), secretAD(c.ID, field, c.Driver, c.Values))
			c.Secrets[field] = sealedValue{Nonce: nonce, Sealed: sealed}
		}
		cost, err := checkRecord(c)
		if err != nil {
			return err
		}
		s.mu.Lock()
		defer s.mu.Unlock()
		if err := s.current(gen); err != nil {
			return err
		}
		if len(s.file.Connections) >= MaxSaved {
			return ErrTooManySaved
		}
		if s.cost+cost > MaxStoreBytes {
			return ErrStoreFull
		}
		next := s.file
		next.Connections = append(append([]storedConn(nil), s.file.Connections...), c)
		if err := s.commit(k, next); err != nil {
			return err
		}
		s.cost += cost
		return nil
	})
	if err != nil {
		return Connection{}, err
	}
	return c.public(), nil
}

// current refuses a data key of another generation than the store's (one
// from before a password change). The caller holds s.mu.
func (s *Store) current(gen uint64) error {
	if gen != s.gen {
		return ErrKeyDropped
	}
	return nil
}

// Update replaces a connection's name, driver and values, and changes its
// secrets as Draft says. A secret the draft does not carry is kept only when
// the driver and the values stay exactly as stored (a change of the name alone
// keeps it) and its key is in secretKeys (the secret fields of the
// connection's driver); otherwise it is dropped. The API refuses such an edit
// before it gets here (see httpapi's secret_required), so a stored secret
// never follows the connection to another host.
//
// from is the version the edit was made from. When the stored connection has
// another version, it was changed since (in another window, say), and the edit
// is refused with ErrEditedElsewhere rather than silently undoing that change.
// The edit gives the connection the next version.
//
// The draft is held to the store's bounds (see MaxSaved) as a new connection
// is, whatever the stored connection holds: a connection stored past them (by
// an older version) can be edited down to them, never saved again as it is.
// That holds for a stored secret the edit keeps too: one longer than
// MaxSecretBytes is refused (TooLongError with Stored set, naming its field),
// and the person types it again. The number of connections is not checked: an
// edit adds none.
func (s *Store) Update(key *DataKey, id string, from uint64, d Draft, secretKeys map[string]bool) (Connection, error) {
	if err := checkDraft(d); err != nil {
		return Connection{}, err
	}
	values := copyValues(d.Values)
	var out Connection
	// The key is held from the sealing to the write (see Create).
	err := key.useAt(func(k []byte, gen uint64) error {
		sealedNow := make(map[string]sealedValue)
		for field, secret := range d.Secrets {
			if secret.Empty() {
				continue
			}
			nonce, sealed := seal(k, []byte(secret.Reveal()), secretAD(id, field, d.Driver, values))
			sealedNow[field] = sealedValue{Nonce: nonce, Sealed: sealed}
		}
		s.mu.Lock()
		defer s.mu.Unlock()
		if err := s.current(gen); err != nil {
			return err
		}
		i := s.find(id)
		if i < 0 {
			return ErrUnknown
		}
		old := s.file.Connections[i]
		if old.Version != from {
			return ErrEditedElsewhere
		}
		c := storedConn{ID: id, Name: d.Name, Version: old.Version + 1, Driver: d.Driver, Values: values, Secrets: map[string]sealedValue{}}
		same := old.public().SameSettings(d.Driver, values)
		kept := make(map[string]sealedValue)
		for field, v := range old.Secrets {
			if _, given := d.Secrets[field]; !given && same && secretKeys[field] {
				kept[field] = v
				c.Secrets[field] = v
			}
		}
		if err := checkKept(kept); err != nil {
			return err
		}
		for field, v := range sealedNow {
			c.Secrets[field] = v
		}
		cost, err := checkRecord(c)
		if err != nil {
			return err
		}
		oldCost, err := recordCost(old)
		if err != nil {
			return err
		}
		if s.cost-oldCost+cost > MaxStoreBytes {
			return ErrStoreFull
		}
		next := s.file
		next.Connections = append([]storedConn(nil), s.file.Connections...)
		next.Connections[i] = c
		if err := s.commit(k, next); err != nil {
			return err
		}
		s.cost += cost - oldCost
		out = c.public()
		return nil
	})
	if err != nil {
		return Connection{}, err
	}
	return out, nil
}

// Delete removes a connection. It needs the data key, which seals the list
// that is left (see listAD).
func (s *Store) Delete(key *DataKey, id string) error {
	return key.useAt(func(k []byte, gen uint64) error {
		s.mu.Lock()
		defer s.mu.Unlock()
		if err := s.current(gen); err != nil {
			return err
		}
		i := s.find(id)
		if i < 0 {
			return ErrUnknown
		}
		cost, err := recordCost(s.file.Connections[i])
		if err != nil {
			return err
		}
		next := s.file
		next.Connections = append(append([]storedConn(nil), s.file.Connections[:i]...), s.file.Connections[i+1:]...)
		if err := s.commit(k, next); err != nil {
			return err
		}
		s.cost -= cost
		return nil
	})
}

// Open returns a connection's target and its opened secrets, for signing in to
// the database.
func (s *Store) Open(key *DataKey, id string) (engine.Target, engine.Secrets, error) {
	_, target, secrets, err := s.OpenConnection(key, id)
	return target, secrets, err
}

// OpenConnection is Open, and also returns the connection as it was read for
// the target (Connection: no secret, only which secrets are set), from the same
// reading of the store, so that the two always describe one and the same
// version of it.
func (s *Store) OpenConnection(key *DataKey, id string) (Connection, engine.Target, engine.Secrets, error) {
	secrets := make(engine.Secrets)
	var c storedConn
	err := key.useAt(func(k []byte, gen uint64) error {
		s.mu.Lock()
		stale := s.current(gen)
		i := s.find(id)
		if i >= 0 {
			c = s.file.Connections[i]
		}
		s.mu.Unlock()
		if stale != nil {
			return stale
		}
		if i < 0 {
			return ErrUnknown
		}
		for field, v := range c.Secrets {
			plain, err := open(k, v.Nonce, v.Sealed, secretAD(c.ID, field, c.Driver, c.Values))
			if err != nil {
				return ErrDamaged
			}
			secrets[field] = engine.NewSecret(string(plain))
			clear(plain)
		}
		return nil
	})
	if err != nil {
		return Connection{}, engine.Target{}, nil, err
	}
	return c.public(), engine.Target{Driver: c.Driver, Values: copyValues(c.Values)}, secrets, nil
}

func copyValues(in map[string]string) map[string]string {
	out := make(map[string]string, len(in))
	for k, v := range in {
		out[k] = v
	}
	return out
}

// writeStep, when a test sets it, is called before each step of a write of the
// store, with the step's name (see writeSteps); an error it returns ends the
// write there, as a crash at that point would end it.
var writeStep func(step string) error

// writeSteps are the steps of a write, in order: the temporary file is made,
// written, flushed and closed, it replaces the store, and (but on Windows)
// the directory is flushed.
var writeSteps = []string{"create", "write", "flush", "close", "replace", "flush-directory"}

func step(name string) error {
	if writeStep == nil {
		return nil
	}
	return writeStep(name)
}

// tempPattern is the pattern of the write's temporary files (os.CreateTemp
// puts a decimal number in the place of "*").
const tempPattern = ".store-*.tmp"

// isLeftover says whether name is exactly a name the write gives a temporary
// file: ".store-", a decimal number of up to 10 digits (os.CreateTemp's
// random part, a 32-bit number), ".tmp".
func isLeftover(name string) bool {
	digits, ok := strings.CutPrefix(name, ".store-")
	if !ok {
		return false
	}
	digits, ok = strings.CutSuffix(digits, ".tmp")
	if !ok || digits == "" || len(digits) > 10 {
		return false
	}
	for i := 0; i < len(digits); i++ {
		if digits[i] < '0' || digits[i] > '9' {
			return false
		}
	}
	return true
}

// removeLeftovers removes from dir the temporary files a write left behind
// (a program stopped while writing; on Windows, one another program held
// open past the waits): regular files whose name is exactly the write's
// (isLeftover), never a link, a folder or any other name. The entries are
// read without following links, and removing a name removes the entry, not
// what a link points to. A file that cannot be removed is left for the next
// time; that is not an error, and neither is a folder that cannot be read.
func removeLeftovers(dir string) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return
	}
	for _, e := range entries {
		if e.Type().IsRegular() && isLeftover(e.Name()) {
			_ = removeFile(filepath.Join(dir, e.Name()))
		}
	}
}

// write replaces the store file as a whole: the new content goes to a
// temporary file in the same directory, is flushed to disk, and then replaces
// the old file in one rename (replaceFile), so that a crash leaves either the
// old store or the new one, never half of one.
func (s *Store) write(f storeFile) (err error) {
	if f.Connections == nil {
		f.Connections = []storedConn{}
	}
	// Without indentation, the escaping being the one recordCost counts
	// with: the file is then never longer than what its connections cost
	// (see recordCost).
	data, err := json.Marshal(f)
	if err != nil {
		return err
	}
	// The rule for the file: a file OpenStore would refuse for its size is
	// never written, whatever the cost says. With the cost as it is counted
	// now (see recordCost) the cost refuses first; this decides should the
	// two ever drift apart, so that a save never shuts the person out at the
	// next start (the eighth review: a store whose cost then counted 16,776,944
	// bytes and whose file was 16,777,179). TestNoFileLargerThanTheBoundIsWritten
	// holds it.
	if len(data) > MaxStoreBytes {
		return ErrStoreFull
	}
	dir := filepath.Dir(s.path)
	if err = step("create"); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(dir, tempPattern)
	if err != nil {
		return err
	}
	name := tmp.Name()
	defer func() {
		if err != nil {
			// Tried again while another program holds it (see
			// removeFile); one still held is removed when the store is
			// next opened (removeLeftovers).
			_ = removeFile(name)
		}
	}()
	if err = tmp.Chmod(0o600); err != nil && runtime.GOOS != "windows" {
		_ = tmp.Close()
		return err
	}
	if err = step("write"); err != nil {
		_ = tmp.Close()
		return err
	}
	if _, err = tmp.Write(data); err != nil {
		_ = tmp.Close()
		return err
	}
	if err = step("flush"); err != nil {
		_ = tmp.Close()
		return err
	}
	if err = tmp.Sync(); err != nil {
		_ = tmp.Close()
		return err
	}
	if err = step("close"); err != nil {
		_ = tmp.Close()
		return err
	}
	if err = tmp.Close(); err != nil {
		return err
	}
	if err = step("replace"); err != nil {
		return err
	}
	if err = replaceFile(name, s.path); err != nil {
		return err
	}
	// From here the new store is in place: a failure is not reported as
	// the write's (the content in memory is the file's).
	if runtime.GOOS != "windows" && step("flush-directory") == nil {
		// Make the rename itself durable.
		if d, derr := os.Open(dir); derr == nil {
			_ = d.Sync()
			_ = d.Close()
		}
	}
	return nil
}
