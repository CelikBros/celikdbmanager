package engine

import (
	"slices"
	"strconv"
	"unicode/utf8"
)

// A sign-in of the panel way reaches only the databases its registration
// lists (OpenOptions.Databases). The driver holds the list: it opens no
// connection that belongs to a database outside it, answers only listed
// databases when it lists the server's, and refuses a place, a plan or a
// console that names another database with CodeDatabaseNotListed before
// anything is sent to the server. What a driver holds and what only the
// server's own grants hold is said in each driver's comments: a statement a
// person writes in a console is never parsed to find the databases it names.

// CodeDatabaseNotListed: the request names a database outside the ones the
// sign-in may reach (OpenOptions.Databases). Nothing was sent to the server.
const CodeDatabaseNotListed Code = "database_not_listed"

// Listed is the databases a session may reach: nil reaches every database
// (no bound, the stand-alone way). Names compare byte for byte.
type Listed struct {
	names []string
	set   map[string]bool
}

// NewListed returns the bound of names, or nil when names is nil.
func NewListed(names []string) *Listed {
	if names == nil {
		return nil
	}
	l := &Listed{names: slices.Clone(names), set: make(map[string]bool, len(names))}
	for _, n := range names {
		l.set[n] = true
	}
	return l
}

// Allows reports whether the database may be reached.
func (l *Listed) Allows(database string) bool { return l == nil || l.set[database] }

// Names returns the listed names, in their order; nil for no bound.
func (l *Listed) Names() []string {
	if l == nil {
		return nil
	}
	return slices.Clone(l.names)
}

// Check refuses a database the session may not reach.
func (l *Listed) Check(database string) error {
	if l.Allows(database) {
		return nil
	}
	return &Error{Code: CodeDatabaseNotListed, Position: -1, Message: boundName("the database " + strconv.Quote(database) +
		" is not one of the databases this sign-in may reach; nothing was sent to the database server")}
}

// CheckPath refuses a place whose first level, a database (the driver's
// hierarchy starts with KindDatabase), the session may not reach. An empty
// path names no database.
func (l *Listed) CheckPath(p Path) error {
	if len(p) == 0 {
		return nil
	}
	return l.Check(p[0])
}

// CheckRef refuses an object in a database the session may not reach, or a
// database object (KindDatabase at the top level) it may not reach.
func (l *Listed) CheckRef(r Ref) error {
	if len(r.Path) == 0 && r.Kind == KindDatabase {
		return l.Check(r.Name)
	}
	return l.CheckPath(r.Path)
}

// CheckTable refuses a change of a table's structure that names a database
// the session may not reach: the table's own, or the table a foreign key the
// request adds points at (a constraint added, or one of a table made).
func (l *Listed) CheckTable(req TableRequest) error {
	if l == nil {
		return nil
	}
	if err := l.CheckRef(req.Table); err != nil {
		return err
	}
	for _, op := range req.Ops {
		if op.Constraint != nil && op.Constraint.Target != nil {
			if err := l.CheckRef(*op.Constraint.Target); err != nil {
				return err
			}
		}
		if op.Table == nil {
			continue
		}
		for _, c := range op.Table.Constraints {
			if c.Target != nil {
				if err := l.CheckRef(*c.Target); err != nil {
					return err
				}
			}
		}
	}
	return nil
}

// boundName keeps a message that quotes a name the person sent within a few
// hundred bytes, cut at a character's start.
func boundName(s string) string {
	const most = 400
	if len(s) <= most {
		return s
	}
	cut := most
	for cut > 0 && !utf8.RuneStart(s[cut]) {
		cut--
	}
	return s[:cut] + "…"
}
