// Package coretest is an in-memory driver for the core's own tests. It
// implements the contract just far enough to test what belongs to the core
// alone (sign-in, idle ends, confirmation, busy consoles, validation). It
// decides no engine behaviour: that is tested against real engines.
//
// Only test files import this package.
package coretest

import (
	"context"
	"errors"
	"fmt"
	"io"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/CelikBros/celikdbmanager/internal/engine"
)

// ID is the stub driver's identifier.
const ID = "stub"

// Password is the only password the stub engine accepts.
const Password = "stub-engine-Pw-81fq2"

// Undescribed is text the stub puts into an error that is not an
// *engine.Error: a driver's error the core must never pass on, because nobody
// checked it for secrets. The stub returns such an error from Open when the
// user is "undescribed", from List for the path ["undescribed"], and from a
// console statement "explode".
const Undescribed = "Undescribed-Secret-Pw-6630"

func undescribed() error {
	return errors.New("the engine said: password " + Undescribed + " was refused")
}

// NoCheckUser is a user the stub engine lets in without checking the
// password: Open answers engine.CodeNoPasswordCheck for it (a sign-in, a test
// of a connection), as a driver must. A console opened in the place
// ["nocheck"] answers the same, as a console's own connection that the server
// let in so would. NoCheckMessage is the message both carry. A sign-in
// without a password (none stored, or "") is refused with the same code
// before any connection is made, as the drivers do, with NoPasswordMessage.
const (
	NoCheckUser       = "nocheck"
	NoCheckMessage    = "the server let the sign-in through without checking the password"
	NoPasswordMessage = "no password was given; this tool signs in only with a password"
)

func noPasswordCheck() error {
	return &engine.Error{Code: engine.CodeNoPasswordCheck, Message: NoCheckMessage, Position: -1}
}

// WideColumns and WideRows give the size of the table "wide", whose every
// cell holds WideCell bytes: a table larger than any page may be.
const (
	WideColumns = 9
	WideRows    = 600
	WideCell    = 4096
)

var wideText = strings.Repeat("w", WideCell)

// Crowd and CrowdText give the size of the stub's largest answers: the
// container ["crowd"] holds Crowd objects, listed a page of engine.ListPage at
// a time, each with a comment of CrowdText bytes cut to engine.ListComment and
// flagged; the relation "crowd" has Crowd columns, each with a comment of
// CrowdText bytes (it describes and reads with them, and has no rows), more
// than 16 MiB in all, which passes any answer's budget; a session signed in as
// the user "crowd" runs Crowd statements, of which Activity lists
// engine.MaxActivity, each text cut to engine.ActivityText and flagged, each
// in a database whose name is nearly 16 KiB long, the contract's bound: more
// than 16 MiB in all. The container ["long names"] holds engine.ListPage
// objects whose names (which the contract does not bound) are LongName bytes
// long: more than 16 MiB in all. The relation "throng" describes with half the
// crowd's columns, about 10 MiB.
const (
	Crowd     = 20000
	CrowdText = 1024
	LongName  = 4096
)

// The container ["longest names"] holds LongestNames functions whose names are
// LongestName bytes long, the longest a routine's name can be on one of the
// engines (63 bytes, and 100 arguments each written schema.type[] with both
// parts 63 quotes doubled and quoted), nearly all quotes, which JSON writes
// as two bytes each: about 36 MiB written in all.
const (
	LongestName  = 26163
	LongestNames = 700
)

var crowdText = strings.Repeat("c", CrowdText)

// crowdDatabase is the database of the crowd's statements: as long as the
// contract lets a driver hand over a text (16 KiB, with room for the mark).
var crowdDatabase = strings.Repeat("d", 16<<10)

func crowdColumns() []engine.Column {
	cols := make([]engine.Column, Crowd)
	for i := range cols {
		cols[i] = engine.Column{Name: fmt.Sprintf("c%d", i), Type: "text", Class: engine.ClassText, Comment: crowdText,
			Filters: engine.Operators(), Sortable: true}
	}
	return cols
}

// Driver is the stub driver. Its State records what was opened and closed.
type Driver struct{ *State }

// State is what the stub saw.
type State struct {
	mu       sync.Mutex
	sessions []*Session
	// gate, when set, holds every Open until it is closed or the Open's
	// context ends; held counts the Opens waiting on it.
	gate chan struct{}
	held int
	// consoleGate, when set, holds every console open (see HoldConsoles);
	// heldConsoles counts the opens waiting on it.
	consoleGate  chan struct{}
	heldConsoles int
	// closeGate, when set, holds every Close of a session or a console
	// (see HoldCloses); heldCloses counts the closes waiting on it.
	closeGate  chan struct{}
	heldCloses int
	// deaf, when set, holds every "deaf" statement, whatever its context
	// says, until it is closed (see HoldDeaf).
	deaf chan struct{}
	// afterClose counts the calls made on a console after it was closed.
	afterClose int
	// waiting counts the session calls waiting for their context to end
	// (see Waiting); closedUnderCall counts the sessions closed while one
	// was (see ClosedUnderCall).
	waiting         int
	closedUnderCall int
	// opens counts the calls of Open.
	opens int
	// placeMode decides what Console.Place answers (see SetPlace);
	// placeCalls counts its calls.
	placeMode  PlaceMode
	placeCalls int
	// placeGate, when set, holds every Place until it is closed (see
	// HoldPlace); heldPlaces counts the calls waiting on it.
	placeGate  chan struct{}
	heldPlaces int
	// changeRuns counts the runs of planned changes (see ChangeRuns).
	changeRuns int
	// openOptions are the options of every OpenWith (budget.go).
	openOptions []engine.OpenOptions
	// tableRuns counts the runs of structure changes (tables.go).
	tableRuns int
	// definitionRuns counts the runs of changes of definitions
	// (definitions.go).
	definitionRuns int
}

