package mariadb

import (
	"context"
	"database/sql"
	"encoding/hex"
	"errors"
	"strconv"
	"strings"
	"time"

	"github.com/CelikBros/celikdbmanager/internal/engine"
)

// Every statement of a structure read and of a description runs under the time
// limits of the contract, set for that statement alone: on MariaDB "SET
// STATEMENT lock_wait_timeout = 1, max_statement_time = 15 FOR ..." (lockWait; "SET
// STATEMENT"; lock_wait_timeout is the wait for a metadata lock, "Server System
// Variables": "Timeout in seconds for attempts to acquire metadata locks";
// max_statement_time ends the statement, "Aborting Statements that Exceed a
// Certain Time to Execute"). On MySQL, which has no SET STATEMENT, a SELECT
// takes the time limit as an optimizer hint, MAX_EXECUTION_TIME ("Optimizer
// Hints"), and no lock limit is set: the MySQL path was not run on the lab.
//
// The reads use information_schema, which shows the user what they hold some
// right on ("Information Schema", both manuals): an object the user may not
// see is not found. Each names its database and table with a plain equality
// first (sameName), so that the server looks the one table up instead of
// opening every table of the database ("Optimizing INFORMATION_SCHEMA Queries",
// MariaDB; the structure design's §13). Nothing they read runs code of a
// database user's: the structure design's canary (§10) read every table and
// statement used here as root over another account's routines, views and
// triggers, with nothing recorded.
func (s *session) structured(text string) string {
	if s.mariadb {
		return "SET STATEMENT lock_wait_timeout = " + strconv.FormatInt(int64(lockWait/time.Second), 10) +
			", max_statement_time = " + strconv.FormatInt(int64(engine.StructureTimeout/time.Second), 10) + " FOR " + text
	}
	rest, _ := strings.CutPrefix(text, "SELECT ")
	return "SELECT /*+ MAX_EXECUTION_TIME(" + strconv.FormatInt(engine.StructureTimeout.Milliseconds(), 10) + ") */ " + rest
}

// lockWait is the lock_wait_timeout of a structure read: half the contract's
// limit, because one read of information_schema may wait for a table's lock
// twice (run on the lab's 11.8.9: COLUMNS and STATISTICS under another
// session's exclusive lock each took twice lock_wait_timeout, 4 s for 2 s).
const lockWait = engine.StructureLockWait / 2

// errLockWait is ER_LOCK_WAIT_TIMEOUT, the error of a wait for a lock past
// lock_wait_timeout ("MariaDB Error Code Reference").
const errLockWait = 1205

// readWrap is wrap's answer for a structure read: a wait for a lock past its
// limit is engine.CodeLocked.
func (s *session) readWrap(err error) error {
	var e *engine.Error
	if errors.As(err, &e) && e.State == strconv.Itoa(errLockWait) && e.Code == engine.CodeEngine {
		out := *e
		out.Code = engine.CodeLocked
		return &out
	}
	return err
}

// eachRead is each for a statement of a structure read (structured).
//
// A read of information_schema that waits for a table's metadata lock past
// lock_wait_timeout does not fail on MariaDB: it answers without that table's
// rows, or with a row of NULLs whose TABLE_COMMENT is the error's text, and
// leaves the error as warning 1205 (run on the lab's 11.8.9 against CREATE
// TABLE ... SELECT holding the new table's exclusive lock: TABLES, COLUMNS
// and STATISTICS each so). So after each statement the warnings are read
// (SHOW WARNINGS, which takes no lock), and that warning is engine.CodeLocked:
// a section or a description is never silently empty for a lock. The error's
// message is the warning's own text, the engine's words as the contract asks
// (engine.Error.Message); what it means for the person, another session's lock
// past the tool's limit, is the code's to say.
func (p *pinned) eachRead(ctx context.Context, text string, args []any, fn func(*sql.Rows) error) error {
	if err := p.each(ctx, p.s.structured(text), args, fn); err != nil {
		return p.s.readWrap(err)
	}
	var locked *engine.Error
	err := p.each(ctx, "SHOW WARNINGS", nil, func(rows *sql.Rows) error {
		var (
			level, message string
			code           int
		)
		if err := rows.Scan(&level, &code, &message); err != nil {
			return err
		}
		if code == errLockWait && locked == nil {
			locked = &engine.Error{Code: engine.CodeLocked, State: strconv.Itoa(errLockWait), Position: -1,
				Message: bound(p.s.scrub(message))}
		}
		return nil
	})
	if err != nil {
		return err
	}
	if locked != nil {
		return locked
	}
	return nil
}

