package engine

import (
	"context"
	"fmt"
	"regexp"
	"sort"
)

// Driver is one engine family. It is written once, registered at start-up and
// shared by every session.
type Driver interface {
	// Info identifies the driver.
	Info() Info

	// Declaration answers for every shared feature. See Declaration.
	Declaration() Declaration

	// OwnFeatures lists what only this engine has.
	OwnFeatures() []OwnFeature

	// Hierarchy lists the container levels between a server and its tables,
	// outermost first. It is the driver's answer to "what is a database
	// here": two levels where a database holds schemas, one where a database
	// is the only container, none where the connection is a single file.
	Hierarchy() []Level

	// ConnectionForm describes what the connection screen asks for. The core
	// draws it without knowing what the fields mean.
	ConnectionForm() []Field

	// Texts returns the driver's own product texts, in every language.
	Texts() Texts

	// Sections declares the sections of an object's structure the driver
	// answers (Session.Section): one for each shared section it answers as
	// available, and one for each of its own features that is a section.
	// See SectionInfo.
	Sections() []SectionInfo

	// OwnKinds gives the driver's own kinds of object their texts. Every
	// own kind a listing, a group or a section names is declared here.
	OwnKinds() []OwnKind

	// Open signs in to one server as one database user. The secrets are used
	// for the sign-in and are kept only as long as the session needs them to
	// reach another container on the same server; they are never written
	// anywhere and never appear in an error.
	//
	// Where the engine signs in with a password, a sign-in must rest on the
	// person's password: Open, and every later connection the session makes
	// for any of its work, fails with CodeNoPasswordCheck when no password
	// was given (before any connection is made) or when the server let the
	// connection through without asking for and checking the password given
	// (the connection is closed before anything of the driver's runs on it).
	// There is no way to turn this off.
	Open(ctx context.Context, target Target, secrets Secrets) (Session, error)
}

// Info identifies a driver.
type Info struct {
	// ID is stable, lower-case and used in stored connections: letters,
	// digits and hyphens, starting with a letter.
	ID string
	// Name is the engine family's name as its own project writes it.
	Name string
}

// Level is one container level of an engine.
type Level struct {
	Kind Kind
	// Title is the level's name on the screens.
	Title Text
}

// Target says where to connect: the values of the connection form's fields that
// are not secret. It may be stored.
type Target struct {
	// Driver is the Info.ID of the driver the target belongs to.
	Driver string
	// Values holds one entry per form field, by Field.Key.
	Values map[string]string
}