// HoldPlace makes every Console.Place wait until release is called or its
// context ends (then it answers stopped).
func (s *State) HoldPlace() (release func()) {
	gate := make(chan struct{})
	s.mu.Lock()
	s.placeGate = gate
	s.mu.Unlock()
	var once sync.Once
	return func() {
		once.Do(func() {
			s.mu.Lock()
			if s.placeGate == gate {
				s.placeGate = nil
			}
			s.mu.Unlock()
			close(gate)
		})
	}
}

// HeldPlaces counts the calls of Console.Place waiting for HoldPlace to be
// released.
func (s *State) HeldPlaces() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.heldPlaces
}

// PlaceMode is what the stub's Console.Place answers.
type PlaceMode int

const (
	// PlaceKnown answers the console's place.
	PlaceKnown PlaceMode = iota
	// PlaceNotNow answers an error with engine.CodeNotNow.
	PlaceNotNow
	// PlaceFails answers an engine error whose message holds the stub's
	// password, as a careless driver's might: no answer may repeat it.
	PlaceFails
)

// SetPlace decides what Console.Place answers from now on.
func (s *State) SetPlace(m PlaceMode) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.placeMode = m
}

// PlaceCalls counts the calls of Console.Place.
func (s *State) PlaceCalls() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.placeCalls
}

// Opens counts the calls of Open, the failed ones included.
func (s *State) Opens() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.opens
}

// Waiting counts the session calls that wait for their context to end: a
// read of "wait" or "wait-rows", a listing of "wait", a description or count
// of "wait", a console opened in "wait". Each runs until its context ends, as a statement that takes long
// runs until the driver stops it; then "wait-rows" hands back rows all the
// same, as a driver may hand back what it read before it was stopped, and the
// others fail as stopped.
func (s *State) Waiting() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.waiting
}

// ClosedUnderCall counts the sessions that were closed while a call of theirs
// (see Waiting) was under way; the contract promises nothing of that.
func (s *State) ClosedUnderCall() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.closedUnderCall
}

// wait runs a call of the session until ctx ends (see Waiting).
func (s *Session) wait(ctx context.Context) {
	d := s.driver
	s.mu.Lock()
	s.busy++
	s.mu.Unlock()
	d.mu.Lock()
	d.waiting++
	d.mu.Unlock()
	<-ctx.Done()
	d.mu.Lock()
	d.waiting--
	d.mu.Unlock()
	s.mu.Lock()
	s.busy--
	s.mu.Unlock()
}

func stopped() error {
	return &engine.Error{Code: engine.CodeStopped, Message: "the statement was stopped", Position: -1}
}

// HoldCloses makes every Close of a session or a console wait until release
// is called: a driver whose Close does not return.
func (s *State) HoldCloses() (release func()) {
	gate := make(chan struct{})
	s.mu.Lock()
	s.closeGate = gate
	s.mu.Unlock()
	var once sync.Once
	return func() {
		once.Do(func() {
			s.mu.Lock()
			if s.closeGate == gate {
				s.closeGate = nil
			}
			s.mu.Unlock()
			close(gate)
		})
	}
}

// HeldCloses counts the closes waiting for HoldCloses to be released.
func (s *State) HeldCloses() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.heldCloses
}

// waitClose holds a Close while HoldCloses is in force.
func (s *State) waitClose() {
	s.mu.Lock()
	gate := s.closeGate
	if gate != nil {
		s.heldCloses++
	}
	s.mu.Unlock()
	if gate != nil {
		<-gate
		s.mu.Lock()
		s.heldCloses--
		s.mu.Unlock()
	}
}

// HoldDeaf makes every "deaf" statement run, deaf to its context, until
// release is called: a driver that does not stop a statement when asked.
func (s *State) HoldDeaf() (release func()) {
	gate := make(chan struct{})
	s.mu.Lock()
	s.deaf = gate
	s.mu.Unlock()
	var once sync.Once
	return func() { once.Do(func() { close(gate) }) }
}

// CallsAfterClose counts the calls made on a console after it was closed
// (Split, Run, InTransaction, Close again); the contract allows none.
func (s *State) CallsAfterClose() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.afterClose
}

// HeldConsoles counts the console opens waiting for HoldConsoles to be
// released.
func (s *State) HeldConsoles() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.heldConsoles
}

// HoldConsoles makes every console open wait, once its engine console exists
// and before its session knows of it, until release is called: an open still
// under way on the server when the session is closed. The console is then
// handed out whatever happened meanwhile, and stays open until it is closed
// itself.
func (s *State) HoldConsoles() (release func()) {
	gate := make(chan struct{})
	s.mu.Lock()
	s.consoleGate = gate
	s.mu.Unlock()
	var once sync.Once
	return func() {
		once.Do(func() {
			s.mu.Lock()
			if s.consoleGate == gate {
				s.consoleGate = nil
			}
			s.mu.Unlock()
			close(gate)
		})
	}
}

