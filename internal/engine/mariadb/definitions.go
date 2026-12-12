package mariadb

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"database/sql/driver"
	"encoding/hex"
	"slices"
	"strconv"
	"strings"
	"sync/atomic"
	"time"

	"github.com/CelikBros/celikdbmanager/internal/engine"
)

// This file makes, replaces, renames and drops the objects whose definition is
// a text: views, stored functions, stored procedures, triggers and events
// (engine.Definitions). On MariaDB only, as the other changes are: every
// statement carries MariaDB's SET STATEMENT, and no MySQL server was run.
// From the documentation of MariaDB 11.8:
//
//   - Every kind is replaced in place by CREATE OR REPLACE ("CREATE VIEW",
//     "CREATE PROCEDURE", "CREATE FUNCTION", "CREATE TRIGGER", "CREATE EVENT").
//     The object is made anew from the statement: its definer becomes the
//     account the statement names, or the one that runs it, and SQL SECURITY,
//     the comment and every other characteristic become what the statement
//     says (classify.go's create, checked on the lab's 11.8). For a stored
//     routine OR REPLACE "acts as a shortcut for DROP PROCEDURE IF EXISTS ...;
//     CREATE PROCEDURE ..., with the exception that any existing privileges
//     for the procedure are not dropped" ("CREATE PROCEDURE"); the plan does
//     not claim it is whole or nothing.
//   - A view is renamed by RENAME TABLE ("RENAME TABLE": a view may be renamed
//     within its database), an event by ALTER EVENT ... RENAME TO ("ALTER
//     EVENT"). A stored routine and a trigger have no rename.
//   - Every drop is DROP <kind> without IF EXISTS. The server does not check
//     what uses the object ("DROP VIEW": "RESTRICT and CASCADE ... are
//     ignored"; a routine or a view that uses the object fails when it next
//     runs): nothing refuses a drop that others depend on, and the plan says
//     so.
//   - Each statement commits at once ("Implicit commits"): there is no
//     transaction around a change of a definition.
//
// The texts are read from the server's own statements: SHOW CREATE VIEW,
// SHOW CREATE PROCEDURE, SHOW CREATE FUNCTION, SHOW CREATE TRIGGER and SHOW
// CREATE EVENT, each of which "shows the CREATE statement that creates the
// given" object; the driver writes OR REPLACE after CREATE, so that the text
// replaces in place.
//
// The person's text is sent after USE of the container, so that a name
// without a database is the container's ("USE": "the default database for
// subsequent statements"), as SET STATEMENT lock_wait_timeout, max_statement_time
// FOR <text>: the text byte for byte, under the bounds of a structure change.
// No sql_mode is set: a stored routine, a trigger and an event keep the
// sql_mode of the connection that makes them ("CREATE PROCEDURE": "MariaDB
// stores the sql_mode system variable setting that is in effect at the time a
// routine is created"), and that is the person's. The connection is closed
// after a run that used USE: the pool's connections have no default database.

var _ engine.Definitions = (*session)(nil)

// KindEvent is a task the server's event scheduler runs at its times.
const KindEvent engine.Kind = ID + ":event"

// The driver's notes of a definition and of its changes (deftexts.go).
const (
	noteDefCommits       engine.Text = ID + ".definition.note.commits"
	noteDefViewReplace   engine.Text = ID + ".definition.note.view_replace"
	noteDefRoutine       engine.Text = ID + ".definition.note.routine_replace"
	noteDefNotWhole      engine.Text = ID + ".definition.note.not_whole"
	noteDefTrigger       engine.Text = ID + ".definition.note.trigger_replace"
	noteDefEvent         engine.Text = ID + ".definition.note.event_replace"
	noteDefSQLMode       engine.Text = ID + ".definition.note.sql_mode"
	noteDefTimeZone      engine.Text = ID + ".definition.note.time_zone"
	noteDefRunsAs        engine.Text = ID + ".definition.note.runs_as"
	noteDefRunsAsText    engine.Text = ID + ".definition.note.runs_as_text"
	noteDefInPlace       engine.Text = ID + ".definition.note.in_place"
	noteDefUse           engine.Text = ID + ".definition.note.use"
	noteDefRenameView    engine.Text = ID + ".definition.note.rename_view"
	noteDefRenameEvent   engine.Text = ID + ".definition.note.rename_event"
	noteDefDrop          engine.Text = ID + ".definition.note.drop"
	noteDefSchedulerOff  engine.Text = ID + ".definition.note.scheduler_off"
	noteDefEventRuns     engine.Text = ID + ".definition.note.event_runs"
	noteDefDefinerChange engine.Text = ID + ".definition.note.definer_change"
)

// defKinds are the words of each kind after CREATE [OR REPLACE] and its
// clauses, and what DROP writes.
var defKinds = map[engine.Kind]string{
	engine.KindView: "VIEW", engine.KindFunction: "FUNCTION", engine.KindProcedure: "PROCEDURE",
	engine.KindTrigger: "TRIGGER", KindEvent: "EVENT",
}