// read is one for a statement of a structure read.
func (p *pinned) read(ctx context.Context, text string, args []any, dest ...any) (bool, error) {
	found := false
	err := p.eachRead(ctx, text, args, func(rows *sql.Rows) error {
		if found {
			return nil
		}
		found = true
		return rows.Scan(dest...)
	})
	return found, err
}

// The bounds of the structure reads, asked of the server as the others are: a
// text one character over engine.MaxCellText, a page one row over sectionPage.
var cellCut = strconv.Itoa(engine.MaxCellText + 1)

// sectionPage is the most rows a page of a section holds; maxColumnKeys the
// most keys of a column. Lab tests lower them.
var (
	sectionPage   = engine.SectionPageRows
	maxColumnKeys = engine.MaxColumnKeys
)

// maxParts is the most columns an index or a foreign key has: 32 ("MariaDB
// Server Limitations": "Maximum number of columns in an index: 32"); a foreign
// key needs an index on its columns ("FOREIGN KEY", InnoDB). The statements of
// the indexes and the foreign keys read one row per column, and ask for
// maxParts rows for each row of the page and one more.
const maxParts = 32

// sectionKey writes a row's key: the bytes of each part of the row's place in
// the order (nameKey), in hexadecimal, joined by dots, which keeps the order
// of the bytes.
func sectionKey(parts ...string) string {
	out := make([]string, len(parts))
	for i, p := range parts {
		out[i] = hex.EncodeToString([]byte(p))
	}
	return strings.Join(out, ".")
}

// afterParts reads an after that sectionKey wrote with n parts.
func afterParts(after string, n int) ([][]byte, error) {
	out := make([][]byte, n)
	if after == "" {
		for i := range out {
			out[i] = []byte{}
		}
		return out, nil
	}
	parts := strings.Split(after, ".")
	if len(parts) != n || len(after) > engine.MaxRowKey {
		return nil, badKey()
	}
	for i, p := range parts {
		b, err := hex.DecodeString(p)
		if err != nil {
			return nil, badKey()
		}
		out[i] = b
	}
	return out, nil
}

func badKey() error {
	return &engine.Error{Code: engine.CodeNotFound, Message: "the page's key is not one this driver wrote", Position: -1}
}

func notOffered(section engine.Feature) error {
	return &engine.Error{Code: engine.CodeNotSupported, Message: bound("this object has no section " + string(section)), Position: -1}
}

// object is what the structure reads found of an object by its name.
type object struct {
	kind engine.Kind
	// tableType is TABLES.TABLE_TYPE, "" for a routine.
	tableType string
}

// find finds an object by its name in its database: a function or procedure
// among the routines, anything else among the tables.
func (s *session) find(ctx context.Context, p *pinned, ref engine.Ref) (object, error) {
	var o object
	if len(ref.Path) != 1 {
		return o, notFound("%s is not inside a database", ref.Name)
	}
	db := ref.Path[0]
	if ref.Kind == engine.KindFunction || ref.Kind == engine.KindProcedure {
		var one int
		found, err := p.read(ctx, `SELECT 1 FROM information_schema.ROUTINES
			WHERE `+sameName("ROUTINE_SCHEMA")+` AND `+sameName("ROUTINE_NAME")+` AND ROUTINE_TYPE = ?`,
			[]any{db, db, ref.Name, ref.Name, strings.ToUpper(string(ref.Kind))}, &one)
		if err == nil && !found {
			err = notFound("there is no "+string(ref.Kind)+" %s", ref.Name)
		}
		o.kind = ref.Kind
		return o, err
	}
	found, err := p.read(ctx, `SELECT TABLE_TYPE FROM information_schema.TABLES
		WHERE `+sameName("TABLE_SCHEMA")+` AND `+sameName("TABLE_NAME"), []any{db, db, ref.Name, ref.Name}, &o.tableType)
	if err == nil && !found {
		err = notFound("there is no table, view or sequence %s", ref.Name)
	}
	o.kind = kindOf(o.tableType)
	return o, err
}