// HeldOpens counts the Opens waiting for HoldOpens to be released.
func (s *State) HeldOpens() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.held
}

// HoldOpens makes every Open wait until release is called, or until its own
// context ends (then it fails as stopped, as a driver does).
func (s *State) HoldOpens() (release func()) {
	gate := make(chan struct{})
	s.mu.Lock()
	s.gate = gate
	s.mu.Unlock()
	var once sync.Once
	return func() {
		once.Do(func() {
			s.mu.Lock()
			if s.gate == gate {
				s.gate = nil
			}
			s.mu.Unlock()
			close(gate)
		})
	}
}

// New returns a stub driver with an empty state.
func New() Driver { return Driver{&State{}} }

// Sessions returns every session opened so far.
func (s *State) Sessions() []*Session {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]*Session(nil), s.sessions...)
}

// OpenSessions counts the sessions not closed.
func (s *State) OpenSessions() int {
	n := 0
	for _, x := range s.Sessions() {
		if !x.IsClosed() {
			n++
		}
	}
	return n
}

// OpenConsoles counts the consoles not closed, over every session.
func (s *State) OpenConsoles() int {
	n := 0
	for _, x := range s.Sessions() {
		for _, c := range x.Consoles() {
			if !c.IsClosed() {
				n++
			}
		}
	}
	return n
}

func (Driver) Info() engine.Info { return engine.Info{ID: ID, Name: "Stub"} }

func (Driver) Declaration() engine.Declaration {
	d := engine.Declaration{}
	for _, f := range engine.Features() {
		d[f.ID] = engine.Answer{Support: engine.Supported}
	}
	d[engine.ConnectTLS] = engine.Answer{Support: engine.NotSupported, Note: "The stub has no network."}
	d[engine.ActivityList] = engine.Answer{Support: engine.Differs, Note: "Only the stub's own statements."}
	return d
}

func (Driver) OwnFeatures() []engine.OwnFeature {
	return []engine.OwnFeature{{ID: ID + ":pages", Title: "Pages of its own"}}
}

func (Driver) Hierarchy() []engine.Level {
	return []engine.Level{{Kind: engine.KindDatabase, Title: "stub.level.database"}}
}

func (Driver) ConnectionForm() []engine.Field {
	network := &engine.When{Key: "via", Values: []string{"network"}}
	return []engine.Field{
		{Key: "via", Kind: engine.FieldChoice, Label: "stub.via", Required: true, Default: "network",
			Choices: []engine.Choice{{Value: "network", Label: "stub.via.network"}, {Value: "socket", Label: "stub.via.socket"}}},
		{Key: "host", Kind: engine.FieldText, Label: "stub.host", Required: true, ShownWhen: network},
		{Key: "port", Kind: engine.FieldNumber, Label: "stub.port", Required: true, Default: "1", ShownWhen: network},
		{Key: "socket", Kind: engine.FieldPath, Label: "stub.socket", Help: "stub.socket.help", Required: true,
			ShownWhen: &engine.When{Key: "via", Values: []string{"socket"}}},
		{Key: "user", Kind: engine.FieldText, Label: "stub.user", Required: true},
		// Required, as every driver's secret field must be (the
		// conformance suite holds it): Open refuses a sign-in without it.
		{Key: "password", Kind: engine.FieldSecret, Label: "stub.password", Required: true},
		{Key: "compress", Kind: engine.FieldToggle, Label: "stub.compress"},
		// The database the connection is made to, optional (no default).
		{Key: "database", Kind: engine.FieldText, Label: "stub.database", Database: true},
	}
}

func (Driver) Texts() engine.Texts {
	keys := []engine.Text{"stub.level.database", "stub.via", "stub.via.network", "stub.via.socket", "stub.host",
		"stub.port", "stub.socket", "stub.socket.help", "stub.user", "stub.password", "stub.compress", "stub.database",
		"stub.pages", "stub.size", "stub.shelf", "stub.shelves", "stub.hash", "stub.engine", "stub.unread", "stub.caution",
		"stub.edit.no_key", "stub.change.note", "stub.table.fast", "stub.column.numbered", "stub.index.method",
		"stub.code"}
	texts := engine.Texts{}
	for _, lang := range engine.Languages {
		texts[lang] = map[engine.Text]string{}
		for _, k := range keys {
			texts[lang][k] = lang + ":" + string(k)
		}
	}
	return texts
}

func (d Driver) Open(ctx context.Context, target engine.Target, secrets engine.Secrets) (engine.Session, error) {
	d.mu.Lock()
	gate := d.gate
	d.opens++
	d.mu.Unlock()
	if gate != nil {
		d.mu.Lock()
		d.held++
		d.mu.Unlock()
		select {
		case <-gate:
		case <-ctx.Done():
		}
		d.mu.Lock()
		d.held--
		d.mu.Unlock()
	}
	if err := ctx.Err(); err != nil {
		return nil, &engine.Error{Code: engine.CodeStopped, Position: -1}
	}
	if target.Values["user"] == "undescribed" {
		return nil, undescribed()
	}
	if target.Values["user"] == NoCheckUser {
		return nil, noPasswordCheck()
	}
	if secrets["password"].Reveal() == "" {
		// As the drivers do: a sign-in without a password is refused
		// before any connection is made, with the same code.
		return nil, &engine.Error{Code: engine.CodeNoPasswordCheck, Position: -1, Message: NoPasswordMessage}
	}
	if secrets["password"].Reveal() != Password {
		return nil, &engine.Error{Code: engine.CodeSignIn, Message: "password authentication failed for user " + target.Values["user"], State: "28P01", Position: -1}
	}
	s := &Session{user: target.Values["user"], target: target, driver: d}
	d.mu.Lock()
	d.sessions = append(d.sessions, s)
	d.mu.Unlock()
	return s, nil
}