// definitionKinds lists the kinds a database takes, each with a starting
// text written with the database's name.
func definitionKinds(db string) []engine.DefinitionKind {
	q := quote(db)
	return []engine.DefinitionKind{
		{Kind: engine.KindView, Word: "VIEW", Replace: true, Rename: true,
			Start: "CREATE VIEW " + q + ".`new_view` AS\n    SELECT 1 AS one"},
		{Kind: engine.KindFunction, Word: "FUNCTION", Replace: true,
			Start: "CREATE FUNCTION " + q + ".`new_function`(a INT)\n    RETURNS INT\n    DETERMINISTIC\n    RETURN a + 1"},
		{Kind: engine.KindProcedure, Word: "PROCEDURE", Replace: true,
			Start: "CREATE PROCEDURE " + q + ".`new_procedure`()\nBEGIN\n    SELECT 1;\nEND"},
		{Kind: engine.KindTrigger, Word: "TRIGGER", Replace: true, OnTable: true,
			Start: "CREATE TRIGGER " + q + ".`new_trigger`\n    BEFORE INSERT ON " + q + ".`table_name`\n    FOR EACH ROW\n" +
				"    SET NEW.`column_name` = NEW.`column_name`"},
		{Kind: KindEvent, Word: "EVENT", Replace: true, Rename: true,
			Start: "CREATE EVENT " + q + ".`new_event`\n    ON SCHEDULE EVERY 1 DAY\n    DISABLE\n    DO SELECT 1"},
	}
}

// kindsIn lists the kinds of a database that exists and is not one of the
// server's own (systemSchemas, which the tree leaves out).
func (s *session) kindsIn(ctx context.Context, p *pinned, db string) ([]engine.DefinitionKind, error) {
	ok, err := s.schemaExists(ctx, p, db)
	if err != nil {
		return nil, err
	}
	if !ok || slices.Contains(systemSchemas, any(strings.ToLower(db))) {
		return nil, notFound("there is no database %s the tool makes definitions in", db)
	}
	return definitionKinds(db), nil
}

func (s *session) DefinitionKinds(ctx context.Context, container engine.Path) ([]engine.DefinitionKind, error) {
	ctx, done := s.bind(ctx)
	defer done()
	// The sign-in's list of databases (listed.go).
	if err := s.settings.listed.CheckPath(container); err != nil {
		return nil, err
	}
	if !s.mariadb {
		return nil, errNoDefinitions
	}
	if len(container) != 1 {
		return nil, notFound("%s is not a database", strings.Join(container, "."))
	}
	var out []engine.DefinitionKind
	err := s.withConn(ctx, func(p *pinned) error {
		var err error
		out, err = s.kindsIn(ctx, p, container[0])
		return err
	})
	return out, err
}

var errNoDefinitions = &engine.Error{Code: engine.CodeNotSupported, Position: -1,
	Message: "this driver changes definitions on MariaDB only"}

// defRead is a definition as read, with what a plan needs of it.
type defRead struct {
	def engine.Definition
	// sqlMode and timeZone are the routine's, trigger's or event's own, as
	// stored with it ("" for a view or for none).
	sqlMode, timeZone string
}

// connState is what of the connection a plan of a definition depends on.
type connState struct {
	m                       mode
	sqlMode, timeZone, user string
	scheduler               string
}

// stateIn asks the connection how it reads a text (tableMode), its sql_mode,
// time zone and account, and the event scheduler's state ("Server System
// Variables", "CURRENT_USER").
func (s *session) stateIn(ctx context.Context, p *pinned) (connState, error) {
	var st connState
	var charset string
	if _, err := p.one(ctx, "SELECT @@SESSION.sql_mode, @@SESSION.character_set_client, @@SESSION.time_zone, CURRENT_USER(), @@GLOBAL.event_scheduler",
		nil, &st.sqlMode, &charset, &st.timeZone, &st.user, &st.scheduler); err != nil {
		return st, err
	}
	m, err := writingMode(st.sqlMode, charset)
	st.m = m
	return st, err
}

func digest(parts ...string) string {
	h := sha256.New()
	for _, p := range parts {
		h.Write([]byte(strconv.Itoa(len(p))))
		h.Write([]byte{':'})
		h.Write([]byte(p))
	}
	return hex.EncodeToString(h.Sum(nil))
}

var errDefinitionTooLong = &engine.Error{Code: engine.CodeNotSupported, Position: -1,
	Message: "the definition is longer than " + strconv.Itoa(engine.MaxDefinitionText) + " bytes, and is not changed here"}

var errDefinitionHidden = &engine.Error{Code: engine.CodeDenied, Position: -1,
	Message: "the server does not show this object's text to this account"}

// orReplace writes OR REPLACE after the CREATE a SHOW CREATE begins with.
func orReplace(text string) string {
	if strings.HasPrefix(text, "CREATE OR REPLACE ") || !strings.HasPrefix(text, "CREATE ") {
		return text
	}
	return "CREATE OR REPLACE " + strings.TrimPrefix(text, "CREATE ")
}