// Kinds counts what List answers at the place, kind by kind, with the same
// conditions; in a database every kind of the engine is answered, those
// without objects with 0. Counting the tables reads each table's definition
// file but no table (66 ms for 5,000 tables on the lab, §13).
func (s *session) Kinds(ctx context.Context, parent engine.Path) ([]engine.KindCount, error) {
	// The sign-in's list of databases (listed.go).
	if err := s.settings.listed.CheckPath(parent); err != nil {
		return nil, err
	}
	ctx, done := s.bind(ctx)
	defer done()
	if len(parent) > 1 {
		return nil, notFound("there is no container inside the database %s", parent[0])
	}
	var out []engine.KindCount
	err := s.withConn(ctx, func(p *pinned) error {
		var n int64
		if len(parent) == 0 {
			only, onlyArgs := s.listedOnly("SCHEMA_NAME")
			_, err := p.read(ctx, `SELECT COUNT(*) FROM information_schema.SCHEMATA WHERE SCHEMA_NAME NOT IN (?, ?, ?, ?)`+only,
				append(append([]any(nil), systemSchemas...), onlyArgs...), &n)
			out = []engine.KindCount{{Kind: engine.KindDatabase, Count: n}}
			return err
		}
		var one int
		exists, err := p.read(ctx, "SELECT 1 FROM information_schema.SCHEMATA WHERE "+sameName("SCHEMA_NAME"),
			[]any{parent[0], parent[0]}, &one)
		if err != nil {
			return err
		}
		if !exists {
			return notFound("there is no database %s", parent[0])
		}
		var counts map[engine.Kind]int64
		// A table another session holds an exclusive lock on is still
		// counted, by its type, after the wait for its lock: the server
		// answers its row with the error as its comment (run on the lab,
		// eachRead). So here the warning is not a refusal, and the
		// statement is read without eachRead's look at the warnings.
		count := func() error {
			counts = make(map[engine.Kind]int64)
			return p.s.readWrap(p.each(ctx, p.s.structured(`SELECT TABLE_TYPE, COUNT(*) FROM information_schema.TABLES
			WHERE `+sameName("TABLE_SCHEMA")+` GROUP BY TABLE_TYPE`), []any{parent[0], parent[0]},
				func(rows *sql.Rows) error {
					var t string
					if err := rows.Scan(&t, &n); err != nil {
						return err
					}
					counts[kindOf(t)] += n
					return nil
				}))
		}
		err = count()
		if engine.CodeOf(err) == engine.CodeLocked {
			// The count fails with the error 1205 itself only as the other
			// session's lock ends: a wait for a metadata lock past
			// lock_wait_timeout is that error ("Metadata Locking"), and this
			// read waits for a locked table twice, each up to the limit
			// (lockWait). When both waits end in the limit the error is
			// turned into the warning above; when the first does and the
			// second is granted, because the other statement ended within
			// it, the statement fails with the first wait's error though it
			// holds the lock (run on the lab's 11.8.9 against CREATE TABLE
			// ... SELECT, the end chosen by the test: the release within the
			// first wait answers the count, within the second the error,
			// after both the warning; TestTheGroupsAnswerAsALockEnds). The
			// lock it waited for is then free, so the count is asked once
			// more: it answers at once, or, under a new lock, with the
			// warning; a second error is answered as it is.
			err = count()
		}
		if err != nil {
			return err
		}
		err = p.eachRead(ctx, `SELECT ROUTINE_TYPE, COUNT(*) FROM information_schema.ROUTINES
			WHERE `+sameName("ROUTINE_SCHEMA")+` AND ROUTINE_TYPE IN ('FUNCTION', 'PROCEDURE') GROUP BY ROUTINE_TYPE`,
			[]any{parent[0], parent[0]},
			func(rows *sql.Rows) error {
				var t string
				if err := rows.Scan(&t, &n); err != nil {
					return err
				}
				counts[engine.Kind(strings.ToLower(t))] += n
				return nil
			})
		out = []engine.KindCount{{Kind: engine.KindTable, Count: counts[engine.KindTable]},
			{Kind: engine.KindView, Count: counts[engine.KindView]}, {Kind: engine.KindSequence, Count: counts[engine.KindSequence]},
			{Kind: engine.KindFunction, Count: counts[engine.KindFunction]}, {Kind: engine.KindProcedure, Count: counts[engine.KindProcedure]}}
		return err
	})
	if err != nil {
		return nil, err
	}
	return out, nil
}