// Session is a stub session.
type Session struct {
	user   string
	target engine.Target
	driver Driver

	mu       sync.Mutex
	closed   bool
	consoles []*Console
	// LastRead is the last read request, so tests can see the limits set.
	lastRead engine.ReadRequest
	// busy counts the calls under way that wait for their context.
	busy int
}

// Target returns what the session was opened with.
func (s *Session) Target() engine.Target { return s.target }

// IsClosed reports whether the session was closed.
func (s *Session) IsClosed() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.closed
}

// Consoles returns the consoles opened on the session.
func (s *Session) Consoles() []*Console {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]*Console(nil), s.consoles...)
}

// LastRead returns the last read request.
func (s *Session) LastRead() engine.ReadRequest {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.lastRead
}

func (s *Session) Server() engine.Server {
	return engine.Server{Product: "Stub", Version: "1.0", User: s.user}
}

func (s *Session) Features() engine.Set {
	answers := map[engine.Feature]engine.Answer{}
	for id, a := range s.driver.Declaration() {
		answers[id] = a
	}
	answers[ID+":pages"] = engine.Answer{Support: engine.Supported}
	if s.user == NarrowUser {
		answers[engine.StructureChecks] = engine.Answer{Support: engine.NotSupported, Note: "Not for this user."}
		answers[engine.DataChange] = engine.Answer{Support: engine.NotSupported, Note: "Not for this user."}
		answers[engine.StructureChange] = engine.Answer{Support: engine.NotSupported, Note: "Not for this user."}
		answers[engine.DefinitionChange] = engine.Answer{Support: engine.NotSupported, Note: "Not for this user."}
	}
	transferAnswers(s.user, answers)
	return engine.NewSet(answers)
}

func notFound(what string) error {
	return &engine.Error{Code: engine.CodeNotFound, Message: what + " does not exist", Position: -1}
}

// page answers one page of objects, already in the order of engine.NameLess:
// those after after, at most engine.ListPage.
func page(all []engine.Object, after string) engine.Listing {
	var out engine.Listing
	for _, o := range all {
		if after != "" && !engine.NameLess(after, o.Ref.Name) {
			continue
		}
		if len(out.Objects) == engine.ListPage {
			out.More = true
			break
		}
		out.Objects = append(out.Objects, o)
	}
	return out
}

func (s *Session) List(ctx context.Context, parent engine.Path, after string, kinds ...engine.Kind) (engine.Listing, error) {
	switch {
	case len(parent) == 1 && parent[0] == "wait":
		s.wait(ctx)
		return engine.Listing{}, stopped()
	case len(parent) == 1 && parent[0] == "undescribed":
		return engine.Listing{}, undescribed()
	case len(parent) == 1 && parent[0] == "crowd":
		out := make([]engine.Object, Crowd)
		comment, cut := engine.CutText(crowdText, engine.ListComment)
		for i := range out {
			out[i] = engine.Object{Ref: engine.Ref{Path: parent, Kind: engine.KindTable, Name: fmt.Sprintf("t%05d", i)},
				Comment: comment, CommentCut: cut}
		}
		return page(out, after), nil
	case len(parent) == 1 && parent[0] == "longest names":
		out := make([]engine.Object, LongestNames)
		for i := range out {
			name := fmt.Sprintf("n%05d(", i)
			out[i] = engine.Object{Ref: engine.Ref{Path: parent, Kind: engine.KindFunction,
				Name: name + strings.Repeat(`"`, LongestName-len(name))}}
		}
		return page(out, after), nil
	case len(parent) == 1 && parent[0] == "long names":
		out := make([]engine.Object, engine.ListPage)
		for i := range out {
			name := fmt.Sprintf("n%05d", i)
			out[i] = engine.Object{Ref: engine.Ref{Path: parent, Kind: engine.KindTable, Name: name + strings.Repeat("x", LongName-len(name))}}
		}
		return page(out, after), nil
	case len(parent) == 0:
		return page([]engine.Object{{Ref: engine.Ref{Kind: engine.KindDatabase, Name: "app"}, Container: true}}, after), nil
	case len(parent) == 1 && parent[0] == "app":
		all := []engine.Object{
			{Ref: engine.Ref{Path: parent, Kind: engine.KindTable, Name: "t"}, Comment: "a table"},
			{Ref: engine.Ref{Path: parent, Kind: engine.KindView, Name: "v"}},
		}
		if len(kinds) == 0 {
			return page(all, after), nil
		}
		var out []engine.Object
		for _, o := range all {
			for _, k := range kinds {
				if o.Ref.Kind == k {
					out = append(out, o)
				}
			}
		}
		return page(out, after), nil
	}
	return engine.Listing{}, notFound("the container")
}