// defIn reads an object's definition on p; CodeNotFound when there is none.
func (s *session) defIn(ctx context.Context, p *pinned, ref engine.DefinitionRef, st connState) (defRead, error) {
	var out defRead
	db := ref.Path[0]
	out.def.Object = ref
	out.def.Object.Path = slices.Clone(ref.Path)
	name := quote(db) + "." + quote(ref.Name)
	var (
		row   []sql.NullString
		text  sql.NullString
		found bool
	)
	// Each SHOW CREATE runs under the bounds of a structure read (structured):
	// it opens the object and waits for its metadata lock ("Metadata
	// Locking"). Each answers one row whose columns are named in its page;
	// the text is the column named below, the others are kept for the mark.
	show := func(statement string, textColumn int) error {
		return p.each(ctx, s.structured(statement), nil, func(rows *sql.Rows) error {
			cols, err := rows.Columns()
			if err != nil {
				return err
			}
			row = make([]sql.NullString, len(cols))
			dest := make([]any, len(cols))
			for i := range row {
				dest[i] = &row[i]
			}
			if err := rows.Scan(dest...); err != nil {
				return err
			}
			if textColumn < len(row) {
				text = row[textColumn]
			}
			found = true
			return nil
		})
	}
	var err error
	switch ref.Kind {
	case engine.KindView:
		// SHOW CREATE VIEW: View, Create View, character_set_client,
		// collation_connection.
		err = show("SHOW CREATE VIEW "+name, 1)
	case engine.KindProcedure, engine.KindFunction:
		// SHOW CREATE PROCEDURE and FUNCTION: Procedure (Function),
		// sql_mode, Create Procedure (Create Function),
		// character_set_client, collation_connection, Database Collation.
		// The text is NULL for an account that may not see it ("SHOW
		// CREATE PROCEDURE").
		err = show("SHOW CREATE "+defKinds[ref.Kind]+" "+name, 2)
		if found && len(row) > 1 {
			out.sqlMode = row[1].String
		}
	case engine.KindTrigger:
		// SHOW CREATE TRIGGER: Trigger, sql_mode, SQL Original Statement,
		// character_set_client, collation_connection, Database Collation,
		// Created. The table is read from TRIGGERS, which names it.
		var table string
		ok, err := p.one(ctx, s.structured("SELECT EVENT_OBJECT_TABLE FROM information_schema.TRIGGERS WHERE "+sameName("TRIGGER_SCHEMA")+
			" AND "+sameName("TRIGGER_NAME")), []any{db, db, ref.Name, ref.Name}, &table)
		if err != nil {
			return out, s.readWrap(err)
		}
		if !ok || table != ref.Table {
			return out, notFound("there is no trigger %s on that table", ref.Name)
		}
		err = show("SHOW CREATE TRIGGER "+name, 2)
		if found && len(row) > 1 {
			out.sqlMode = row[1].String
		}
	case KindEvent:
		// SHOW CREATE EVENT: Event, sql_mode, time_zone, Create Event,
		// character_set_client, collation_connection, Database Collation.
		err = show("SHOW CREATE EVENT "+name, 3)
		if found && len(row) > 2 {
			out.sqlMode, out.timeZone = row[1].String, row[2].String
		}
	default:
		return out, &engine.Error{Code: engine.CodeNotSupported, Position: -1, Message: "this kind of object is not defined by a text here"}
	}
	if err != nil {
		if e, ok := err.(*engine.Error); ok && (e.State == "1146" || e.State == "1305" || e.State == "1360" || e.State == "1539") {
			// ER_NO_SUCH_TABLE, ER_SP_DOES_NOT_EXIST, ER_TRG_DOES_NOT_EXIST,
			// ER_EVENT_DOES_NOT_EXIST ("MariaDB Error Code Reference").
			return out, notFound("there is no "+strings.ToLower(defKinds[ref.Kind])+" %s", ref.Name)
		}
		return out, s.readWrap(err)
	}
	if !found {
		return out, notFound("there is no "+strings.ToLower(defKinds[ref.Kind])+" %s", ref.Name)
	}
	if !text.Valid {
		return out, errDefinitionHidden
	}
	out.def.Text = orReplace(text.String)
	if len(out.def.Text) > engine.MaxDefinitionText {
		return out, errDefinitionTooLong
	}
	out.def.InPlace = true
	parts := []string{string(ref.Kind), ref.Table}
	for _, c := range row {
		parts = append(parts, strconv.FormatBool(c.Valid), c.String)
	}
	out.def.Mark = digest(parts...)
	switch ref.Kind {
	case engine.KindView:
		out.def.Notes = []engine.Text{noteDefViewReplace}
	case engine.KindProcedure, engine.KindFunction:
		out.def.Notes = []engine.Text{noteDefRoutine}
	case engine.KindTrigger:
		out.def.Notes = []engine.Text{noteDefTrigger}
	case KindEvent:
		out.def.Notes = []engine.Text{noteDefEvent}
		if out.timeZone != st.timeZone {
			out.def.Notes = append(out.def.Notes, noteDefTimeZone)
		}
	}
	if ref.Kind != engine.KindView && out.sqlMode != st.sqlMode {
		out.def.Notes = append(out.def.Notes, noteDefSQLMode)
	}
	// Whose rights the object runs with, read from its own text as the
	// server writes it (DEFINER=`user`@`host`, always quoted).
	if got, err := readText(out.def.Text, textWant{kind: ref.Kind, db: db, replace: true, m: st.m}); err == nil {
		if who, certain := got.runsAs(out.def.Text, st.user); certain && who != "" {
			out.def.RunsAs = who
			out.def.Notes = append(out.def.Notes, noteDefRunsAs)
		}
	}
	return out, nil
}