// sectionsOf returns the sections the driver declares for a kind and the
// session offers, in the driver's order.
func (s *session) sectionsOf(kind engine.Kind) []engine.Feature {
	var out []engine.Feature
	for _, sec := range (Driver{}).Sections() {
		for _, k := range sec.Kinds {
			if k == kind && s.features.Has(sec.ID) {
				out = append(out, sec.ID)
			}
		}
	}
	return out
}

// Outline counts the indexes, the foreign keys and the checks of one table,
// each a lookup of that table (under 1 ms on the lab with 5,000 tables, §13).
// The keys of other tables that point at it are not counted: a condition on
// REFERENCED_TABLE_NAME is no lookup key, and the server opens every table of
// the database to answer it (214 ms with 5,000 tables).
func (s *session) Outline(ctx context.Context, obj engine.Ref) (engine.Outline, error) {
	// The sign-in's list of databases (listed.go).
	if err := s.settings.listed.CheckRef(obj); err != nil {
		return engine.Outline{}, err
	}
	ctx, done := s.bind(ctx)
	defer done()
	out := engine.Outline{Parts: []engine.OutlinePart{}}
	err := s.withConn(ctx, func(p *pinned) error {
		o, err := s.find(ctx, p, obj)
		if err != nil {
			return err
		}
		sections := s.sectionsOf(o.kind)
		if len(sections) == 0 {
			return nil
		}
		db, t := obj.Path[0], obj.Name
		args := []any{db, db, t, t}
		counts := make(map[engine.Feature]int64)
		for _, q := range []struct {
			id   engine.Feature
			text string
		}{
			{engine.StructureIndexes, `SELECT COUNT(DISTINCT INDEX_NAME) FROM information_schema.STATISTICS
				WHERE ` + sameName("TABLE_SCHEMA") + ` AND ` + sameName("TABLE_NAME")},
			{engine.StructureForeignKeys, `SELECT COUNT(*) FROM information_schema.REFERENTIAL_CONSTRAINTS
				WHERE ` + sameName("CONSTRAINT_SCHEMA") + ` AND ` + sameName("TABLE_NAME")},
			{engine.StructureChecks, `SELECT COUNT(*) FROM information_schema.CHECK_CONSTRAINTS
				WHERE ` + sameName("CONSTRAINT_SCHEMA") + ` AND ` + sameName("TABLE_NAME")},
		} {
			if !s.features.Has(q.id) {
				continue
			}
			var n int64
			if _, err := p.read(ctx, q.text, args, &n); err != nil {
				return err
			}
			counts[q.id] = n
		}
		for _, id := range sections {
			part := engine.OutlinePart{Section: id}
			if n, ok := counts[id]; ok {
				part.Count = &n
			}
			out.Parts = append(out.Parts, part)
		}
		return nil
	})
	if err != nil {
		return engine.Outline{}, err
	}
	return out, nil
}

