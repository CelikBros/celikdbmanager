package mariadb

import (
	"strings"
	"unicode/utf8"

	"github.com/CelikBros/celikdbmanager/internal/engine"
)

// This file says what a statement does, from its words.
//
// The rule, since the second independent review of 4 December 2026: a class
// that does not ask (read, write, structure, transaction, session) is given
// only to a form of statement written down here, from the engine's reference
// "SQL Statements" (MariaDB 11.8; MySQL's "SQL Statements" where a form is
// MySQL's), each form under the name of its page. Every other form, and every
// word this file does not know at a place where it decides, is EffectUnknown,
// which asks like a destructive statement. Twice a list of the dangerous forms
// under one first word (CREATE, INSERT) let a form through that nobody had
// listed; a list of the harmless forms can only fail by asking too often.
//
// A statement of a class that does not ask, which runs a statement or a query
// of its own (CREATE TABLE ... SELECT, EXPLAIN, SET STATEMENT ... FOR, INSERT
// ... SELECT, a query), is unknown when that part holds a word that opens a
// statement which changes data (changesData). PREPARE is unknown: the
// statement it prepares is a string or a variable this file does not read. A
// definition whose body runs later (a procedure, a function, a trigger, a
// package, a view) is structure whatever its body says; an event's body may
// run at once, and an event asks.
//
// The two tables of TestRecognisedForms and TestFormsThatAsk (classify_test.go)
// are the specification of this file.

// classifyText classes a statement read from its text and tokens.
func classifyText(text string, tokens []token, m mode) engine.Effect {
	if !utf8.ValidString(text) || strings.IndexByte(text, 0) >= 0 {
		// The tool sends UTF-8; bytes that are not are read by rules of
		// the character set this file does not follow.
		return engine.EffectUnknown
	}
	return classify(tokens, m)
}

// classify says what one statement does, from its words.
func classify(all []token, m mode) engine.Effect {
	if m.opaque {
		return engine.EffectUnknown
	}
	tokens := make([]token, 0, len(all))
	open := false
	for _, t := range all {
		if t.versioned || t.open || t.touch || t.unread {
			return engine.EffectUnknown
		}
		if t.kind == tokMarker {
			// An opener inside an open executed comment, which the server
			// does not count (see sql.go), asks.
			if t.opener && open {
				return engine.EffectUnknown
			}
			open = t.opener
			continue
		}
		tokens = append(tokens, t)
	}
	if open {
		// The text ends inside an executed comment.
		return engine.EffectUnknown
	}
	semicolons := false
	for _, t := range tokens {
		semicolons = semicolons || isOther(t, ";")
	}
	if len(tokens) == 0 || tokens[0].kind != tokWord {
		return engine.EffectUnknown
	}
	if tokens[0].word != "CREATE" && semicolons {
		// More than one statement in one text: a compound statement that
		// runs at once, or a script cut where the server would not cut it.
		return engine.EffectUnknown
	}
	// SET STATEMENT ... FOR runs the statement after FOR, read as part of
	// the same text under the connection's own sql_mode (checked on the
	// lab's MariaDB 11.8), but run with the variables the wrapper sets. Its
	// class is that statement's, and unknown when that statement changes
	// data, or when the wrapper sets a variable that is not on the list of
	// those that cannot change what the statement does (statementVariables).
	inner := view(tokens)
	wrapped := false
	for len(inner) > 1 && inner.word(0) == "SET" && inner.word(1) == "STATEMENT" {
		at := statementSettings(inner)
		if at < 0 || at+1 >= len(inner) {
			return engine.EffectUnknown
		}
		inner = inner[at+1:]
		wrapped = true
	}
	if inner.word(0) == "" || (wrapped && changesData(inner)) {
		return engine.EffectUnknown
	}
	e := calls(tokens, words(inner, semicolons, m))
	switch e {
	case engine.EffectWrite, engine.EffectStructure, engine.EffectDestructive:
		if systemObjects(view(tokens), m) {
			return engine.EffectUnknown
		}
	}
	return e
}

// statementVariables are the variables a SET STATEMENT ... FOR may set while
// the statement after FOR keeps its class: each only bounds how long the
// statement may run or wait, or tunes memory and the optimizer's choice of plan,
// and none changes what the statement does to rows, accounts or files, or how
// its text is read. From "Server System Variables", "InnoDB System Variables"
// and "Optimizer Switch" (MariaDB 11.8):
//   - max_statement_time: the time after which the statement is stopped;
//     lock_wait_timeout: how long it waits for a metadata lock;
//     innodb_lock_wait_timeout: how long it waits for a row lock. Each ends
//     the statement with an error, which rolls the statement back as any
//     error does.
//   - join_buffer_size, sort_buffer_size, read_buffer_size,
//     read_rnd_buffer_size, tmp_table_size, tmp_memory_table_size: memory the
//     statement may use for joins, sorts, scans and internal temporary
//     tables.
//   - optimizer_switch, optimizer_search_depth, optimizer_prune_level,
//     optimizer_use_condition_selectivity, join_cache_level: how the plan is
//     chosen.
//
// Any other variable asks: sql_mode (the third review's H2: SET STATEMENT
// sql_mode to an empty text FOR GRANT ... made an account with no password, the GRANT read
// here under the connection's NO_AUTO_CREATE_USER), the character sets,
// default_storage_engine, foreign_key_checks, unique_checks, sql_log_bin,
// autocommit, and every variable not named here.
var statementVariables = map[string]bool{
	"MAX_STATEMENT_TIME": true, "LOCK_WAIT_TIMEOUT": true, "INNODB_LOCK_WAIT_TIMEOUT": true,
	"JOIN_BUFFER_SIZE": true, "SORT_BUFFER_SIZE": true, "READ_BUFFER_SIZE": true, "READ_RND_BUFFER_SIZE": true,
	"TMP_TABLE_SIZE": true, "TMP_MEMORY_TABLE_SIZE": true,
	"OPTIMIZER_SWITCH": true, "OPTIMIZER_SEARCH_DEPTH": true, "OPTIMIZER_PRUNE_LEVEL": true,
	"OPTIMIZER_USE_CONDITION_SELECTIVITY": true, "JOIN_CACHE_LEVEL": true,
}

// statementSettings reads the list of SET STATEMENT name = value [, name = value] FOR
// ("SET STATEMENT", MariaDB) from position 2 and returns the position of FOR,
// or -1 where a name is not in statementVariables or a value is not one plain
// value: a number with an optional sign, a string, or a word.
func statementSettings(v view) int {
	i := 2
	for {
		if !statementVariables[v.word(i)] || !v.other(i+1, "=") {
			return -1
		}
		i += 2
		if v.other(i, "-") || v.other(i, "+") {
			i++
			if !v.other(i, "0") {
				return -1
			}
		} else if i >= len(v) || (v[i].kind != tokString && v[i].kind != tokWord && !isOther(v[i], "0")) {
			return -1
		}
		i++
		switch {
		case v.other(i, ","):
			i++
		case v.word(i) == "FOR":
			return i
		default:
			return -1
		}
	}
}