func (s *session) Definition(ctx context.Context, ref engine.DefinitionRef) (engine.Definition, error) {
	ctx, done := s.bind(ctx)
	defer done()
	// The sign-in's list of databases (listed.go).
	if err := s.settings.listed.CheckPath(ref.Path); err != nil {
		return engine.Definition{}, err
	}
	if !s.mariadb {
		return engine.Definition{}, errNoDefinitions
	}
	if len(ref.Path) != 1 {
		return engine.Definition{}, notFound("%s is not inside a database", ref.Name)
	}
	var out defRead
	err := s.withConn(ctx, func(p *pinned) error {
		kinds, err := s.kindsIn(ctx, p, ref.Path[0])
		if err != nil {
			return err
		}
		k, ok := engine.FindKind(kinds, ref.Kind)
		if !ok {
			return &engine.Error{Code: engine.CodeNotSupported, Position: -1, Message: "this kind of object is not defined by a text here"}
		}
		if k.OnTable != (ref.Table != "") {
			return &engine.InputError{Field: "object", Index: -1, Message: "names a table where the kind belongs to none, or none where it belongs to one"}
		}
		st, err := s.stateIn(ctx, p)
		if err != nil {
			return err
		}
		out, err = s.defIn(ctx, p, ref, st)
		return err
	})
	return out.def, err
}

// textWant is what a text must make.
type textWant struct {
	kind engine.Kind
	db   string
	// replace: the text must say CREATE OR REPLACE; otherwise it must not.
	replace bool
	m       mode
}

// textRead is what readText found in a text.
type textRead struct {
	// name is the object's name; table is a trigger's table; namePos and
	// tablePos are where they stand in the text.
	name, table       string
	namePos, tablePos int
	// definer is the account of DEFINER = account, as tokens from
	// definer[0] to definer[1] (nil for none); invoker marks SQL SECURITY
	// INVOKER.
	definer []token
	invoker bool
	// disabled marks an event made DISABLE.
	disabled bool
	// effect is the console's class of the statement (classifyText), no
	// better than a change of structure.
	effect engine.Effect
}

// identifier reads the name token t of a text as the server holds it: a word
// as written, a name quoted with backticks (or double quotes under
// ANSI_QUOTES) without its quotes, a doubled quote written once ("Identifier
// Names"). A name longer than maxName characters, empty or ending in a space
// is refused (the server refuses it).
func identifier(text string, base int, t token) (string, error) {
	var name string
	switch t.kind {
	case tokWord:
		name = text[t.start:t.end]
	case tokQuoted:
		name = unquoted(t)
	default:
		return "", engine.TextRefused(base+t.start, "a name was expected here")
	}
	if name == "" || len([]rune(name)) > maxName || strings.HasSuffix(name, " ") {
		return "", engine.TextRefused(base+t.start, "the name is empty, longer than %d characters or ends in a space", maxName)
	}
	return name, nil
}

// objectName reads a name of one or two parts at position i of v (object,
// database.object: "Identifier Qualifiers") and holds it to the container: a
// database named is the container. A name without a database is the
// container's too, because the run sends USE of the container first
// (noteDefUse). Names of databases compare exactly, as the server compares
// them where lower_case_table_names is 0 ("Identifier Case-sensitivity"); on
// a server that folds them, a name written otherwise than the container's is
// refused, which may only refuse more.
func objectName(text string, base int, v view, i int, db string) (name string, pos, end int, err error) {
	if !v.name(i) {
		pos = base + len(text)
		if i < len(v) {
			pos = base + v[i].start
		}
		return "", pos, i, engine.TextRefused(pos, "the object's name was expected here")
	}
	first, err := identifier(text, base, v[i])
	if err != nil {
		return "", base + v[i].start, i, err
	}
	if !v.other(i+1, ".") {
		return first, base + v[i].start, i + 1, nil
	}
	if !v.name(i + 2) {
		return "", base + v[i].start, i, engine.TextRefused(base+v[i+1].start, "the object's name was expected after the point")
	}
	if first != db {
		return "", base + v[i].start, i, engine.TextRefused(base+v[i].start, "the name is in another database than the one asked for")
	}
	name, err = identifier(text, base, v[i+2])
	return name, base + v[i+2].start, i + 3, err
}