func (s *Session) Describe(ctx context.Context, ref engine.Ref) (engine.Relation, error) {
	if ref.Name == "wait" {
		s.wait(ctx)
		return engine.Relation{}, stopped()
	}
	if ref.Name == "crowd" {
		return engine.Relation{Ref: ref, Columns: crowdColumns()}, nil
	}
	if ref.Name == "throng" {
		// Half the crowd: a description of about 10 MiB, within any
		// answer's budget.
		return engine.Relation{Ref: ref, Columns: crowdColumns()[:Crowd/2]}, nil
	}
	if ref.Name == "locked" {
		return engine.Relation{}, locked()
	}
	if ref.Name == Cautioned {
		return engine.Relation{Ref: ref, Columns: []engine.Column{{Name: "id", Type: "int", Class: engine.ClassInteger,
			Settable: engine.Settable{Insert: true, Update: true, Text: true}}},
			Caution: caution(), Edit: engine.Editing{Insert: true, Reason: "stub.edit.no_key"}}, nil
	}
	if ref.Name != "t" {
		return engine.Relation{}, notFound("the table")
	}
	def := "0"
	return engine.Relation{Ref: ref, Key: []string{"id"}, Edit: engine.Editing{Insert: true, Update: true, Delete: true,
		Notes: []engine.Text{"stub.change.note"}}, Columns: []engine.Column{
		{Name: "id", Type: "int", Class: engine.ClassInteger, Default: &def, Filters: engine.Operators(), Sortable: true,
			Identity: engine.IdentityByDefault, Collation: "binary", Charset: "bytes", Keys: []engine.ColumnKey{
				{Kind: engine.KeyPrimary, Constraint: "t_pkey"},
				{Kind: engine.KeyForeign, Constraint: "t_parent", Target: &engine.Ref{Path: engine.Path{"app"}, Kind: engine.KindTable, Name: "t"}, TargetColumn: "id"},
			}, KeysCut: true, Settable: engine.Settable{Insert: true, Update: true, Text: true}},
		// The stub's name compares by its text and by whether it is empty
		// only, and does not sort: a column with a narrower answer.
		{Name: "name", Type: "text", Class: engine.ClassText, Nullable: true,
			Filters:  []engine.Operator{engine.OpContains, engine.OpStartsWith, engine.OpIsNull, engine.OpIsNotNull},
			Settable: engine.Settable{Insert: true, Update: true, Text: true}},
	}}, nil
}

// Cautioned is a relation with a caution: it describes with one, and reads and
// counts only with its token, CautionToken, which names the owners
// CautionOwners (more than engine.MaxCautionOwners of them, so that the core
// must cut them).
const (
	Cautioned    = "cautioned"
	CautionToken = "0123abcd"
)

// CautionOwners are the owners Cautioned's caution names.
var CautionOwners = func() []string {
	out := make([]string, engine.MaxCautionOwners+3)
	for i := range out {
		out[i] = fmt.Sprintf("owner%02d", i)
	}
	return out
}()

func caution() *engine.Caution {
	return &engine.Caution{Owners: slices.Clone(CautionOwners), Reason: "stub.caution", Token: CautionToken}
}

func (s *Session) Read(ctx context.Context, req engine.ReadRequest) (engine.Rows, error) {
	s.mu.Lock()
	s.lastRead = req
	s.mu.Unlock()
	var (
		cols []engine.Column
		all  [][]engine.Value
	)
	switch req.Relation.Name {
	case "wait":
		s.wait(ctx)
		return nil, stopped()
	case Cautioned:
		if req.Acknowledged != CautionToken {
			return nil, &engine.Error{Code: engine.CodeCaution, Message: "the caution is not acknowledged", Position: -1, Caution: caution()}
		}
		cols = []engine.Column{{Name: "id", Type: "int", Class: engine.ClassInteger}}
		all = [][]engine.Value{{{Text: "1", Size: 1}}}
	case "wait-rows":
		s.wait(ctx)
		fallthrough
	case "t":
		cols = []engine.Column{{Name: "id", Type: "int", Class: engine.ClassInteger}, {Name: "name", Type: "text", Class: engine.ClassText, Nullable: true}}
		all = [][]engine.Value{
			{{Text: "1", Size: 1}, {Text: "one", Size: 3}},
			{{Text: "2", Size: 1}, {Null: true}},
			{{Text: "3", Size: 1}, {Text: "three", Size: 5}},
		}
	case "distinct":
		// Like "wide", but every cell's text is its own, made as the row
		// is read and held by nobody but the reader: what a driver that
		// reads from the network gives.
		for i := range WideColumns {
			cols = append(cols, engine.Column{Name: fmt.Sprintf("c%d", i), Type: "text", Class: engine.ClassText})
		}
		return &distinctRows{cols: cols, max: req.Limits.MaxRows, at: int(req.Offset)}, nil
	case "crowd":
		cols = crowdColumns()
	case "wide":
		for i := range WideColumns {
			cols = append(cols, engine.Column{Name: fmt.Sprintf("c%d", i), Type: "text", Class: engine.ClassText})
		}
		for range WideRows {
			row := make([]engine.Value, WideColumns)
			for i := range row {
				row[i] = engine.Value{Text: wideText, Size: WideCell}
			}
			all = append(all, row)
		}
	default:
		return nil, notFound("the table")
	}
	if req.Offset < int64(len(all)) {
		all = all[req.Offset:]
	} else {
		all = nil
	}
	return newRows(cols, all, req.Limits.MaxRows), nil
}