// view is a statement's tokens, with the small questions the classes ask.
type view []token

// word returns the word at i, or "" where there is none.
func (v view) word(i int) string {
	if i >= 0 && i < len(v) && v[i].kind == tokWord {
		return v[i].word
	}
	return ""
}

// other reports whether the token at i is the character c.
func (v view) other(i int, c string) bool { return i >= 0 && i < len(v) && isOther(v[i], c) }

// name reports whether the token at i may be a name: a word or a quoted name.
func (v view) name(i int) bool {
	return i >= 0 && i < len(v) && (v[i].kind == tokWord || v[i].kind == tokQuoted)
}

// has reports whether the statement holds one of the words anywhere.
func (v view) has(words ...string) bool {
	for _, t := range v {
		if t.kind != tokWord {
			continue
		}
		for _, w := range words {
			if t.word == w {
				return true
			}
		}
	}
	return false
}

// top returns the position of the first word w at or after from, outside the
// parentheses opened from there on, or -1.
func (v view) top(from int, w string) int {
	depth := 0
	for i := max(from, 0); i < len(v); i++ {
		switch {
		case isOther(v[i], "("):
			depth++
		case isOther(v[i], ")"):
			if depth > 0 {
				depth--
			}
		case depth == 0 && isWord(v[i], w):
			return i
		}
	}
	return -1
}

// segments cuts the tokens from position from on at the commas outside
// parentheses: the list of actions of an ALTER statement.
func (v view) segments(from int) []view {
	var out []view
	depth, start := 0, from
	for i := from; i < len(v); i++ {
		switch {
		case isOther(v[i], "("):
			depth++
		case isOther(v[i], ")"):
			if depth > 0 {
				depth--
			}
		case depth == 0 && isOther(v[i], ","):
			out = append(out, v[start:i])
			start = i + 1
		}
	}
	return append(out, v[start:])
}

// object passes over [IF EXISTS] name[.name] from position i and returns the
// position after it, or -1.
func (v view) object(i int) int {
	if v.word(i) == "IF" && v.word(i+1) == "EXISTS" {
		i += 2
	}
	if !v.name(i) {
		return -1
	}
	i++
	if v.other(i, ".") && v.name(i+1) {
		i += 2
	}
	return i
}

// account passes over an account name from position i (user, 'user'@'host',
// `user`@host, CURRENT_USER [()], CURRENT_ROLE: "Account Names") and returns
// the position after it, or -1. The host is one token, or names joined by
// points with nothing between them (MY_LEX_HOSTNAME in sql_lex.cc).
func (v view) account(i int) int {
	if w := v.word(i); w == "CURRENT_USER" || w == "CURRENT_ROLE" {
		if v.other(i+1, "(") && v.other(i+2, ")") {
			return i + 3
		}
		return i + 1
	}
	if i >= len(v) || (v[i].kind != tokWord && v[i].kind != tokString && v[i].kind != tokQuoted) {
		return -1
	}
	i++
	if !v.other(i, "@") {
		return i
	}
	if v[i].start != v[i-1].end || i+1 >= len(v) || v[i+1].start != v[i].end {
		return -1
	}
	switch v[i+1].kind {
	case tokWord, tokString, tokQuoted, tokOther:
	default:
		return -1
	}
	if v[i+1].kind == tokOther && v[i+1].word != "0" {
		return -1
	}
	i += 2
	for v.other(i, ".") && i+1 < len(v) && v[i].start == v[i-1].end && v[i+1].start == v[i].end &&
		(v[i+1].kind == tokWord || (v[i+1].kind == tokOther && v[i+1].word == "0")) {
		i += 2
	}
	return i
}

// head reads what may stand between CREATE or ALTER and the kind of object
// ("CREATE TABLE", "CREATE VIEW", "CREATE PROCEDURE", "CREATE EVENT", "ALTER
// TABLE", "ALTER VIEW"): OR REPLACE, TEMPORARY, ONLINE, OFFLINE, IGNORE,
// UNIQUE, FULLTEXT, SPATIAL, AGGREGATE, ALGORITHM = ..., DEFINER = account,
// SQL SECURITY .... It returns the position of the kind, or -1 where a clause
// does not read as one of these. The second review's L1 hid an EVENT behind a
// DEFINER named function: the account is read as an account here.
//
// An explicit DEFINER = clause makes the statement ask (the sixth review's C,
// decided on 4 December 2026): a view, routine, trigger or event runs with its
// definer's rights under SQL SECURITY DEFINER, the default ("CREATE VIEW",
// "CREATE PROCEDURE", "Stored Routine Privileges"), so naming another account
// changes whose rights the definition runs with. Without the clause the
// definer is the account that runs the statement, and SQL SECURITY alone
// keeps its class.
type headOf struct {
	kind            int
	replace, ignore bool
	definer         bool
}

func head(v view) headOf {
	h := headOf{kind: -1}
	i := 1
	if v.word(1) == "OR" && v.word(2) == "REPLACE" {
		h.replace = true
		i = 3
	}
	for {
		switch v.word(i) {
		case "TEMPORARY", "ONLINE", "OFFLINE", "UNIQUE", "FULLTEXT", "SPATIAL", "AGGREGATE":
			i++
		case "IGNORE":
			h.ignore = true
			i++
		case "ALGORITHM":
			if !v.other(i+1, "=") || v.word(i+2) == "" {
				return h
			}
			i += 3
		case "DEFINER":
			if !v.other(i+1, "=") {
				return h
			}
			h.definer = true
			if i = v.account(i + 2); i < 0 {
				return h
			}
		case "SQL":
			if v.word(i+1) != "SECURITY" || v.word(i+2) == "" {
				return h
			}
			i += 3
		case "":
			return h
		default:
			h.kind = i
			return h
		}
	}
}

// sqlSecurity reports whether a statement holds SQL SECURITY. In an ALTER it
// asks, with either value and for every kind that takes it (ALTER VIEW,
// ALTER FUNCTION, ALTER PROCEDURE: "ALTER VIEW", "ALTER FUNCTION", "ALTER
// PROCEDURE"): it changes whose rights an existing view or routine runs with
// for everyone who uses it (the seventh review's finding 5: after ALTER
// PROCEDURE p SQL SECURITY DEFINER an account refused the SELECT the
// procedure makes read the value through it; checked on the lab's 11.8,
// TestSQLSecurityOfAnExistingRoutineAsks). A CREATE that writes it keeps its
// class (head): DEFINER is the engine's default for a new definition.
func sqlSecurity(v view) bool {
	for i := range v {
		if v.word(i) == "SQL" && v.word(i+1) == "SECURITY" {
			return true
		}
	}
	return false
}