// readText reads the person's text of a make or a replace with the console's
// own lexer and classifier (sql.go, classify.go) under the connection's mode
// before anything of it is sent, and refuses, with the place in the text,
// whatever is not exactly one statement that makes an object of the kind
// asked, named in the database asked: the console's DELIMITER, a second
// statement, an executed comment, a token the lexer does not read whole,
// another statement or another kind, OR REPLACE where it is not asked for or
// missing where it is, IF NOT EXISTS (which may make nothing), a name in
// another database. The text itself is never changed.
func readText(text string, want textWant) (textRead, error) {
	var out textRead
	all := whole(text, want.m)
	if len(all) > 0 && isWord(all[0], "DELIMITER") {
		return out, engine.TextRefused(all[0].start, "DELIMITER is the console's command, not the server's: write the statement alone, "+
			"without DELIMITER and without a delimiter after it")
	}
	sts, err := splitScript(text, want.m)
	switch {
	case err != nil:
		return out, engine.TextRefused(0, "the text is not read whole by the tool")
	case len(sts) == 0:
		return out, engine.TextRefused(0, "the text holds no statement")
	case len(sts) > 1:
		return out, engine.TextRefused(sts[1].Offset, "the text holds more than one statement; one is made here at a time, and the console runs more")
	}
	st := sts[0]
	base := st.Offset
	tokens := whole(st.Text, want.m)
	for _, t := range tokens {
		switch {
		case t.kind == tokMarker || t.versioned:
			return out, engine.TextRefused(base+t.start, "an executed comment (/*! ... */) is not read here")
		case t.open:
			return out, engine.TextRefused(base+t.start, "a string or a quoted name is not closed")
		case t.touch:
			return out, engine.TextRefused(base+t.start, "two parts of the text touch where the server may read them otherwise; put a space between them")
		case t.unread:
			return out, engine.TextRefused(base+t.start, "a character stands here that the tool does not read outside a string or a name")
		}
	}
	if len(tokens) > 0 {
		if at := openComment(text, base+tokens[len(tokens)-1].end); at >= 0 {
			return out, engine.TextRefused(at, "a comment is not closed")
		}
	}
	v := view(tokens)
	pos := func(i int) int {
		if i < len(v) {
			return base + v[i].start
		}
		return base + len(st.Text)
	}
	if v.word(0) != "CREATE" {
		return out, engine.TextRefused(pos(0), "the text does not make an object: it does not begin with CREATE")
	}
	h := head(v)
	if h.kind < 0 {
		for i := 1; i < len(v); i++ {
			if v.word(i) == "" {
				return out, engine.TextRefused(pos(i), "the text's head is not read here")
			}
		}
		return out, engine.TextRefused(pos(1), "the text's head is not read here")
	}
	switch {
	case h.replace && !want.replace:
		return out, engine.TextRefused(pos(1), "a new object is made with CREATE alone; OR REPLACE would replace one that exists")
	case !h.replace && want.replace:
		return out, engine.TextRefused(pos(0), "the object is replaced in place: write CREATE OR REPLACE")
	}
	start := 1
	if h.replace {
		start = 3
	}
	// The clauses head passed over, read again one by one as head reads
	// them, so that a word inside a clause (SQL SECURITY DEFINER) is not
	// taken for another clause.
	for i := start; i < h.kind; {
		switch w := v.word(i); w {
		case "TEMPORARY", "ONLINE", "OFFLINE", "UNIQUE", "FULLTEXT", "SPATIAL", "IGNORE":
			return out, engine.TextRefused(pos(i), "%s is not taken here", w)
		case "AGGREGATE":
			if want.kind != engine.KindFunction {
				return out, engine.TextRefused(pos(i), "AGGREGATE is not taken here")
			}
			i++
		case "ALGORITHM":
			if want.kind != engine.KindView {
				return out, engine.TextRefused(pos(i), "ALGORITHM is taken by a view only")
			}
			i += 3
		case "DEFINER":
			end := v.account(i + 2)
			out.definer = v[i+2 : end]
			i = end
		case "SQL":
			if want.kind != engine.KindView {
				return out, engine.TextRefused(pos(i), "SQL SECURITY stands here for a view only")
			}
			out.invoker = v.word(i+2) == "INVOKER"
			i += 3
		default:
			return out, engine.TextRefused(pos(i), "the text's head is not read here")
		}
	}
	if v.word(h.kind) != defKinds[want.kind] {
		return out, engine.TextRefused(pos(h.kind), "the text does not make a %s", strings.ToLower(defKinds[want.kind]))
	}
	i := h.kind + 1
	if v.word(i) == "IF" {
		return out, engine.TextRefused(pos(i), "IF NOT EXISTS is not taken here: it may make nothing")
	}
	name, namePos, end, err := objectName(st.Text, base, v, i, want.db)
	if err != nil {
		return out, err
	}
	out.name, out.namePos = name, namePos
	switch want.kind {
	case engine.KindFunction, engine.KindProcedure:
		if !v.other(end, "(") {
			return out, engine.TextRefused(pos(end), "the list of arguments was expected here")
		}
		// SQL SECURITY of a routine is one of its characteristics, after
		// the list of arguments ("CREATE PROCEDURE"); the body follows them.
		depth := 0
		for j := end; j < len(v); j++ {
			switch {
			case v.other(j, "("):
				depth++
			case v.other(j, ")"):
				depth = max(depth-1, 0)
			case depth == 0 && v.word(j) == "SQL" && v.word(j+1) == "SECURITY":
				out.invoker = v.word(j+2) == "INVOKER"
			case depth == 0 && (v.word(j) == "BEGIN" || v.word(j) == "RETURN"):
				j = len(v)
			}
		}
	case engine.KindTrigger:
		on := v.top(end, "ON")
		if on < 0 {
			return out, engine.TextRefused(pos(end), "the trigger's table (ON table) was not found")
		}
		table, tablePos, _, err := objectName(st.Text, base, v, on+1, want.db)
		if err != nil {
			return out, err
		}
		out.table, out.tablePos = table, tablePos
	}
	if want.kind == KindEvent {
		// ENABLE, DISABLE and DISABLE ON SLAVE stand among the clauses
		// before DO ("CREATE EVENT"); the body follows DO.
		do := v.top(end, "DO")
		if do < 0 {
			return out, engine.TextRefused(pos(end), "the event's body (DO ...) was not found")
		}
		out.disabled = v[end:do].top(0, "DISABLE") >= 0
	}
	// The console's class of a statement that begins with CREATE is a change
	// of structure, or unknown, or destructive (classify, create, calls,
	// which only lowers a read or a session change): never milder, so it is
	// taken as it is. TestADefinitionTextIsReadAsTheServerReadsIt holds it of
	// every text read, and engine.CheckDefinitionPlan of every plan.
	out.effect = classifyText(st.Text, tokens, want.m)
	return out, nil
}