func (s *Session) Count(ctx context.Context, req engine.CountRequest) (engine.Count, error) {
	if req.Relation.Name == "wait" {
		s.wait(ctx)
		return engine.Count{}, stopped()
	}
	if req.Relation.Name == Cautioned {
		if req.Acknowledged != CautionToken {
			return engine.Count{}, &engine.Error{Code: engine.CodeCaution, Message: "the caution is not acknowledged", Position: -1, Caution: caution()}
		}
		return engine.Count{Rows: 1}, nil
	}
	if req.Relation.Name != "t" {
		return engine.Count{}, notFound("the table")
	}
	return engine.Count{Rows: 3, Estimated: req.Estimate && len(req.Filter) == 0}, nil
}

func (s *Session) Console(ctx context.Context, scope engine.Path) (engine.Console, error) {
	if len(scope) == 1 && scope[0] == "wait" {
		s.wait(ctx)
		return nil, stopped()
	}
	if len(scope) == 1 && scope[0] == NoCheckUser {
		return nil, noPasswordCheck()
	}
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return nil, &engine.Error{Code: engine.CodeConnectionLost, Position: -1}
	}
	c := &Console{session: s, id: fmt.Sprint(len(s.consoles) + 1),
		place: engine.Place{Path: slices.Clone(scope), User: s.user}}
	s.mu.Unlock()

	d := s.driver
	d.mu.Lock()
	gate := d.consoleGate
	if gate != nil {
		d.heldConsoles++
	}
	d.mu.Unlock()
	if gate != nil {
		<-gate
		d.mu.Lock()
		d.heldConsoles--
		d.mu.Unlock()
	}

	s.mu.Lock()
	s.consoles = append(s.consoles, c)
	s.mu.Unlock()
	return c, nil
}

func (s *Session) Activity(context.Context) (engine.Running, error) {
	var out engine.Running
	if s.user == "crowd" {
		text, cut := engine.CutText(strings.Repeat(crowdText, 3), engine.ActivityText)
		for i := range Crowd {
			if len(out.Entries) == engine.MaxActivity {
				out.More = true
				break
			}
			out.Entries = append(out.Entries, engine.Activity{ID: fmt.Sprint(i), User: s.user, Container: crowdDatabase,
				Statement: text, StatementCut: cut})
		}
		return out, nil
	}
	for _, c := range s.Consoles() {
		c.mu.Lock()
		if c.sleeping != nil {
			out.Entries = append(out.Entries, engine.Activity{ID: c.id, User: s.user, Statement: c.sleepText, Since: c.since, Own: true})
		}
		c.mu.Unlock()
	}
	return out, nil
}

func (s *Session) Stop(_ context.Context, id string) error {
	for _, c := range s.Consoles() {
		c.mu.Lock()
		stop := c.sleeping
		c.mu.Unlock()
		if c.id == id && stop != nil {
			stop()
			return nil
		}
	}
	return notFound("the statement")
}

func (s *Session) Close() error {
	s.driver.waitClose()
	s.mu.Lock()
	s.closed = true
	busy := s.busy
	s.mu.Unlock()
	if busy > 0 {
		s.driver.mu.Lock()
		s.driver.closedUnderCall++
		s.driver.mu.Unlock()
	}
	// The session's own connections go with it; this is the driver's own
	// doing, not a call the core makes on a closed console.
	for _, c := range s.Consoles() {
		c.mu.Lock()
		c.closed = true
		c.inTx = false
		c.mu.Unlock()
	}
	return nil
}

// Console is a stub console. Statements are cut at semicolons; what a
// statement does is told by its first word. "sleep" runs until it is stopped
// or its context ends; "pause N" waits N milliseconds; "fail" fails; "explode"
// fails with an error that is not an *engine.Error; "wide R B" returns R rows
// of one column, each cell B bytes long; "many R C M B" returns R results, each
// with C columns and no rows and M messages of B bytes, made one at a time as
// they are read. "move path A B", "move search A B" and "move user U" move the
// console's place (see Place): its path, its search list or its user; they
// change the session.
type Console struct {
	session *Session
	id      string

	mu        sync.Mutex
	closed    bool
	inTx      bool
	ran       []string
	sleeping  context.CancelFunc
	sleepText string
	since     time.Time
	// place is where a statement would run now: at first the path the
	// console was opened in and the session's user, with no search list.
	place engine.Place
}

// Move moves the console's place without a statement of its own, as what
// another session does on the server may (a schema dropped, a role taken
// away).
func (c *Console) Move(p engine.Place) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.place = p
}