// changing are the words that open a statement which changes data or runs
// another statement.
var changing = map[string]bool{
	"INSERT": true, "UPDATE": true, "DELETE": true, "REPLACE": true, "TRUNCATE": true, "DROP": true,
	"CALL": true, "EXECUTE": true, "DO": true, "LOAD": true,
}

// changesData reports whether the tokens hold a word that opens a statement
// which changes data. Not counted: a word after a point or "@", which is a
// name (t.delete, @update); INSERT( and REPLACE(, the string functions
// ("INSERT Function", "REPLACE Function"); UPDATE in FOR UPDATE, ON DUPLICATE
// KEY UPDATE and ON UPDATE (a column's or a foreign key's clause); DELETE in ON
// DELETE. A word used as a name otherwise is counted, and the statement asks.
func changesData(v view) bool {
	for i, t := range v {
		if t.kind != tokWord || !changing[t.word] || v.other(i-1, ".") || v.other(i-1, "@") {
			continue
		}
		switch t.word {
		case "INSERT", "REPLACE":
			if v.other(i+1, "(") {
				continue
			}
		case "UPDATE":
			if p := v.word(i - 1); p == "FOR" || p == "KEY" || p == "ON" {
				continue
			}
		case "DELETE":
			if v.word(i-1) == "ON" {
				continue
			}
		}
		return true
	}
	return false
}

// words classes a statement by its words.
func words(v view, semicolons bool, m mode) engine.Effect {
	switch v.word(0) {
	case "SELECT", "VALUES", "TABLE", "WITH":
		// "SELECT", "VALUES", "TABLE" (MySQL), "WITH" (MySQL's WITH ...
		// DELETE and UPDATE included).
		if changesData(v) {
			return engine.EffectUnknown
		}
		return into(v)
	case "SHOW":
		return show(v)
	case "HELP", "HANDLER":
		// "HELP"; "HANDLER": OPEN, READ, CLOSE.
		return engine.EffectRead
	case "CHECK":
		// "CHECK TABLE", "CHECK VIEW".
		if w := v.word(1); w == "TABLE" || w == "VIEW" {
			return engine.EffectRead
		}
	case "CHECKSUM":
		// "CHECKSUM TABLE".
		if v.word(1) == "TABLE" {
			return engine.EffectRead
		}
	case "EXPLAIN", "DESCRIBE", "DESC":
		return explain(v)
	case "ANALYZE", "OPTIMIZE":
		// "ANALYZE TABLE", "OPTIMIZE TABLE". MariaDB's ANALYZE statement
		// runs the statement it analyses.
		w := v.word(1)
		if w == "NO_WRITE_TO_BINLOG" || w == "LOCAL" {
			w = v.word(2)
		}
		if w == "TABLE" {
			return engine.EffectStructure
		}
	case "INSERT", "REPLACE":
		// "INSERT", "INSERT ... SELECT", "INSERT ... ON DUPLICATE KEY
		// UPDATE", "REPLACE": rows the person gives, and the rows whose keys
		// they match, a write by the contract (EffectWrite).
		if changesData(v[1:]) {
			return engine.EffectUnknown
		}
		return engine.EffectWrite
	case "UPDATE", "DELETE":
		if changesData(v[1:]) {
			return engine.EffectUnknown
		}
		if condition(v) {
			return engine.EffectWrite
		}
		return engine.EffectDestructive
	case "TRUNCATE", "DROP":
		// "DEALLOCATE / DROP PREPARE": DROP PREPARE s removes a prepared
		// statement of this connection, as DEALLOCATE PREPARE does.
		if v.word(0) == "DROP" && v.word(1) == "PREPARE" && len(v) == 3 && v.name(2) {
			return engine.EffectSession
		}
		return engine.EffectDestructive
	case "ALTER":
		return alter(v)
	case "CREATE":
		return create(v, semicolons)
	case "RENAME":
		// "RENAME TABLE". RENAME USER changes an account's name.
		if v.word(1) == "TABLE" || v.word(1) == "TABLES" {
			return engine.EffectStructure
		}
	case "BEGIN":
		// "START TRANSACTION": BEGIN [WORK]. BEGIN NOT ATOMIC opens a
		// compound statement that runs at once ("BEGIN END").
		if len(v) == 1 || (len(v) == 2 && v.word(1) == "WORK") {
			return engine.EffectTransaction
		}
	case "START":
		if v.word(1) == "TRANSACTION" {
			return engine.EffectTransaction
		}
	case "COMMIT", "ROLLBACK", "SAVEPOINT":
		// "COMMIT", "ROLLBACK" (TO SAVEPOINT), "SAVEPOINT". COMMIT and
		// ROLLBACK with RELEASE end the connection after the transaction
		// ("COMMIT", "ROLLBACK", MariaDB; "START TRANSACTION, COMMIT, and
		// ROLLBACK Statements", MySQL): the console's connection, and every
		// setting and lock it holds, is gone. NO RELEASE keeps it.
		for i := range v {
			if v.word(i) == "RELEASE" && v.word(i-1) != "NO" {
				return engine.EffectUnknown
			}
		}
		return engine.EffectTransaction
	case "RELEASE":
		if v.word(1) == "SAVEPOINT" {
			return engine.EffectTransaction
		}
	case "XA":
		// "XA Transactions": XA COMMIT and XA ROLLBACK end a prepared
		// transaction, possibly another session's; XA RECOVER lists them.
		switch v.word(1) {
		case "START", "BEGIN", "END":
			return engine.EffectTransaction
		}
	case "SET":
		return set(v)
	case "USE":
		return engine.EffectSession
	case "DEALLOCATE":
		if v.word(1) == "PREPARE" {
			return engine.EffectSession
		}
	case "UNLOCK":
		if w := v.word(1); w == "TABLES" || w == "TABLE" {
			return engine.EffectSession
		}
	}
	// GRANT and REVOKE (the fifth review's H1: GRANT ALL ON `%`.* and GRANT
	// SELECT ON `mysq_`.* read as changes of structure, and the server reads
	// "%" and "_" in a database's name in a grant as wildcards; rights are
	// changed rarely and each change matters, so every one asks), PREPARE,
	// EXECUTE, DO (which runs its expressions only for what they
	// do), CALL, LOAD, LOCK, KILL, FLUSH, RESET, PURGE, INSTALL, UNINSTALL,
	// REPAIR, BACKUP, BINLOG, CACHE INDEX, CHANGE MASTER, START and STOP of
	// replication, SHUTDOWN, SIGNAL, and everything else.
	return engine.EffectUnknown
}