// Facts reads a table's, a view's or a sequence's row of TABLES ("Information
// Schema TABLES Table"), or a routine's of ROUTINES. TABLE_ROWS is the storage
// engine's figure, an estimate on InnoDB; DATA_LENGTH and INDEX_LENGTH its
// sizes; the times are read as instants (UNIX_TIMESTAMP, in the connection's
// time zone, "UNIX_TIMESTAMP"). The engine keeps no owner of an object: a view
// or a routine has a definer, the account it runs as.
func (s *session) Facts(ctx context.Context, obj engine.Ref) ([]engine.Fact, error) {
	// The sign-in's list of databases (listed.go).
	if err := s.settings.listed.CheckRef(obj); err != nil {
		return nil, err
	}
	ctx, done := s.bind(ctx)
	defer done()
	var out []engine.Fact
	add := func(key string, kind engine.CellKind, value engine.Cell, heading bool) {
		f := engine.Fact{Key: key, Kind: kind, Value: value, Heading: heading}
		if strings.HasPrefix(key, ID+":") {
			f.Title = engine.Text(strings.Replace(key, ":", ".fact.", 1))
		}
		out = append(out, f)
	}
	addTime := func(key string, t sql.NullFloat64) {
		if t.Valid && t.Float64 > 0 {
			sec := int64(t.Float64)
			add(key, engine.CellTime, engine.TimeCell(time.Unix(sec, int64((t.Float64-float64(sec))*1e9)).UTC()), false)
		}
	}
	err := s.withConn(ctx, func(p *pinned) error {
		o, err := s.find(ctx, p, obj)
		if err != nil {
			return err
		}
		db, name := obj.Path[0], obj.Name
		if o.tableType == "" {
			var (
				comment, definer, security string
				created, altered           sql.NullFloat64
			)
			_, err := p.read(ctx, `SELECT LEFT(ROUTINE_COMMENT, `+cellCut+`), DEFINER, SECURITY_TYPE,
					UNIX_TIMESTAMP(CREATED), UNIX_TIMESTAMP(LAST_ALTERED)
				FROM information_schema.ROUTINES
				WHERE `+sameName("ROUTINE_SCHEMA")+` AND `+sameName("ROUTINE_NAME")+` AND ROUTINE_TYPE = ?`,
				[]any{db, db, name, name, strings.ToUpper(string(o.kind))}, &comment, &definer, &security, &created, &altered)
			if err != nil {
				return err
			}
			if comment != "" {
				add("comment", engine.CellText, engine.TextCell(comment), false)
			}
			add(ID+":definer", engine.CellText, engine.TextCell(definer), true)
			add(ID+":security", engine.CellText, engine.TextCell(security), false)
			addTime("created", created)
			addTime("updated", altered)
			return nil
		}
		var (
			engineName, rowFormat, collation sql.NullString
			comment                          sql.NullString
			rows, data, index, next          sql.NullInt64
			created, updated                 sql.NullFloat64
		)
		_, err = p.read(ctx, `SELECT ENGINE, ROW_FORMAT, TABLE_ROWS, DATA_LENGTH, INDEX_LENGTH, AUTO_INCREMENT,
				UNIX_TIMESTAMP(CREATE_TIME), UNIX_TIMESTAMP(UPDATE_TIME), TABLE_COLLATION, LEFT(TABLE_COMMENT, `+cellCut+`)
			FROM information_schema.TABLES
			WHERE `+sameName("TABLE_SCHEMA")+` AND `+sameName("TABLE_NAME"), []any{db, db, name, name},
			&engineName, &rowFormat, &rows, &data, &index, &next, &created, &updated, &collation, &comment)
		if err != nil {
			return err
		}
		if o.kind == engine.KindView {
			// A view's TABLE_COMMENT is the word VIEW, and it has no
			// storage of its own.
			var definer, security string
			if _, err := p.read(ctx, `SELECT DEFINER, SECURITY_TYPE FROM information_schema.VIEWS
				WHERE `+sameName("TABLE_SCHEMA")+` AND `+sameName("TABLE_NAME"), []any{db, db, name, name}, &definer, &security); err != nil {
				return err
			}
			add(ID+":definer", engine.CellText, engine.TextCell(definer), true)
			add(ID+":security", engine.CellText, engine.TextCell(security), false)
			return nil
		}
		if comment.String != "" {
			add("comment", engine.CellText, engine.TextCell(comment.String), false)
		}
		if engineName.Valid {
			add(ID+":engine", engine.CellText, engine.TextCell(engineName.String), true)
		}
		if rows.Valid && o.kind == engine.KindTable {
			add("rows_estimate", engine.CellNumber, engine.NumberCell(rows.Int64), true)
		}
		if data.Valid {
			add("table_bytes", engine.CellBytes, engine.NumberCell(data.Int64), true)
		}
		if index.Valid {
			add("index_bytes", engine.CellBytes, engine.NumberCell(index.Int64), false)
		}
		if data.Valid && index.Valid {
			add("total_bytes", engine.CellBytes, engine.NumberCell(data.Int64+index.Int64), true)
		}
		if collation.Valid {
			add(ID+":collation", engine.CellText, engine.TextCell(collation.String), true)
		}
		if rowFormat.Valid {
			add(ID+":row_format", engine.CellText, engine.TextCell(rowFormat.String), false)
		}
		if next.Valid {
			add(ID+":auto_increment", engine.CellNumber, engine.NumberCell(next.Int64), false)
		}
		addTime("created", created)
		addTime("updated", updated)
		return nil
	})
	if err != nil {
		return nil, err
	}
	return out, nil
}