// Place answers as SetPlace decides: the console's place, CodeNotNow, or an
// engine error.
func (c *Console) Place(ctx context.Context) (engine.Place, error) {
	c.noteAfterClose()
	d := c.session.driver
	d.mu.Lock()
	d.placeCalls++
	mode, gate := d.placeMode, d.placeGate
	if gate != nil {
		d.heldPlaces++
	}
	d.mu.Unlock()
	if gate != nil {
		// A held Place honours its context, as the contract asks: the
		// run's end interrupts it.
		select {
		case <-gate:
		case <-ctx.Done():
		}
		d.mu.Lock()
		d.heldPlaces--
		d.mu.Unlock()
		if ctx.Err() != nil {
			return engine.Place{}, stopped()
		}
	}
	switch mode {
	case PlaceNotNow:
		return engine.Place{}, &engine.Error{Code: engine.CodeNotNow, Message: "not now", Position: -1}
	case PlaceFails:
		return engine.Place{}, &engine.Error{Code: engine.CodeEngine, Message: "could not ask with password " + Password, Position: -1}
	}
	if err := ctx.Err(); err != nil {
		return engine.Place{}, stopped()
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	return engine.Place{Path: slices.Clone(c.place.Path), Search: slices.Clone(c.place.Search), User: c.place.User}, nil
}

// IsClosed reports whether the console was closed.
func (c *Console) IsClosed() bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.closed
}

// Ran returns the statements the console ran.
func (c *Console) Ran() []string {
	c.mu.Lock()
	defer c.mu.Unlock()
	return append([]string(nil), c.ran...)
}

func effect(text string) engine.Effect {
	words := strings.Fields(strings.ToLower(text))
	if len(words) == 0 {
		return engine.EffectUnknown
	}
	hasWhere := strings.Contains(strings.ToLower(text), " where ")
	switch words[0] {
	case "select", "sleep", "fail", "pause", "explode", "wide", "many", "deaf":
		return engine.EffectRead
	case "insert":
		return engine.EffectWrite
	case "update", "delete":
		if hasWhere {
			return engine.EffectWrite
		}
		return engine.EffectDestructive
	case "drop", "truncate":
		return engine.EffectDestructive
	case "create":
		return engine.EffectStructure
	case "begin", "commit", "rollback":
		return engine.EffectTransaction
	case "set", "move":
		return engine.EffectSession
	}
	return engine.EffectUnknown
}

// noteAfterClose counts a call on the console after it was closed.
func (c *Console) noteAfterClose() {
	c.mu.Lock()
	closed := c.closed
	c.mu.Unlock()
	if closed {
		d := c.session.driver
		d.mu.Lock()
		d.afterClose++
		d.mu.Unlock()
	}
}

func (c *Console) Split(script string) ([]engine.Statement, error) {
	c.noteAfterClose()
	var out []engine.Statement
	offset := 0
	for _, part := range strings.Split(script, ";") {
		trimmed := strings.TrimSpace(part)
		if trimmed != "" {
			start := offset + strings.Index(part, trimmed)
			out = append(out, engine.Statement{Text: trimmed, Offset: start, Effect: effect(trimmed)})
		}
		offset += len(part) + 1
	}
	return out, nil
}

func (c *Console) Run(ctx context.Context, st engine.Statement, limits engine.Limits) (engine.Outcome, error) {
	c.noteAfterClose()
	c.mu.Lock()
	if c.closed {
		c.mu.Unlock()
		return nil, &engine.Error{Code: engine.CodeConnectionLost, Position: -1}
	}
	c.ran = append(c.ran, st.Text)
	c.mu.Unlock()
	word := strings.ToLower(strings.Fields(st.Text)[0])
	switch word {
	case "sleep":
		ctx, cancel := context.WithCancelCause(ctx)
		stopped := fmt.Errorf("stopped by request")
		c.mu.Lock()
		c.sleeping, c.sleepText, c.since = func() { cancel(stopped) }, st.Text, time.Now()
		c.mu.Unlock()
		<-ctx.Done()
		c.mu.Lock()
		c.sleeping = nil
		c.mu.Unlock()
		if context.Cause(ctx) == context.DeadlineExceeded {
			return nil, &engine.Error{Code: engine.CodeTimeLimit, Message: "statement timeout", Position: -1}
		}
		return nil, &engine.Error{Code: engine.CodeStopped, Message: "canceling statement due to user request", Position: -1}
	case "deaf":
		c.session.driver.mu.Lock()
		gate := c.session.driver.deaf
		c.session.driver.mu.Unlock()
		if gate != nil {
			<-gate
		}
	case "fail":
		return nil, &engine.Error{Code: engine.CodeStatement, Message: "syntax error at or near \"fail\"", State: "42601", Position: st.Offset + 1}
	case "explode":
		return nil, undescribed()
	case "pause":
		ms, _ := strconv.Atoi(argument(st.Text, 1))
		select {
		case <-time.After(time.Duration(ms) * time.Millisecond):
		case <-ctx.Done():
			return nil, &engine.Error{Code: engine.CodeStopped, Message: "canceling statement due to user request", Position: -1}
		}
	case "many":
		var n [4]int
		for i := range n {
			n[i], _ = strconv.Atoi(argument(st.Text, i+1))
		}
		return &manyOutcome{results: n[0], columns: n[1], messages: n[2], size: n[3]}, nil
	case "wide":
		n, _ := strconv.Atoi(argument(st.Text, 1))
		size, _ := strconv.Atoi(argument(st.Text, 2))
		text := strings.Repeat("w", size)
		rows := make([][]engine.Value, n)
		for i := range rows {
			rows[i] = []engine.Value{{Text: text, Size: int64(size)}}
		}
		cols := []engine.Column{{Name: "w", Type: "text", Class: engine.ClassText}}
		return &outcome{results: []engine.Result{{Rows: newRows(cols, rows, limits.MaxRows), Affected: -1}}}, nil
	case "move":
		words := strings.Fields(st.Text)
		c.mu.Lock()
		switch strings.ToLower(argument(st.Text, 1)) {
		case "path":
			c.place.Path = engine.Path(words[2:])
		case "search":
			c.place.Search = words[2:]
		case "user":
			c.place.User = strings.Join(words[2:], " ")
		}
		c.mu.Unlock()
	case "begin":
		c.mu.Lock()
		c.inTx = true
		c.mu.Unlock()
	case "commit", "rollback":
		c.mu.Lock()
		c.inTx = false
		c.mu.Unlock()
	case "select":
		cols := []engine.Column{{Name: "n", Type: "int", Class: engine.ClassInteger, Nullable: true}}
		rows := [][]engine.Value{{{Text: "1", Size: 1}}, {{Text: "2", Size: 1}}}
		return &outcome{results: []engine.Result{{Rows: newRows(cols, rows, limits.MaxRows), Affected: -1}}}, nil
	}
	return &outcome{results: []engine.Result{{Affected: 1, Messages: []string{"NOTICE: done"}}}}, nil
}