// explain classes "EXPLAIN" and "DESCRIBE" (MariaDB 11.8; MySQL 8.4's "EXPLAIN
// Statement"): the columns of a table (EXPLAIN t, DESCRIBE t [column]), the plan
// of a query that is not run (EXPLAIN [EXTENDED | PARTITIONS | FORMAT = name]
// query), or the plan of another connection's statement (EXPLAIN FOR CONNECTION
// n). Only these forms are reads. ANALYZE anywhere (MariaDB's ANALYZE statement
// and MySQL's EXPLAIN ANALYZE run the statement), a statement that changes data,
// MySQL's EXPLAIN ... INTO @variable (a session change, into) and every other
// form are not. MySQL's forms were not run: the lab has no MySQL.
func explain(v view) engine.Effect {
	if v.has("ANALYZE") || changesData(v[1:]) {
		return engine.EffectUnknown
	}
	i := 1
	for {
		switch v.word(i) {
		case "EXTENDED", "PARTITIONS":
			i++
			continue
		case "FORMAT":
			if !v.other(i+1, "=") || i+2 >= len(v) || (v[i+2].kind != tokWord && v[i+2].kind != tokString) {
				return engine.EffectUnknown
			}
			i += 3
			continue
		}
		break
	}
	switch w := v.word(i); {
	case w == "SELECT" || w == "WITH" || w == "VALUES" || w == "TABLE":
		if changesData(v[i:]) {
			return engine.EffectUnknown
		}
		return into(v[i:])
	case w == "FOR" && v.word(i+1) == "CONNECTION" && v.other(i+2, "0") && len(v) == i+3:
		return engine.EffectRead
	case i == 1 && v.object(1) > 0:
		// EXPLAIN t, DESCRIBE t [column | 'pattern'].
		at := v.object(1)
		if at == len(v) || (at+1 == len(v) && (v.name(at) || v[at].kind == tokString)) {
			return engine.EffectRead
		}
	}
	return engine.EffectUnknown
}

// into classes a query by its INTO, at any depth: INTO @variable sets the
// session's variables; INTO OUTFILE and INTO DUMPFILE write a file of the
// server; any other INTO asks. The second review's M3: MySQL takes SELECT 1
// UNION (SELECT 2 INTO OUTFILE '/tmp/x'), where INTO stands inside
// parentheses (not run: the lab has no MySQL; MariaDB refuses it).
func into(v view) engine.Effect {
	e := engine.EffectRead
	for i := range v {
		if v.word(i) != "INTO" {
			continue
		}
		if !v.other(i+1, "@") {
			return engine.EffectUnknown
		}
		e = engine.EffectSession
	}
	return e
}

// showForms are the words that may follow SHOW (after FULL, GLOBAL, SESSION,
// LOCAL, ALL or EXTENDED): every form of "SHOW" in MariaDB 11.8 and MySQL 8.4.
// Each only reports.
var showForms = map[string]bool{
	"ANALYZE": true, "AUTHORS": true, "BINARY": true, "BINLOG": true, "CHARACTER": true, "CHARSET": true,
	"CLIENT_STATISTICS": true, "COLLATION": true, "COLUMNS": true, "CONTRIBUTORS": true, "COUNT": true,
	"CREATE": true, "DATABASES": true, "ENGINE": true, "ENGINES": true, "ERRORS": true, "EVENTS": true,
	"EXPLAIN": true, "FIELDS": true, "FUNCTION": true, "GRANTS": true, "INDEX": true, "INDEXES": true,
	"INDEX_STATISTICS": true, "INNODB": true, "KEYS": true, "LOCALES": true, "MASTER": true, "OPEN": true,
	"PACKAGE": true, "PLUGINS": true, "PRIVILEGES": true, "PROCEDURE": true, "PROCESSLIST": true,
	"PROFILE": true, "PROFILES": true, "QUERY_RESPONSE_TIME": true, "RELAYLOG": true, "REPLICA": true,
	"REPLICAS": true, "SCHEMAS": true, "SLAVE": true, "SLAVES": true, "STATUS": true, "STORAGE": true,
	"TABLE": true, "TABLES": true, "TABLE_STATISTICS": true, "TRIGGERS": true, "USER_STATISTICS": true,
	"VARIABLES": true, "WARNINGS": true, "WSREP_MEMBERSHIP": true, "WSREP_STATUS": true,
}

func show(v view) engine.Effect {
	i := 1
	for {
		switch v.word(i) {
		case "FULL", "GLOBAL", "SESSION", "LOCAL", "ALL", "EXTENDED":
			i++
			continue
		}
		break
	}
	if showForms[v.word(i)] {
		return engine.EffectRead
	}
	return engine.EffectUnknown
}

// laterVariables are the session's variables whose change asks (the sixth
// review's J, a rule for both drivers): a variable that only a privileged
// account may set for its session, one that switches off a check or a record
// the server otherwise keeps, and one whose change makes later statements do
// what their text does not say or ends the connection ("Server System
// Variables", "Replication and Binary Logging System Variables", MariaDB
// 11.8):
//   - privileged: the session variables an account without rights is refused
//     to set on the lab's MariaDB 11.8 (ER_SPECIFIC_ACCESS_DENIED_ERROR,
//     tried one by one from information_schema.SYSTEM_VARIABLES; 14 of 211):
//     binlog_annotate_row_events, binlog_direct_non_transactional_updates,
//     binlog_format, binlog_row_image, enforce_storage_engine (replaces the
//     engine a statement names), gtid_domain_id, gtid_seq_no, innodb_tmpdir,
//     log_disabled_statements, pseudo_thread_id, server_id, sql_log_bin
//     (keeps the session's changes out of the binary log, so that replicas
//     and a restore from the log never see them), sql_log_off, wsrep_on.
//     TestEveryPrivilegedVariableAsks fails when the server refuses one more.
//   - switching a check or a record off: foreign_key_checks, unique_checks,
//     check_constraint_checks (rows that break the table's rules are
//     stored), skip_replication (the session's changes are marked to be
//     skipped by replicas), log_slow_query (the session's slow statements
//     leave the slow log).
//   - history: system_versioning_insert_history lets an INSERT write the
//     ROW_START and ROW_END of a system-versioned table, so that rows the
//     table's history never held appear in it (the seventh review's finding
//     8, checked on the lab's 11.8 with an account without rights,
//     TestInsertHistoryAsks: "System-Versioned Tables", "Loading Existing
//     History"). timestamp, which sets the session's clock, is not held:
//     any account may set it while secure_timestamp is NO, the default
//     ("Server System Variables": "NO - historical behavior, anyone can
//     modify session timestamp"), as on the lab.
//   - later statements: default_storage_engine (with its old name
//     storage_engine) and default_tmp_storage_engine choose the engine of a
//     table made without ENGINE, BLACKHOLE among them, which keeps no row;
//     completion_type set to RELEASE (2) makes every later COMMIT and
//     ROLLBACK end the connection, as COMMIT RELEASE does.
//
// A SET that names one, in any spelling (SET x, SET SESSION x, SET LOCAL x,
// SET @@x, SET @@session.x, `x`, or one of several assignments), asks.
var laterVariables = []string{
	"BINLOG_ANNOTATE_ROW_EVENTS", "BINLOG_DIRECT_NON_TRANSACTIONAL_UPDATES", "BINLOG_FORMAT", "BINLOG_ROW_IMAGE",
	"ENFORCE_STORAGE_ENGINE", "GTID_DOMAIN_ID", "GTID_SEQ_NO", "INNODB_TMPDIR", "LOG_DISABLED_STATEMENTS",
	"PSEUDO_THREAD_ID", "SERVER_ID", "SQL_LOG_BIN", "SQL_LOG_OFF", "WSREP_ON",
	"FOREIGN_KEY_CHECKS", "UNIQUE_CHECKS", "CHECK_CONSTRAINT_CHECKS", "SKIP_REPLICATION", "LOG_SLOW_QUERY",
	"DEFAULT_STORAGE_ENGINE", "STORAGE_ENGINE", "DEFAULT_TMP_STORAGE_ENGINE", "COMPLETION_TYPE",
	"SYSTEM_VERSIONING_INSERT_HISTORY",
}