// sameObject holds the text of a replace to the object as read: the same name,
// and for a trigger the same table.
func sameObject(ref engine.DefinitionRef, got textRead) error {
	if got.name != ref.Name {
		return engine.TextRefused(got.namePos, "the text names another object than the one replaced")
	}
	if ref.Kind == engine.KindTrigger && got.table != ref.Table {
		return engine.TextRefused(got.tablePos, "the text puts the trigger on another table than its own")
	}
	return nil
}

// eventNotes says when the event a text makes runs. An event is made enabled
// unless the text says DISABLE ("CREATE EVENT"), and the event scheduler runs
// an enabled event at the times of its schedule, the first of which may have
// come already (AT a time that has come; EVERY, whose STARTS is the moment the
// event is made where the text gives none: "CREATE EVENT", "Events Overview"),
// with the rights of its definer. While the scheduler is off no event runs.
func eventNotes(got textRead, scheduler string) []engine.Text {
	switch {
	case !strings.EqualFold(scheduler, "ON"):
		return []engine.Text{noteDefSchedulerOff}
	case !got.disabled:
		return []engine.Text{noteDefEventRuns}
	}
	return nil
}

// openComment returns where a block comment that is not closed begins in the
// text after its last token, -1 for none ("Comment Syntax": "#" and "-- "
// end at the end of the line; "/*" ends at the next "*/", without nesting).
// The console's lexer passes over comments without keeping them, so the open
// one at the end of a text is looked for here.
func openComment(text string, from int) int {
	for i := from; i < len(text); {
		switch rest := text[i:]; {
		case strings.HasPrefix(rest, "#"), strings.HasPrefix(rest, "--") && (len(rest) == 2 || rest[2] <= ' '):
			end := strings.IndexAny(rest, "\r\n")
			if end < 0 {
				return -1
			}
			i += end
		case strings.HasPrefix(rest, "/*"):
			end := strings.Index(rest[2:], "*/")
			if end < 0 {
				return i
			}
			i += 2 + end + 2
		default:
			i++
		}
	}
	return -1
}

// accountPart reads one part of an account name (the user or the host) as
// the server holds it: a word as written, a quoted name without its quotes, a
// string without its quotes where it holds no backslash. certain is false for
// a string with a backslash, which an escape may make another name of.
func accountPart(text string, t token) (string, bool) {
	switch t.kind {
	case tokWord:
		return text[t.start:t.end], true
	case tokQuoted:
		return unquoted(t), true
	case tokString:
		raw := text[t.start:t.end]
		if strings.ContainsRune(raw, '\\') || len(raw) < 2 {
			return "", false
		}
		q := raw[:1]
		return strings.ReplaceAll(raw[1:len(raw)-1], q+q, q), true
	}
	return "", false
}

// runsAs says whose rights the object's code runs with, as the server names
// the account (user@host, as information_schema writes DEFINER): its definer,
// the account the text names or the one that runs it (current, as
// CURRENT_USER() answers), for a trigger and an event always, for a view and a
// routine unless SQL SECURITY INVOKER ("Stored Routine Privileges", "CREATE
// VIEW"). certain is false where the text names the account in a form the
// driver does not read exactly (CURRENT_ROLE, a string with an escape).
func (r textRead) runsAs(text, current string) (string, bool) {
	if r.invoker {
		return "", true
	}
	if len(r.definer) == 0 {
		return current, true
	}
	switch r.definer[0].word {
	case "CURRENT_USER":
		if r.definer[0].kind == tokWord {
			return current, true
		}
	case "CURRENT_ROLE":
		if r.definer[0].kind == tokWord {
			return "", false
		}
	}
	user, ok := accountPart(text, r.definer[0])
	if !ok {
		return "", false
	}
	host := "%"
	if len(r.definer) > 2 {
		if len(r.definer) == 3 {
			if host, ok = accountPart(text, r.definer[2]); !ok {
				return "", false
			}
		} else {
			// A host of names and numbers joined by points, with nothing
			// between them (account).
			host = text[r.definer[2].start:r.definer[len(r.definer)-1].end]
		}
	}
	return user + "@" + host, true
}