// argument returns the i-th word of a statement, or "".
func argument(text string, i int) string {
	words := strings.Fields(text)
	if i < len(words) {
		return words[i]
	}
	return ""
}

func (c *Console) InTransaction() bool {
	c.noteAfterClose()
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.inTx
}

func (c *Console) Close() error {
	c.noteAfterClose()
	c.session.driver.waitClose()
	c.mu.Lock()
	defer c.mu.Unlock()
	c.closed = true
	c.inTx = false
	return nil
}

type outcome struct {
	results []engine.Result
	next    int
}

func (o *outcome) Next(context.Context) (engine.Result, error) {
	if o.next >= len(o.results) {
		return engine.Result{}, io.EOF
	}
	o.next++
	return o.results[o.next-1], nil
}

func (o *outcome) Close() error { return nil }

// manyOutcome makes its results as they are read, so that only what the core
// keeps of them stays in memory.
type manyOutcome struct {
	results, columns, messages, size int
	next                             int
}

func (o *manyOutcome) Next(context.Context) (engine.Result, error) {
	if o.next >= o.results {
		return engine.Result{}, io.EOF
	}
	o.next++
	cols := make([]engine.Column, o.columns)
	for i := range cols {
		cols[i] = engine.Column{Name: fmt.Sprintf("c%d", i), Type: "text", Class: engine.ClassText}
	}
	messages := make([]string, o.messages)
	for i := range messages {
		messages[i] = strings.Repeat("n", o.size)
	}
	return engine.Result{Rows: newRows(cols, nil, 0), Affected: -1, Messages: messages}, nil
}

func (o *manyOutcome) Close() error { return nil }

type rows struct {
	cols  []engine.Column
	all   [][]engine.Value
	max   int
	at    int
	more  bool
	value []engine.Value
}

// distinctRows are the rows of the table "distinct": WideRows rows, made one
// at a time, each cell WideCell bytes of a text no other cell shares.
type distinctRows struct {
	cols  []engine.Column
	max   int
	at    int
	read  int
	more  bool
	value []engine.Value
}

func (r *distinctRows) Columns() []engine.Column { return r.cols }
func (r *distinctRows) Next(context.Context) bool {
	if r.at >= WideRows {
		return false
	}
	if r.max > 0 && r.read >= r.max {
		r.more = true
		return false
	}
	row := make([]engine.Value, len(r.cols))
	for i := range row {
		text := []byte(strings.Repeat("d", WideCell))
		copy(text, fmt.Sprintf("%d.%d.", r.at, i))
		row[i] = engine.Value{Text: string(text), Size: WideCell}
	}
	r.value = row
	r.at++
	r.read++
	return true
}
func (r *distinctRows) Row() []engine.Value { return r.value }
func (r *distinctRows) More() bool          { return r.more }
func (r *distinctRows) Err() error          { return nil }
func (r *distinctRows) Close() error        { r.value = nil; return nil }

func newRows(cols []engine.Column, all [][]engine.Value, max int) *rows {
	return &rows{cols: cols, all: all, max: max}
}

func (r *rows) Columns() []engine.Column { return r.cols }
func (r *rows) Next(context.Context) bool {
	if r.at >= len(r.all) {
		return false
	}
	if r.max > 0 && r.at >= r.max {
		r.more = true
		return false
	}
	r.value = r.all[r.at]
	r.at++
	return true
}
func (r *rows) Row() []engine.Value { return r.value }
func (r *rows) More() bool          { return r.more }
func (r *rows) Err() error          { return nil }
func (r *rows) Close() error        { return nil }

// Clock is a clock the tests move by hand.
type Clock struct {
	mu sync.Mutex
	t  time.Time
}

// NewClock returns a clock set to a fixed time.
func NewClock() *Clock { return &Clock{t: time.Date(2026, 12, 4, 10, 0, 0, 0, time.UTC)} }

// Now returns the clock's time.
func (c *Clock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.t
}

// Add moves the clock forward.
func (c *Clock) Add(d time.Duration) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.t = c.t.Add(d)
}