// transactionVariables are the variables whose SET cannot run inside the
// console's read-only transaction: autocommit, whose change from 0 to 1
// commits the open transaction ("autocommit", "Server System Variables"),
// and the characteristics of a transaction, which the server refuses to
// change for the next transaction while one is open (error 1568,
// ER_CANT_CHANGE_TX_CHARACTERISTICS, "SET TRANSACTION"), in their present
// and their old names.
var transactionVariables = []string{
	"AUTOCOMMIT", "TRANSACTION_ISOLATION", "TX_ISOLATION", "TRANSACTION_READ_ONLY", "TX_READ_ONLY",
}

// names reports whether the statement holds one of the names, as a word or
// quoted, in any case.
func (v view) names(names ...string) bool {
	for _, t := range v {
		if t.kind != tokWord && t.kind != tokQuoted {
			continue
		}
		name := strings.ToUpper(unquoted(t))
		for _, w := range names {
			if name == w {
				return true
			}
		}
	}
	return false
}

// set classes "SET": a setting of the session, a user variable, NAMES,
// CHARACTER SET, TRANSACTION, ROLE. GLOBAL, PERSIST and PERSIST_ONLY (MySQL)
// outlive the connection; PASSWORD and DEFAULT ROLE change an account;
// RESOURCE GROUP (MySQL) may move another thread; laterVariables change what
// later statements do. A SET whose values may call a function or run a query
// (evaluates) runs in the console's read-only transaction (readOnlyRun); one
// of transactionVariables cannot run there, and with such a value asks.
func set(v view) engine.Effect {
	if v.has("GLOBAL", "PERSIST", "PERSIST_ONLY", "PASSWORD", "RESOURCE") || v.names(laterVariables...) {
		return engine.EffectUnknown
	}
	if evaluates(v) && v.names(transactionVariables...) {
		return engine.EffectUnknown
	}
	switch v.word(1) {
	case "DEFAULT", "STATEMENT", "":
		if !v.other(1, "@") {
			return engine.EffectUnknown
		}
	}
	return engine.EffectSession
}

// systemObjects reports whether a statement names an object of the server's
// own databases (systemDatabase) anywhere in its text, a query inside it
// included: a table, view or routine named with such a database
// (mysql.global_priv, `performance_schema`.setup_consumers), the database
// itself after DATABASE or SCHEMA, or any object while the connection's
// default database is one of them. Their rows are the server's accounts and
// rights ("The mysql Database Tables") and its switches (the setup tables of
// "Performance Schema", which hold for every session).
//
// classify makes every statement of class write, structure or destructive
// that names one ask: the fourth review's L6 (INSERT INTO mysql.global_priv,
// UPDATE performance_schema.setup_consumers ran as writes), and the fifth
// review's M3 and L1 (RENAME TABLE mysql.global_priv TO ..., ALTER TABLE
// mysql.x RENAME TO ..., and CREATE VIEW v AS SELECT * FROM mysql.global_priv,
// through which a later UPDATE v changed the accounts, read as changes of
// structure). Reads stay reads. The limit: an update through a view made
// earlier names only the view, and nothing in its text tells.
func systemObjects(v view, m mode) bool {
	if m.systemDB {
		return true
	}
	for i := range v {
		if !v.name(i) || !systemDatabase(unquoted(v[i])) {
			continue
		}
		// DATABASE d, DATABASE IF EXISTS d, DATABASE IF NOT EXISTS d.
		before := v.word(i - 1)
		if before == "EXISTS" {
			before = v.word(i - 3)
			if before == "IF" {
				before = v.word(i - 4)
			}
		}
		if v.other(i+1, ".") || before == "DATABASE" || before == "SCHEMA" {
			return true
		}
	}
	return false
}

// condition reports whether an UPDATE or DELETE has a WHERE clause of its own:
// the word WHERE outside parentheses, not as a name and not as the last word.
// WHERE is a reserved word and stands as a name only after a point (t.where)
// or as a user variable after "@" (@where, @@where); "AS where" and "@ where"
// are refused by the server (checked on the lab's MariaDB 11.8).
func condition(tokens []token) bool {
	depth := 0
	for i, t := range tokens {
		if t.kind == tokOther {
			if t.word == "(" {
				depth++
			} else if t.word == ")" && depth > 0 {
				depth--
			}
			continue
		}
		if depth > 0 || !isWord(t, "WHERE") || i == 0 || i == len(tokens)-1 {
			continue
		}
		if prev := tokens[i-1]; isOther(prev, ".") || isOther(prev, "@") {
			continue
		}
		return true
	}
	return false
}

// tableEngines are the storage engines a table may be made with or moved to
// without asking: they keep the table's rows on this server ("Storage Engines").
// CONNECT, FEDERATED, FederatedX, SPIDER and S3 reach other servers or files;
// any engine not named here asks.
var tableEngines = map[string]bool{
	"INNODB": true, "ARIA": true, "MYISAM": true, "MEMORY": true, "HEAP": true, "ARCHIVE": true,
	"BLACKHOLE": true, "CSV": true,
}

// reaching are the table options that reach other servers or files, or tie a
// table to others ("CREATE TABLE", table options): CONNECTION (FEDERATED,
// CONNECT, SPIDER), DATA DIRECTORY and INDEX DIRECTORY, UNION and
// INSERT_METHOD (MERGE tables), PASSWORD, TABLESPACE (MySQL), and IMPORT
// TABLESPACE.
var reaching = []string{"CONNECTION", "DIRECTORY", "UNION", "INSERT_METHOD", "PASSWORD", "TABLESPACE", "IMPORT"}