// defPlanned is a plan, and what its run compares.
type defPlanned struct {
	plan engine.DefinitionPlan
	was  *defRead
	// m is the connection's reading the text was read under.
	m mode
	// use marks a plan that sends USE, after which the connection is closed.
	use bool
}

func (s *session) planDefIn(ctx context.Context, p *pinned, req engine.DefinitionRequest) (defPlanned, error) {
	var out defPlanned
	kinds, err := s.kindsIn(ctx, p, req.Object.Path[0])
	if err != nil {
		return out, err
	}
	if err := engine.CheckDefinitionRequest(s.features, kinds, req); err != nil {
		return out, err
	}
	st, err := s.stateIn(ctx, p)
	if err != nil {
		return out, err
	}
	out.m = st.m
	db := req.Object.Path[0]
	if req.Op != engine.DefinitionMake {
		was, err := s.defIn(ctx, p, req.Object, st)
		switch {
		case engine.CodeOf(err) == engine.CodeNotFound:
			return out, errDefinitionGone
		case err != nil:
			return out, err
		case was.def.Mark != req.Mark:
			return out, errDefinitionChanged
		}
		out.was = &was
	}
	limit := req.Timeout
	if limit <= 0 {
		limit = engine.StructureRunTimeout
	}
	bounds := "SET STATEMENT lock_wait_timeout = " + strconv.FormatInt(int64(engine.StructureLockWait/time.Second), 10) +
		", max_statement_time = " + strconv.FormatFloat(limit.Seconds(), 'f', 3, 64) + " FOR "
	plan := engine.DefinitionPlan{Op: req.Op, Object: req.Object, AllOrNothing: true}
	plan.Object.Path = slices.Clone(req.Object.Path)
	add := func(effect engine.Effect, text string) {
		plan.Statements = append(plan.Statements, engine.PlannedStatement{Text: text, Effect: effect})
	}
	effectOf := func(own engine.Effect, text string) engine.Effect {
		if got := classifyText(text, whole(text, st.m), st.m); own != engine.EffectDestructive &&
			(got == engine.EffectUnknown || got == engine.EffectDestructive) {
			return got
		}
		return own
	}
	target := quote(db) + "." + quote(req.Object.Name)
	switch req.Op {
	case engine.DefinitionMake, engine.DefinitionReplace:
		got, err := readText(req.Text, textWant{kind: req.Object.Kind, db: db, replace: req.Op == engine.DefinitionReplace, m: st.m})
		if err != nil {
			return out, err
		}
		if req.Op == engine.DefinitionMake {
			plan.Object.Name, plan.Object.Table = got.name, got.table
		} else {
			if err := sameObject(req.Object, got); err != nil {
				return out, err
			}
			plan.Notes = append(plan.Notes, slices.DeleteFunc(slices.Clone(out.was.def.Notes), func(n engine.Text) bool {
				return n == noteDefRunsAs
			})...)
			plan.Notes = append(plan.Notes, noteDefInPlace)
			if req.Object.Kind == engine.KindProcedure || req.Object.Kind == engine.KindFunction || req.Object.Kind == KindEvent {
				plan.AllOrNothing = false
				plan.Notes = append(plan.Notes, noteDefNotWhole)
			}
		}
		add(engine.EffectSession, "USE "+quote(db))
		add(got.effect, bounds+req.Text)
		out.use = true
		plan.Notes = append(plan.Notes, noteDefUse)
		who, certain := got.runsAs(req.Text, st.user)
		switch {
		case !certain:
			plan.Notes = append(plan.Notes, noteDefRunsAsText)
		case who != "":
			plan.RunsAs = who
			plan.Notes = append(plan.Notes, noteDefRunsAs)
		}
		if req.Op == engine.DefinitionReplace && certain && out.was.def.RunsAs != "" && who != out.was.def.RunsAs {
			plan.Notes = append(plan.Notes, noteDefDefinerChange)
		}
		if req.Object.Kind == KindEvent {
			plan.Notes = append(plan.Notes, eventNotes(got, st.scheduler)...)
		}
	case engine.DefinitionRename:
		if len([]rune(req.Name)) > maxName || strings.HasSuffix(req.Name, " ") {
			return out, &engine.InputError{Field: "name", Index: -1, Message: "gives a name longer than " + strconv.Itoa(maxName) +
				" characters or ending in a space, which the server refuses"}
		}
		var text string
		if req.Object.Kind == engine.KindView {
			text = "RENAME TABLE " + target + " TO " + quote(db) + "." + quote(req.Name)
			plan.Notes = append(plan.Notes, noteDefRenameView)
		} else {
			text = "ALTER EVENT " + target + " RENAME TO " + quote(db) + "." + quote(req.Name)
			plan.Notes = append(plan.Notes, noteDefRenameEvent)
		}
		add(effectOf(engine.EffectStructure, text), bounds+text)
	case engine.DefinitionDrop:
		text := "DROP " + defKinds[req.Object.Kind] + " " + target
		add(effectOf(engine.EffectDestructive, text), bounds+text)
		plan.Notes = append(plan.Notes, noteDefDrop)
	}
	plan.Notes = append(plan.Notes, noteDefCommits)
	out.plan = plan
	return out, nil
}

