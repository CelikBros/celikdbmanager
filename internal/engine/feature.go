package engine

import (
	"fmt"
	"sort"
	"strings"
)

// Feature names one thing the tool can do with a database.
//
// Shared features are listed in this package (see Features); every driver must
// answer for each of them. A feature only one engine has is declared by its
// driver (see OwnFeature) and carries the driver's identifier as a prefix, so
// adding it never changes the core.
type Feature string

// Shared features. The list grows one stage at a time: a feature enters it
// together with the section of the conformance suite that proves it, so a driver
// cannot answer for something nobody can check.
const (
	// TreeBrowse: the tree of containers and objects can be listed.
	TreeBrowse Feature = "tree.browse"
	// DataRead: a table or view can be read page by page, sorted and filtered.
	DataRead Feature = "data.read"
	// DataCountEstimate: the engine can say roughly how many rows a table has
	// without reading all of them.
	DataCountEstimate Feature = "data.count_estimate"
	// SQLRun: the person's own SQL runs under a time limit and a row limit.
	SQLRun Feature = "sql.run"
	// SQLCancel: a running statement can be stopped.
	SQLCancel Feature = "sql.cancel"
	// SQLServerTimeLimit: the engine itself ends a statement that runs too
	// long, in addition to the tool's own limit.
	SQLServerTimeLimit Feature = "sql.server_time_limit"
	// ActivityList: the statements running on the server can be listed.
	ActivityList Feature = "activity.list"
	// ConnectSocket: a connection through a local socket.
	ConnectSocket Feature = "connect.socket"
	// ConnectTLS: a network connection protected by TLS.
	ConnectTLS Feature = "connect.tls"

	// StructureRead: the groups of objects in a container with their counts
	// (Session.Kinds), the parts of one object (Session.Outline) and its
	// facts (Session.Facts) can be read.
	StructureRead Feature = "structure.read"
	// The shared sections (Session.Section): a table's indexes, its foreign
	// keys, the foreign keys of other tables that point at it, and its
	// check constraints. Each is a feature of its own, and a section of its
	// own (see SectionInfo).
	StructureIndexes     Feature = "structure.indexes"
	StructureForeignKeys Feature = "structure.foreign_keys"
	StructureReferencing Feature = "structure.referencing"
	StructureChecks      Feature = "structure.checks"

	// DataChange: rows of a table can be inserted, changed and deleted one
	// by one, each change planned, shown as SQL with its parameters and run
	// by its plan (Session.Plan).
	DataChange Feature = "data.change"
)

// Class says who owns a shared feature.
type Class int

const (
	// Common features are the same for every engine and owned by the core.
	// A driver must make them work: its answer is Supported or Differs,
	// never NotSupported.
	Common Class = iota + 1
	// Varying features are the same idea done differently from engine to
	// engine. A driver may answer NotSupported; the screens then leave the
	// feature out for that engine.
	Varying
)

// FeatureInfo describes one shared feature.
type FeatureInfo struct {
	ID    Feature
	Class Class
	// Title is the feature's name in the generated table, in English.
	Title string
}

// Features returns the shared features in the order the generated table shows
// them.
func Features() []FeatureInfo {
	return append([]FeatureInfo(nil), sharedFeatures...)
}

var sharedFeatures = []FeatureInfo{
	{TreeBrowse, Common, "Browse the tree of objects"},
	{DataRead, Common, "Read a table: page, sort, filter"},
	{SQLRun, Common, "Run SQL under a time limit and a row limit"},
	{SQLCancel, Common, "Stop a running statement"},
	{ActivityList, Common, "List the running statements"},
	{StructureRead, Common, "Show an object's parts and facts, and the groups of a container with their counts"},
	{DataCountEstimate, Varying, "Row count without reading the whole table"},
	{SQLServerTimeLimit, Varying, "Time limit enforced by the engine itself"},
	{ConnectSocket, Varying, "Connect through a local socket"},
	{ConnectTLS, Varying, "Connect over the network with TLS"},
	{StructureIndexes, Varying, "Show a table's indexes"},
	{StructureForeignKeys, Varying, "Show a table's foreign keys"},
	{StructureReferencing, Varying, "Show the foreign keys of other tables that point at a table"},
	{StructureChecks, Varying, "Show a table's check constraints"},
	{DataChange, Varying, "Insert, change and delete rows, each shown as SQL before it runs"},
	{StructureChange, Varying, "Make, change and drop tables, columns, constraints and indexes, each shown as SQL before it runs"},
	{StructureColumnPlace, Varying, "Choose a column's place among the table's columns"},
	{StructureIndexCondition, Varying, "Make an index of only the rows that meet a condition"},
	{StructureIndexPrefix, Varying, "Make an index of only the beginning of a column's values"},
	{StructureIndexRename, Varying, "Rename an index"},
	{DefinitionChange, Varying, "Make, replace, rename and drop views, functions, procedures, triggers and the other objects defined by a text, each shown as SQL before it runs"},
}

// Support is a driver's answer for one feature.
type Support int