// connectOptions are the table options of the CONNECT engine that name files,
// other servers, other tables, a query, or a library to load ("CONNECT Table
// Types", "CONNECT Create Table Options", MariaDB): TABLE_TYPE (what the table
// reads: a file, a directory listing, another server through MySQL, ODBC or
// JDBC, a REST service, another table), FILE_NAME and XFILE_NAME (files of the
// server), HTTP and URI (a web address), SRCDEF (a query run where the data
// are), TABNAME, DBNAME and TABLE_LIST (other tables), OPTION_LIST (options of
// the table type, a command to run among them), MODULE and SUBTYPE (a library
// loaded into the server, the OEM type) and CATFUNC (a catalogue of another
// source). They reach outside the table also on a table made without ENGINE
// while the server's default engine is CONNECT. Unlike the options of
// reaching, these words are common names of columns, so one counts only as a
// table option: outside parentheses and followed by "=" or a string. Not run:
// the lab's MariaDB has no CONNECT engine installed.
var connectOptions = map[string]bool{
	"TABLE_TYPE": true, "FILE_NAME": true, "XFILE_NAME": true, "HTTP": true, "URI": true, "SRCDEF": true,
	"TABNAME": true, "DBNAME": true, "TABLE_LIST": true, "OPTION_LIST": true, "MODULE": true, "SUBTYPE": true,
	"CATFUNC": true,
}

// connectOption reports whether the tokens hold a table option of
// connectOptions.
func connectOption(v view) bool {
	depth := 0
	for i, t := range v {
		switch {
		case isOther(t, "("):
			depth++
		case isOther(t, ")"):
			if depth > 0 {
				depth--
			}
		case depth == 0 && t.kind == tokWord && connectOptions[t.word] &&
			(v.other(i+1, "=") || (i+1 < len(v) && v[i+1].kind == tokString)):
			return true
		}
	}
	return false
}

// engines reports whether every ENGINE = name of the statement names an engine
// of tableEngines.
func engines(v view) bool {
	for i := range v {
		if v.word(i) != "ENGINE" {
			continue
		}
		j := i + 1
		if v.other(j, "=") {
			j++
		}
		w := v.word(j)
		if j < len(v) && v[j].kind == tokQuoted {
			w = strings.ToUpper(strings.Trim(v[j].word, "`\""))
		}
		if !tableEngines[w] {
			return false
		}
	}
	return true
}

// What reaches outside the database or runs code, kind by recognised kind (the
// fifth review's completeness audit; kinds_test.go lists every kind of the
// grammar, and the tables of classify_test.go hold each clause below):
//   - CREATE TABLE, CREATE SEQUENCE, ALTER TABLE, ALTER SEQUENCE: the table
//     options of reaching (CONNECTION, DATA and INDEX DIRECTORY, UNION,
//     INSERT_METHOD, PASSWORD, TABLESPACE, IMPORT), an ENGINE not on
//     tableEngines and the options of the CONNECT engine ask; a query after
//     AS runs now and asks when it changes data; REPAIR PARTITION asks.
//   - CREATE VIEW, PROCEDURE, FUNCTION, TRIGGER, PACKAGE: definitions that run
//     later; FUNCTION ... SONAME loads a library and asks. DEFINER names an
//     account the server lets only a holder of SET USER name.
//   - CREATE INDEX, CREATE DATABASE, ALTER DATABASE, ALTER VIEW, ALTER
//     FUNCTION, ALTER PROCEDURE, RENAME TABLE, ANALYZE, OPTIMIZE: none
//     reaches outside; ALTER DATABASE ... UPGRADE DATA DIRECTORY NAME asks.
//   - A change that names one of the server's own databases asks
//     (systemObjects).
//   - SELECT, INSERT, REPLACE, UPDATE, DELETE: INTO OUTFILE and DUMPFILE ask
//     (into), calls of the acting list ask or take their class (calls), and
//     data-changing queries inside them ask (changesData).
func create(v view, semicolons bool) engine.Effect {
	h := head(v)
	if h.kind < 0 || h.definer {
		return engine.EffectUnknown
	}
	kind := v.word(h.kind)
	routine := kind == "PROCEDURE" || kind == "FUNCTION" || kind == "TRIGGER" || kind == "PACKAGE"
	if h.replace && (routine || kind == "VIEW") {
		// OR REPLACE drops what is there and makes it anew ("CREATE OR
		// REPLACE"): the definer becomes the account that runs the
		// statement and SQL SECURITY becomes what the statement says, by
		// default DEFINER ("CREATE VIEW", "CREATE PROCEDURE"), while the
		// rights others were given on a routine stay. On the lab's 11.8
		// (TestOrReplaceResetsWhoseRightsADefinitionRunsWith): a view, a
		// procedure, a function and a package of SQL SECURITY INVOKER
		// became DEFINER and changed definer, and an account refused the
		// table read it through the view, the procedure and the function
		// (the eighth review's H2); a trigger changed definer, so its body
		// runs with another account's rights for every writer of the
		// table. The statement cannot say what it replaces: each asks,
		// always. An event (also switched from DISABLE to ENABLE), a user,
		// a role and a server ask already; a table, a sequence, an index
		// and a database are destructive (below). ALTER VIEW keeps the
		// definer and SQL SECURITY (on the lab's 11.8; another account is
		// refused it without SET USER).
		return engine.EffectUnknown
	}
	if semicolons && !routine {
		return engine.EffectUnknown
	}
	switch kind {
	case "TABLE":
		// "CREATE TABLE". OR REPLACE drops the table that is there, with its
		// rows.
		rest := v[h.kind+1:]
		if rest.has(reaching...) || !engines(rest) || connectOption(rest) {
			return engine.EffectUnknown
		}
		if h.replace {
			return engine.EffectDestructive
		}
		// CREATE TABLE ... [AS] SELECT runs its query now.
		for i := range rest {
			if w := rest.word(i); w == "SELECT" || w == "WITH" || w == "VALUES" || w == "TABLE" {
				if changesData(rest[i:]) {
					return engine.EffectUnknown
				}
				break
			}
		}
		return engine.EffectStructure
	case "SEQUENCE":
		// "CREATE SEQUENCE" takes the table options of CREATE TABLE, and
		// they are read as there (the fifth review's H2: ENGINE=MyISAM DATA
		// DIRECTORY='/tmp/...' INDEX DIRECTORY='/tmp/...' wrote files
		// outside the data directory). A sequence is a table of one row.
		rest := v[h.kind+1:]
		if rest.has(reaching...) || !engines(rest) || connectOption(rest) {
			return engine.EffectUnknown
		}
		if h.replace {
			return engine.EffectDestructive
		}
		return engine.EffectStructure
	case "INDEX", "DATABASE", "SCHEMA":
		// "CREATE INDEX", "CREATE DATABASE". OR REPLACE drops what is there
		// first: a database with its tables.
		if h.replace {
			return engine.EffectDestructive
		}
		return engine.EffectStructure
	case "VIEW", "PROCEDURE", "TRIGGER", "PACKAGE":
		// "CREATE VIEW", "CREATE PROCEDURE", "CREATE TRIGGER", "CREATE
		// PACKAGE" (and PACKAGE BODY): definitions that run later.
		return engine.EffectStructure
	case "FUNCTION":
		// "CREATE FUNCTION". A function with SONAME loads a library into
		// the server ("CREATE FUNCTION UDF").
		if v.has("SONAME") {
			return engine.EffectUnknown
		}
		return engine.EffectStructure
	}
	// EVENT (its body may run at once: "CREATE EVENT"), USER, ROLE, SERVER,
	// TABLESPACE, LOGFILE GROUP, SPATIAL REFERENCE SYSTEM, RESOURCE GROUP, and
	// everything else.
	return engine.EffectUnknown
}