var (
	errDefinitionChanged = engine.StructureChanged("the object is no longer what was read: it was changed elsewhere since; nothing was changed")
	errDefinitionGone    = engine.StructureChanged("the object no longer exists, or no longer under its name; nothing was changed")
	errModeChanged       = engine.StructureChanged("the connection reads SQL otherwise than when the plan was made; nothing was changed")
)

func (s *session) PlanDefinition(ctx context.Context, req engine.DefinitionRequest) (engine.PlannedDefinition, error) {
	ctx, done := s.bind(ctx)
	defer done()
	// The sign-in's list of databases (listed.go).
	if err := s.settings.listed.CheckPath(req.Object.Path); err != nil {
		return nil, err
	}
	if !s.mariadb {
		return nil, errNoDefinitions
	}
	if len(req.Object.Path) != 1 {
		return nil, notFound("%s is not a database", strings.Join(req.Object.Path, "."))
	}
	var planned defPlanned
	err := s.withConn(ctx, func(p *pinned) error {
		var err error
		planned, err = s.planDefIn(ctx, p, req)
		return err
	})
	if err != nil {
		return nil, err
	}
	req.Object.Path = slices.Clone(req.Object.Path)
	return &defChange{s: s, req: req, p: planned}, nil
}

// defChange is a planned change of a definition.
type defChange struct {
	s   *session
	req engine.DefinitionRequest
	p   defPlanned
	ran atomic.Bool
}

func (c *defChange) Plan() engine.DefinitionPlan { return c.p.plan }

func (c *defChange) Run(ctx context.Context) (engine.DefinitionResult, error) {
	var none engine.DefinitionResult
	if !c.ran.CompareAndSwap(false, true) {
		return none, errSpent
	}
	s := c.s
	ctx, done := s.bind(ctx)
	defer done()
	limit := c.req.Timeout
	if limit <= 0 {
		limit = engine.StructureRunTimeout
	}
	// The statement's own limit stops it first; the context's, a little
	// later, ends it with KILL QUERY (watch).
	ctx, cancel := context.WithTimeout(ctx, limit+engine.StructureTimeout+5*time.Second)
	defer cancel()
	p, err := s.pin(ctx)
	if err != nil {
		return none, err
	}
	used := false
	defer func() {
		if used {
			// The connection's default database is the container now: it
			// is closed, not given back to the pool.
			s.forget(p.conn)
			_ = p.conn.Raw(func(any) error { return driver.ErrBadConn })
		}
		p.release()
	}()
	st, err := s.stateIn(ctx, p)
	switch {
	case err != nil:
		return none, err
	case st.m != c.p.m:
		return none, errModeChanged
	}
	if c.p.was != nil {
		// No test reaches the time between this read and the statement: a
		// change elsewhere there is a race, which no deterministic test
		// makes; the engine has no transaction around a change of a
		// definition.
		now, err := s.defIn(ctx, p, c.req.Object, st)
		switch {
		case engine.CodeOf(err) == engine.CodeNotFound:
			return none, errDefinitionGone
		case err != nil:
			return none, err
		case now.def.Mark != c.p.was.def.Mark:
			return none, errDefinitionChanged
		}
	}
	out := engine.DefinitionResult{Container: slices.Clone(c.req.Object.Path)}
	for _, planned := range c.p.plan.Statements {
		used = used || planned.Effect == engine.EffectSession
		if err := p.exec(ctx, planned.Text); err != nil {
			return none, s.readWrap(err)
		}
		if planned.Effect == engine.EffectSession {
			continue
		}
		err := p.each(ctx, "SHOW WARNINGS", nil, func(rows *sql.Rows) error {
			var (
				level, message string
				code           int
			)
			if err := rows.Scan(&level, &code, &message); err != nil {
				return err
			}
			if len(out.Warnings) < 16 {
				out.Warnings = append(out.Warnings, bound(s.scrub(level+" "+strconv.Itoa(code)+": "+message)))
			}
			return nil
		})
		if err != nil {
			// The statement has run; only its warnings could not be read.
			out.Warnings = append(out.Warnings, "the server's warnings could not be read")
		}
	}
	object := c.p.plan.Object
	object.Path = slices.Clone(object.Path)
	switch c.req.Op {
	case engine.DefinitionDrop:
		return out, nil
	case engine.DefinitionRename:
		object.Name = c.req.Name
	}
	out.Object = &object
	return out, nil
}