const (
	// Unanswered is the zero value. It is never a valid answer: a driver that
	// leaves a shared feature unanswered is refused at registration.
	Unanswered Support = iota
	// Supported: the feature works as its title says.
	Supported
	// NotSupported: the engine does not have it. The screens leave it out.
	NotSupported
	// Differs: the feature works, with a difference the person should know.
	// The answer's Note says how.
	Differs
)

func (s Support) String() string {
	switch s {
	case Supported:
		return "supported"
	case NotSupported:
		return "not supported"
	case Differs:
		return "differs"
	default:
		return "unanswered"
	}
}

// Answer is what a driver says about one feature.
type Answer struct {
	Support Support
	// Note is one English sentence. It is required with Differs (how it
	// differs) and optional with NotSupported (why).
	Note string
}

// Available reports whether the screens may offer the feature.
func (a Answer) Available() bool {
	return a.Support == Supported || a.Support == Differs
}

// Declaration is a driver's answers for the shared features: what the engine
// family can do at its best across the versions the driver supports. It is the
// source of the generated feature-by-engine table.
type Declaration map[Feature]Answer

// OwnFeature is a feature only this driver's engine has. Its ID starts with the
// driver's identifier and a colon, for example "postgresql:extensions".
type OwnFeature struct {
	ID    Feature
	Title string
	// Note is optional: one English sentence shown beside the title.
	Note string
}

// Set is what one open session can do: the driver's Declaration narrowed to the
// server it is connected to (its product, its version, its settings). A Set never
// offers what the Declaration does not.
type Set struct {
	answers map[Feature]Answer
}

// NewSet builds a Set from answers. A driver calls it when a session opens.
func NewSet(answers map[Feature]Answer) Set {
	copied := make(map[Feature]Answer, len(answers))
	for id, a := range answers {
		copied[id] = a
	}
	return Set{answers: copied}
}

// Has reports whether the session offers the feature. A feature the Set does
// not know is not offered.
func (s Set) Has(id Feature) bool {
	return s.answers[id].Available()
}

// Answer returns the session's answer for the feature and whether it has one.
func (s Set) Answer(id Feature) (Answer, bool) {
	a, ok := s.answers[id]
	return a, ok
}

// Features returns the identifiers the Set answers for, sorted.
func (s Set) Features() []Feature {
	ids := make([]Feature, 0, len(s.answers))
	for id := range s.answers {
		ids = append(ids, id)
	}
	sort.Slice(ids, func(i, j int) bool { return ids[i] < ids[j] })
	return ids
}

// Narrows reports an error when the Set offers something the driver's
// declaration does not: a session may lose features against the declaration
// (an older server, a missing right) and never gain one.
func (s Set) Narrows(d Driver) error {
	decl := d.Declaration()
	own := make(map[Feature]bool)
	for _, f := range d.OwnFeatures() {
		own[f.ID] = true
	}
	for _, id := range s.Features() {
		if !s.answers[id].Available() {
			continue
		}
		if own[id] {
			continue
		}
		if a, ok := decl[id]; !ok || !a.Available() {
			return fmt.Errorf("session offers %q, which driver %q does not declare", id, d.Info().ID)
		}
	}
	return nil
}

// checkDeclaration refuses a driver whose answers are incomplete or untrue to
// the rules above. It is the reason the generated table has no blank cell.
func checkDeclaration(d Driver) error {
	id := d.Info().ID
	decl := d.Declaration()
	known := make(map[Feature]FeatureInfo, len(sharedFeatures))
	for _, f := range sharedFeatures {
		known[f.ID] = f
		a, ok := decl[f.ID]
		if !ok || a.Support == Unanswered {
			return fmt.Errorf("driver %q gives no answer for %q", id, f.ID)
		}
		if a.Support < Supported || a.Support > Differs {
			return fmt.Errorf("driver %q gives an unknown answer for %q", id, f.ID)
		}
		if f.Class == Common && a.Support == NotSupported {
			return fmt.Errorf("driver %q answers not supported for %q, which every engine must have", id, f.ID)
		}
		if a.Support == Differs && strings.TrimSpace(a.Note) == "" {
			return fmt.Errorf("driver %q answers differs for %q without saying how", id, f.ID)
		}
	}
	for fid := range decl {
		if _, ok := known[fid]; !ok {
			return fmt.Errorf("driver %q answers for %q, which is not a shared feature", id, fid)
		}
	}
	seen := make(map[Feature]bool)
	for _, f := range d.OwnFeatures() {
		if !strings.HasPrefix(string(f.ID), id+":") || len(f.ID) == len(id)+1 {
			return fmt.Errorf("driver %q declares its own feature %q without its %q prefix", id, f.ID, id+":")
		}
		if strings.TrimSpace(f.Title) == "" {
			return fmt.Errorf("driver %q declares its own feature %q without a title", id, f.ID)
		}
		if seen[f.ID] {
			return fmt.Errorf("driver %q declares its own feature %q twice", id, f.ID)
		}
		seen[f.ID] = true
	}
	return nil
}