func alter(v view) engine.Effect {
	h := head(v)
	if h.kind < 0 || h.definer || sqlSecurity(v) {
		return engine.EffectUnknown
	}
	switch v.word(h.kind) {
	case "TABLE":
		// "ALTER TABLE". ALTER IGNORE TABLE deletes the rows that break a
		// new unique key (checked on the lab's MariaDB 11.8).
		if h.ignore {
			return engine.EffectDestructive
		}
		return alterTable(v, h.kind+1)
	case "DATABASE", "SCHEMA":
		// "ALTER DATABASE": the default character set, collation and
		// comment. UPGRADE DATA DIRECTORY NAME renames the database's
		// directory.
		i := h.kind + 1
		if !databaseOptions[v.word(i)] {
			i++
		}
		if i < len(v) && databaseOptions[v.word(i)] && !v.has("UPGRADE") {
			return engine.EffectStructure
		}
	case "VIEW", "FUNCTION", "PROCEDURE":
		// "ALTER VIEW" (a new definition), "ALTER FUNCTION", "ALTER
		// PROCEDURE" (characteristics).
		return engine.EffectStructure
	case "SEQUENCE":
		// "ALTER SEQUENCE": the table options are read as in ALTER TABLE
		// (create, the fifth review's H2).
		rest := v[h.kind+1:]
		if rest.has(reaching...) || rest.has("REPAIR") || !engines(rest) || connectOption(rest) {
			return engine.EffectUnknown
		}
		if rest.has("ENGINE") {
			return engine.EffectDestructive
		}
		return engine.EffectStructure
	}
	// EVENT (the second review's H3: its body may run at once), USER, SERVER,
	// TABLESPACE, LOGFILE GROUP, INSTANCE and RESOURCE GROUP (MySQL), and
	// everything else.
	return engine.EffectUnknown
}

var databaseOptions = map[string]bool{"DEFAULT": true, "CHARACTER": true, "CHARSET": true, "COLLATE": true, "COMMENT": true}

// alterTable classes ALTER TABLE by its actions ("ALTER TABLE", MariaDB 11.8,
// every action and table option of its synopsis). Besides dropping, a changed
// column (CHANGE, MODIFY) can cut values, another storage engine (BLACKHOLE)
// can lose every row, a converted character set can lose characters, and the
// partition operations that merge, swap, reorganise or remove partitions move
// rows out of the table (checked on the lab's MariaDB 11.8 for BLACKHOLE and
// CONVERT); these are destructive wherever they stand. Options that reach other
// servers or files, and REPAIR, ask.
func alterTable(v view, i int) engine.Effect {
	at := v.object(i)
	if at < 0 || at >= len(v) {
		return engine.EffectUnknown
	}
	if v.word(at) == "WAIT" {
		at += 2
	} else if v.word(at) == "NOWAIT" {
		at++
	}
	if at >= len(v) || v[at:].has(reaching...) || v[at:].has("REPAIR") || connectOption(v[at:]) {
		return engine.EffectUnknown
	}
	if v[at:].has("DROP", "TRUNCATE", "DISCARD", "MODIFY", "CHANGE", "EXCHANGE", "COALESCE",
		"REORGANIZE", "CONVERT", "ENGINE", "REMOVE") {
		return engine.EffectDestructive
	}
	for _, a := range v.segments(at) {
		if tableAction(a) != engine.EffectStructure {
			return engine.EffectUnknown
		}
	}
	return engine.EffectStructure
}

// tableActions are the first words of the ALTER TABLE actions and table options
// that keep every row and value: ADD (a column, an index, a key, a constraint,
// a partition, a period, system versioning), RENAME, ORDER BY, [DEFAULT]
// CHARACTER SET and COLLATE (the table's default only), DISABLE and ENABLE
// KEYS, FORCE, ALGORITHM, LOCK, PARTITION BY, ANALYZE, CHECK, OPTIMIZE and
// REBUILD PARTITION, WITH SYSTEM VERSIONING, and the table options that tune
// storage.
var tableActions = map[string]bool{
	"ADD": true, "RENAME": true, "ORDER": true, "DEFAULT": true, "CHARACTER": true, "CHARSET": true,
	"COLLATE": true, "DISABLE": true, "ENABLE": true, "FORCE": true, "ALGORITHM": true, "LOCK": true,
	"PARTITION": true, "ANALYZE": true, "CHECK": true, "OPTIMIZE": true, "REBUILD": true, "WITH": true,
	"AUTO_INCREMENT": true, "AVG_ROW_LENGTH": true, "CHECKSUM": true, "COMMENT": true,
	"DELAY_KEY_WRITE": true, "ENCRYPTED": true, "ENCRYPTION_KEY_ID": true, "KEY_BLOCK_SIZE": true,
	"MAX_ROWS": true, "MIN_ROWS": true, "PACK_KEYS": true, "PAGE_CHECKSUM": true, "PAGE_COMPRESSED": true,
	"PAGE_COMPRESSION_LEVEL": true, "ROW_FORMAT": true, "STATS_AUTO_RECALC": true, "STATS_PERSISTENT": true,
	"STATS_SAMPLE_PAGES": true, "TRANSACTIONAL": true,
}