// action reads REFERENTIAL_CONSTRAINTS.UPDATE_RULE and DELETE_RULE: CASCADE,
// SET NULL, SET DEFAULT, RESTRICT, NO ACTION.
func action(rule string) engine.Cell {
	switch strings.ToUpper(rule) {
	case "CASCADE":
		return engine.WordCell("cascade")
	case "SET NULL":
		return engine.WordCell("set_null")
	case "SET DEFAULT":
		return engine.WordCell("set_default")
	case "RESTRICT":
		return engine.WordCell("restrict")
	case "NO ACTION":
		return engine.WordCell("no_action")
	}
	return engine.NullCell()
}

// grouped collects consecutive rows of one key into one row of a page.
type grouped struct {
	page  *engine.SectionPage
	key   string
	row   *engine.SectionRow
	full  bool
	count int
}

// next starts the row of key, closing the one before; it reports whether the
// row is taken (the page is not full).
func (g *grouped) next(key string, start func() engine.SectionRow) (*engine.SectionRow, bool) {
	if g.full {
		return nil, false
	}
	if g.row != nil && g.key == key {
		return g.row, true
	}
	if !g.close() {
		return nil, false
	}
	if g.count == sectionPage {
		g.page.More, g.full = true, true
		return nil, false
	}
	r := start()
	g.key, g.row = key, &r
	return g.row, true
}

// close adds the open row to the page.
func (g *grouped) close() bool {
	if g.row == nil {
		return true
	}
	r := *g.row
	g.row = nil
	g.count++
	if !g.page.Add(r) {
		g.full = true
		return false
	}
	return true
}

// appendName adds a name to a names cell; once the cell is cut, it stays as
// it is, so that a list never skips a name.
func appendName(c engine.Cell, name string) engine.Cell {
	if c.NamesCut {
		return c
	}
	return engine.NamesCell(append(c.Names, name))
}