// Session is one sign-in to one server as one database user.
//
// A session may hold several connections (for example one per database on an
// engine whose connections are bound to a database); that is the driver's
// business. Every method honours its context: when the context ends, the method
// stops the work on the server and returns.
//
// The methods of a session may be called from several goroutines at once: a
// slow call (a first connection to another database, a long read) holds up no
// other call. Close may be called while other calls run; they then stop their
// work and end with an Error of CodeConnectionLost, and every call after Close
// answers the same. A Console keeps its own rule (see Console): one Run at a
// time, and its Outcome closed before the next.
type Session interface {
	// Server says what the session is connected to.
	Server() Server

	// Features says what this session can do. See Set.
	Features() Set

	// List returns one page of the containers or objects directly inside
	// parent: those whose names come after after (all of them when after is
	// ""), in the order of NameLess (the bytes of the name), at most
	// ListPage of them; Listing.More reports that more follow. With no kinds
	// it returns everything the tree shows at that place; with kinds, only
	// objects of those kinds, in one order across them. The names of one
	// listing are unique: a driver answers in one listing only kinds whose
	// names the engine keeps apart from each other. The bound is applied on
	// the server: the driver asks for one object more than ListPage, in that
	// order and after that name, and reads no other.
	//
	// At the innermost level, kinds whose names the engine keeps apart from
	// the tables' (functions and procedures, for example) are answered only
	// when they are asked for, each in a listing of its own, and a listing
	// that asks for kinds of two such namespaces at once is refused with
	// CodeNotSupported. With no kinds the listing answers the kinds that
	// share the tables' namespace.
	//
	// The texts that List, Describe and Activity hand out, and the Message of
	// every Error a driver returns, are bounded: at most 16 KiB of the text,
	// cut at the edge of a character, followed by the mark "…" (three bytes)
	// when it was cut. Tighter bounds, flagged instead of marked, hold for an
	// object's comment in a listing (ListComment), a column's type, default
	// and comment (ColumnText), a column's choices (MaxChoices) and a running
	// statement's text (ActivityText). Names (of containers, objects,
	// columns, users) are never cut; each engine bounds them itself, and its
	// driver says where.
	List(ctx context.Context, parent Path, after string, kinds ...Kind) (Listing, error)

	// Describe returns the columns and the row key of a table or view. It
	// finds a relation by its name whatever page of a listing it is on, a
	// partition too where the engine leaves partitions out of a listing. The
	// number of columns is bounded by the engine; each driver says where.
	Describe(ctx context.Context, ref Ref) (Relation, error)

	// Read returns rows of a table or view.
	//
	// Where the relation has a Caution, the driver computes it again for the
	// read, under the read's own lock where the engine has one, and refuses
	// with CodeCaution (Error.Caution set to the caution as it stands) unless
	// the request's Acknowledged is its token. A wait for a lock that another
	// session holds past StructureLockWait is answered with CodeLocked, as a
	// structure read's is.
	Read(ctx context.Context, req ReadRequest) (Rows, error)

	// Count returns the number of rows the request's filter matches. The
	// caution and the lock limit hold for it as for Read, for a count; an
	// estimate from the engine's own figures reads no row.
	Count(ctx context.Context, req CountRequest) (Count, error)

	// Console opens a place to run the person's own SQL, inside the given
	// container. It holds one connection of its own, so that a transaction
	// the person opens stays theirs.
	Console(ctx context.Context, scope Path) (Console, error)

	// Activity lists the statements running on the server that this user may
	// see, at most MaxActivity of them; Running.More reports that there
	// were more. The bound is applied on the server, as List's is.
	Activity(ctx context.Context) (Running, error)

	// Stop ends the running statement with the given Activity.ID, and only
	// that statement. When it has ended, or the ID is not one Activity
	// writes, Stop changes nothing and returns an Error with CodeNotFound;
	// it never ends a later statement of the same connection in its place,
	// save where the driver states a limit of its engine. A malformed ID is
	// refused without asking the server.
	Stop(ctx context.Context, id string) error

	// Kinds returns the groups of objects directly inside a container, in
	// the driver's order, with their counts (see KindCount), at most
	// MaxKinds of them. Every kind List answers at that place has its group,
	// and each count is the number of objects List answers for that kind.
	Kinds(ctx context.Context, parent Path) ([]KindCount, error)

	// Outline returns the sections an object has (see Outline): each
	// section the driver declares for the object's kind and the session
	// offers, in the order of Sections, with the number of rows Section
	// answers for it, or nil where that is not cheap. It finds the object
	// by its name, as Describe does.
	Outline(ctx context.Context, obj Ref) (Outline, error)

	// Facts returns what is known of an object as a whole, at most MaxFacts
	// facts of at most FactsBytes together (see Fact).
	Facts(ctx context.Context, obj Ref) ([]Fact, error)

	// Section returns one page of a section of an object: the rows whose
	// keys come after after (all of them when after is ""), in the order of
	// their keys, bounded as SectionPage and SectionPageRows say. A section the session does
	// not offer, or that the driver does not declare for the object's kind,
	// is refused with CodeNotSupported; an after the driver did not write
	// is refused with CodeNotFound, without asking the server.
	//
	// Kinds, Outline, Facts and Section read the engine's catalogue only
	// and run nothing of any database user's: no function, view or
	// expression of the object's owner or of anyone else runs with the
	// rights of the session's user. Each, and Describe, waits at most
	// StructureLockWait for a lock another session holds (CodeLocked), and
	// each of its statements runs at most StructureTimeout
	// (CodeTimeLimit). A fact the engine could not give in time is NULL
	// with a note instead (Fact.Note).
	Section(ctx context.Context, obj Ref, section Feature, after string) (SectionPage, error)

	// Plan plans a change of rows (see Change and ChangeRequest). It
	// describes the relation, holds the request to the description
	// (CheckChange), and answers the plan without changing anything. A
	// session that does not offer DataChange refuses with CodeNotSupported.
	// Where a change of the relation may run another account's code with the
	// session user's rights, the plan is refused with CodeCaution
	// (Error.Caution set) unless the request's Acknowledged is the caution's
	// token; the plan then carries the caution. A wait for a lock another
	// session holds past StructureLockWait answers CodeLocked.
	Plan(ctx context.Context, req ChangeRequest) (Change, error)

	// Close ends the sign-in and every connection and console it holds. It
	// may be called while other calls run (see Session): it stops their work
	// as the end of their contexts would.
	Close() error
}

// Server describes what a session is connected to.
type Server struct {
	// Product is the engine's own name for itself. One driver may serve more
	// than one product of a family.
	Product string
	// Version is the version as the server reports it.
	Version string
	// User is the database user the session signed in as.
	User string
}

// Registry holds the drivers the program was built with.
type Registry struct {
	drivers map[string]Driver
}

var driverID = regexp.MustCompile(`^[a-z][a-z0-9-]*$`)

// Register adds a driver. It refuses a driver whose identifier is malformed or
// taken, or whose answers break the rules of Declaration and OwnFeature.
func (r *Registry) Register(d Driver) error {
	info := d.Info()
	if !driverID.MatchString(info.ID) {
		return fmt.Errorf("driver identifier %q must be lower-case letters, digits and hyphens, starting with a letter", info.ID)
	}
	if info.Name == "" {
		return fmt.Errorf("driver %q has no name", info.ID)
	}
	if _, taken := r.drivers[info.ID]; taken {
		return fmt.Errorf("driver %q is registered twice", info.ID)
	}
	if err := checkDeclaration(d); err != nil {
		return err
	}
	if err := checkForm(info.ID, d.ConnectionForm()); err != nil {
		return err
	}
	if err := checkTexts(d); err != nil {
		return err
	}
	if err := checkStructure(d); err != nil {
		return err
	}
	if err := checkTransfer(d); err != nil {
		return err
	}
	if r.drivers == nil {
		r.drivers = make(map[string]Driver)
	}
	r.drivers[info.ID] = d
	return nil
}

// Driver returns the driver with the given identifier.
func (r *Registry) Driver(id string) (Driver, bool) {
	d, ok := r.drivers[id]
	return d, ok
}

// Drivers returns every registered driver, ordered by identifier.
func (r *Registry) Drivers() []Driver {
	ids := make([]string, 0, len(r.drivers))
	for id := range r.drivers {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	out := make([]Driver, 0, len(ids))
	for _, id := range ids {
		out = append(out, r.drivers[id])
	}
	return out
}