func tableAction(a view) engine.Effect {
	w := a.word(0)
	if tableActions[w] {
		return engine.EffectStructure
	}
	if w != "ALTER" {
		return engine.EffectUnknown
	}
	// ALTER [COLUMN] [IF EXISTS] c SET DEFAULT, SET VISIBLE / INVISIBLE
	// (MySQL); ALTER {INDEX | KEY} k [NOT] IGNORED, VISIBLE, INVISIBLE.
	switch a.word(1) {
	case "INDEX", "KEY":
		switch a.word(3) {
		case "IGNORED", "NOT", "VISIBLE", "INVISIBLE":
			return engine.EffectStructure
		}
		return engine.EffectUnknown
	}
	j := 1
	if a.word(j) == "COLUMN" {
		j++
	}
	if a.word(j) == "IF" && a.word(j+1) == "EXISTS" {
		j += 2
	}
	if a.name(j) && a.word(j+1) == "SET" {
		switch a.word(j + 2) {
		case "DEFAULT", "VISIBLE", "INVISIBLE":
			return engine.EffectStructure
		}
	}
	return engine.EffectUnknown
}

// unquoted returns a name token's name: a word as written, a quoted name
// without its quotes, a doubled quote inside it written once.
func unquoted(t token) string {
	if t.kind != tokQuoted || len(t.word) < 2 {
		return t.word
	}
	q := t.word[:1]
	if q == "[" {
		return strings.ReplaceAll(t.word[1:len(t.word)-1], "]]", "]")
	}
	return strings.ReplaceAll(t.word[1:len(t.word)-1], q+q, q)
}

// acting lists built-in functions that act when they are called: taking a
// sequence's next value or setting it ("Sequence Functions", MariaDB), taking
// and releasing named locks and setting the value LAST_INSERT_ID() returns
// ("Miscellaneous Functions", MariaDB; "Locking Functions" and "Information
// Functions", MySQL). A statement that calls one is not a read. Functions of
// plugins and components that run statements on other servers or change the
// server's state are unknown: SPIDER_DIRECT_SQL and its relatives (Spider,
// MariaDB), Mroonga's mroonga_command and its relatives (by the prefix
// MROONGA_: mroonga_command hands a command to the Groonga library under the
// tables' files, "Mroonga User-Defined Functions", MariaDB; not run: the lab
// has no Mroonga), and with the prefixes in actingPrefixes MySQL's group replication,
// asynchronous connection failover, audit log, keyring, version tokens,
// firewall, masking dictionaries and locking service (not run: the lab has no
// MySQL and none of these plugins). Checked on the lab's MariaDB 11.8 on
// 4 December 2026: its function plugins (INET6, UUID and SYS_GUID functions)
// only compute, and mysql.func holds no function. MariaDB's other built-in
// functions read (LOAD_FILE reads a file of the server, and is classed a read
// on purpose: it changes nothing, and the server lets only an account with the
// FILE right read, from where secure_file_priv allows, "LOAD_FILE"; the sixth
// review's D), wait (SLEEP, MASTER_POS_WAIT, MASTER_GTID_WAIT) or
// compute (BENCHMARK runs its expression, whose own calls are looked at). A
// stored function the person wrote may act too, and nothing in the text tells.
//
// A function of this list written into a definition (a view, a column's
// DEFAULT or CHECK, a generated column, the body of a trigger, event,
// procedure or function, which this file reads as words) is looked at once,
// when the statement that makes the definition runs: a function of class
// unknown makes it ask then; a write or session function leaves a structure
// statement as it is, without a window. A later statement that only uses the
// definition (a SELECT from the view, an INSERT that fills the default or
// fires the trigger) names no acting function and is classed by its own words; the
// definition's call runs then without a question.
var acting = map[string]engine.Effect{
	"NEXTVAL":              engine.EffectWrite,
	"SETVAL":               engine.EffectWrite,
	"GET_LOCK":             engine.EffectSession,
	"RELEASE_LOCK":         engine.EffectSession,
	"RELEASE_ALL_LOCKS":    engine.EffectSession,
	"LAST_INSERT_ID":       engine.EffectSession,
	"SPIDER_DIRECT_SQL":    engine.EffectUnknown,
	"SPIDER_BG_DIRECT_SQL": engine.EffectUnknown,
	"SPIDER_COPY_TABLES":   engine.EffectUnknown,
	"LOAD_REWRITE_RULES":   engine.EffectUnknown,
}

var actingPrefixes = []string{
	"MROONGA_", "SPIDER_", "GROUP_REPLICATION_", "ASYNCHRONOUS_CONNECTION_FAILOVER_", "AUDIT_LOG_", "KEYRING_",
	"VERSION_TOKENS_", "MYSQL_FIREWALL_", "FIREWALL_", "SET_FIREWALL_", "MASKING_DICTIONAR", "GEN_DICTIONARY_",
	"SERVICE_GET_", "SERVICE_RELEASE_",
}

// actingCall returns what calling the named function does, if it acts.
func actingCall(name string) (engine.Effect, bool) {
	if e, ok := acting[name]; ok {
		return e, true
	}
	for _, p := range actingPrefixes {
		if strings.HasPrefix(name, p) {
			return engine.EffectUnknown, true
		}
	}
	return 0, false
}

// callName returns the name of a function called by token i: a name, plain or
// quoted, followed by "(" (the server takes `get_lock`( and GET_LOCK ( as the
// built-in function; checked on the lab's MariaDB 11.8).
func callName(tokens []token, i int) string {
	if i+1 >= len(tokens) || !isOther(tokens[i+1], "(") {
		return ""
	}
	t := tokens[i]
	switch {
	case t.kind == tokWord:
		return t.word
	case t.kind == tokQuoted && len(t.word) >= 2:
		q := t.word[len(t.word)-1:]
		return strings.ToUpper(strings.ReplaceAll(t.word[1:len(t.word)-1], q+q, q))
	}
	return ""
}

// calls lowers a statement's class by what it calls: an acting function, NEXT
// VALUE FOR a sequence (a write), or an assignment to a user variable with :=
// ("Assignment Operators", a session change). Unknown and destructive
// statements are asked about already.
func calls(tokens []token, e engine.Effect) engine.Effect {
	if e == engine.EffectUnknown || e == engine.EffectDestructive {
		return e
	}
	lower := func(act engine.Effect) {
		switch {
		case act == engine.EffectUnknown:
			e = act
		case e == engine.EffectRead:
			e = act
		case e == engine.EffectSession && act == engine.EffectWrite:
			e = act
		}
	}
	for i, t := range tokens {
		name := callName(tokens, i)
		if act, ok := actingCall(name); ok && name != "" {
			// LAST_INSERT_ID() only reads; with an argument it sets.
			if name == "LAST_INSERT_ID" && i+2 < len(tokens) && isOther(tokens[i+2], ")") {
				continue
			}
			lower(act)
		}
		if isWord(t, "NEXT") && i+2 < len(tokens) && isWord(tokens[i+1], "VALUE") && isWord(tokens[i+2], "FOR") {
			lower(engine.EffectWrite)
		}
		if isOther(t, ":") && i+1 < len(tokens) && isOther(tokens[i+1], "=") {
			lower(engine.EffectSession)
		}
	}
	return e
}