// Section reads one page of a section of a table, in the order of its key.
func (s *session) Section(ctx context.Context, obj engine.Ref, section engine.Feature, after string) (engine.SectionPage, error) {
	// The sign-in's list of databases (listed.go).
	if err := s.settings.listed.CheckRef(obj); err != nil {
		return engine.SectionPage{}, err
	}
	ctx, done := s.bind(ctx)
	defer done()
	var page engine.SectionPage
	if !s.features.Has(section) {
		return page, notOffered(section)
	}
	parts := 1
	if section == engine.StructureReferencing {
		parts = 2
	}
	keys, err := afterParts(after, parts)
	if err != nil {
		return page, err
	}
	err = s.withConn(ctx, func(p *pinned) error {
		o, err := s.find(ctx, p, obj)
		if err != nil {
			return err
		}
		found := false
		for _, id := range s.sectionsOf(o.kind) {
			found = found || id == section
		}
		if !found {
			return notOffered(section)
		}
		db, t := obj.Path[0], obj.Name
		g := &grouped{page: &page}
		rowsLimit := strconv.Itoa((sectionPage + 1) * maxParts)
		switch section {
		case engine.StructureIndexes:
			// "Information Schema STATISTICS Table": one row per column of
			// each index, in SEQ_IN_INDEX order; SUB_PART is the length of a
			// prefix index's part; IGNORED is MariaDB's ("Ignored Indexes").
			ignored := "'NO'"
			if s.mariadb {
				ignored = "IGNORED"
			}
			err = p.eachRead(ctx, `SELECT INDEX_NAME, NON_UNIQUE, INDEX_TYPE, COLUMN_NAME, SUB_PART, `+ignored+`,
					LEFT(INDEX_COMMENT, `+cellCut+`)
				FROM information_schema.STATISTICS
				WHERE `+sameName("TABLE_SCHEMA")+` AND `+sameName("TABLE_NAME")+` AND `+nameKey("INDEX_NAME")+` > ?
				ORDER BY `+nameKey("INDEX_NAME")+`, SEQ_IN_INDEX LIMIT `+rowsLimit, []any{db, db, t, t, keys[0]},
				func(rows *sql.Rows) error {
					var (
						name, method, ignore, comment string
						nonUnique                     int
						col                           sql.NullString
						sub                           sql.NullInt64
					)
					if err := rows.Scan(&name, &nonUnique, &method, &col, &sub, &ignore, &comment); err != nil {
						return err
					}
					r, ok := g.next(sectionKey(name), func() engine.SectionRow {
						kind := "index"
						switch {
						case name == "PRIMARY":
							kind = "primary"
						case nonUnique == 0:
							kind = "unique"
						}
						cells := map[string]engine.Cell{"name": engine.TextCell(name), "kind": engine.WordCell(kind),
							"columns": engine.NamesCell(nil), colPrefix: engine.NamesCell(nil), "method": engine.TextCell(method),
							colIgnored: engine.FlagCell(strings.EqualFold(ignore, "YES")), "comment": engine.TextCell(comment)}
						return engine.SectionRow{Key: sectionKey(name), Cells: cells}
					})
					if !ok {
						return nil
					}
					r.Cells["columns"] = appendName(r.Cells["columns"], col.String)
					if sub.Valid {
						r.Cells[colPrefix] = appendName(r.Cells[colPrefix], col.String+"("+strconv.FormatInt(sub.Int64, 10)+")")
					}
					return nil
				})
		case engine.StructureForeignKeys:
			// "Information Schema REFERENTIAL_CONSTRAINTS Table" and
			// "KEY_COLUMN_USAGE Table": a key's columns, in ORDINAL_POSITION
			// order, each with the column it points at.
			err = p.eachRead(ctx, `SELECT r.CONSTRAINT_NAME, r.UNIQUE_CONSTRAINT_SCHEMA, r.REFERENCED_TABLE_NAME,
					r.UPDATE_RULE, r.DELETE_RULE, r.MATCH_OPTION, k.COLUMN_NAME, k.REFERENCED_COLUMN_NAME
				FROM information_schema.REFERENTIAL_CONSTRAINTS r
				JOIN information_schema.KEY_COLUMN_USAGE k ON k.CONSTRAINT_SCHEMA = r.CONSTRAINT_SCHEMA
				     AND k.TABLE_NAME = r.TABLE_NAME AND k.CONSTRAINT_NAME = r.CONSTRAINT_NAME
				WHERE `+sameName("r.CONSTRAINT_SCHEMA")+` AND `+sameName("r.TABLE_NAME")+` AND `+nameKey("r.CONSTRAINT_NAME")+` > ?
				ORDER BY `+nameKey("r.CONSTRAINT_NAME")+`, k.ORDINAL_POSITION LIMIT `+rowsLimit, []any{db, db, t, t, keys[0]},
				func(rows *sql.Rows) error {
					var name, schema, table, upd, del, matched, col, target string
					if err := rows.Scan(&name, &schema, &table, &upd, &del, &matched, &col, &target); err != nil {
						return err
					}
					r, ok := g.next(sectionKey(name), func() engine.SectionRow {
						return engine.SectionRow{Key: sectionKey(name), Cells: map[string]engine.Cell{
							"name": engine.TextCell(name), "columns": engine.NamesCell(nil),
							"target":         engine.RefCell(engine.Ref{Path: engine.Path{schema}, Kind: engine.KindTable, Name: table}),
							"target_columns": engine.NamesCell(nil), "on_update": action(upd), "on_delete": action(del),
							colMatch: engine.TextCell(matched)}}
					})
					if !ok {
						return nil
					}
					r.Cells["columns"] = appendName(r.Cells["columns"], col)
					r.Cells["target_columns"] = appendName(r.Cells["target_columns"], target)
					return nil
				})
		case engine.StructureReferencing:
			// The keys of the same database's tables whose
			// REFERENCED_TABLE_NAME is this table; the server opens every
			// table of the database to answer (214 ms with 5,000 tables, §13).
			err = p.eachRead(ctx, `SELECT r.TABLE_NAME, r.CONSTRAINT_NAME, r.UPDATE_RULE, r.DELETE_RULE,
					k.COLUMN_NAME, k.REFERENCED_COLUMN_NAME
				FROM information_schema.REFERENTIAL_CONSTRAINTS r
				JOIN information_schema.KEY_COLUMN_USAGE k ON k.CONSTRAINT_SCHEMA = r.CONSTRAINT_SCHEMA
				     AND k.TABLE_NAME = r.TABLE_NAME AND k.CONSTRAINT_NAME = r.CONSTRAINT_NAME
				WHERE `+sameName("r.CONSTRAINT_SCHEMA")+` AND `+sameName("r.UNIQUE_CONSTRAINT_SCHEMA")+`
				  AND `+sameName("r.REFERENCED_TABLE_NAME")+`
				  AND (`+nameKey("r.TABLE_NAME")+` > ? OR (`+nameKey("r.TABLE_NAME")+` = ? AND `+nameKey("r.CONSTRAINT_NAME")+` > ?))
				ORDER BY `+nameKey("r.TABLE_NAME")+`, `+nameKey("r.CONSTRAINT_NAME")+`, k.ORDINAL_POSITION LIMIT `+rowsLimit,
				[]any{db, db, db, db, t, t, keys[0], keys[0], keys[1]},
				func(rows *sql.Rows) error {
					var table, name, upd, del, col, target string
					if err := rows.Scan(&table, &name, &upd, &del, &col, &target); err != nil {
						return err
					}
					key := sectionKey(table, name)
					r, ok := g.next(key, func() engine.SectionRow {
						return engine.SectionRow{Key: key, Cells: map[string]engine.Cell{
							"name":    engine.TextCell(name),
							"source":  engine.RefCell(engine.Ref{Path: engine.Path{db}, Kind: engine.KindTable, Name: table}),
							"columns": engine.NamesCell(nil), "target_columns": engine.NamesCell(nil),
							"on_update": action(upd), "on_delete": action(del)}}
					})
					if !ok {
						return nil
					}
					r.Cells["columns"] = appendName(r.Cells["columns"], col)
					r.Cells["target_columns"] = appendName(r.Cells["target_columns"], target)
					return nil
				})
		case engine.StructureChecks:
			// "Information Schema CHECK_CONSTRAINTS Table": LEVEL is Column
			// for a constraint written with its column, which then bears
			// the column's name ("CONSTRAINT"), and Table otherwise; the
			// catalogue does not say which columns a table's check reads.
			err = p.eachRead(ctx, `SELECT CONSTRAINT_NAME, LEVEL, LEFT(CHECK_CLAUSE, `+cellCut+`)
				FROM information_schema.CHECK_CONSTRAINTS
				WHERE `+sameName("CONSTRAINT_SCHEMA")+` AND `+sameName("TABLE_NAME")+` AND `+nameKey("CONSTRAINT_NAME")+` > ?
				ORDER BY `+nameKey("CONSTRAINT_NAME")+` LIMIT `+strconv.Itoa(sectionPage+1), []any{db, db, t, t, keys[0]},
				func(rows *sql.Rows) error {
					var name, level, clause string
					if err := rows.Scan(&name, &level, &clause); err != nil {
						return err
					}
					g.next(sectionKey(name), func() engine.SectionRow {
						columns := engine.NullCell()
						if strings.EqualFold(level, "Column") {
							columns = engine.NamesCell([]string{name})
						}
						return engine.SectionRow{Key: sectionKey(name), Cells: map[string]engine.Cell{
							"name": engine.TextCell(name), "expression": engine.TextCell(clause), "columns": columns,
							colLevel: engine.TextCell(level)}}
					})
					return nil
				})
		default:
			return notOffered(section)
		}
		if err != nil {
			return err
		}
		g.close()
		return nil
	})
	if err != nil {
		return engine.SectionPage{}, err
	}
	return page, nil
}
