package mariadb

import (
	"fmt"
	"strings"
)

// The driver's own questions on a console's connection (refresh, reading,
// Place) run on the person's connection, under every setting the person or a
// routine they called has made there. Such a setting must not change what the
// questions answer (the sixth review's H: after SET sql_select_limit = 0 they
// answered no row, so InTransaction was false after START TRANSACTION, an
// INSERT was said to change 0 rows, and Place failed). Audited against
// "Server System Variables" (MariaDB 11.8) and tried on the lab's 11.8
// (TestHSettingsDoNotChangeTheDriversAnswers):
//   - sql_select_limit caps the rows of a SELECT without LIMIT
//     ("sql_select_limit": "a LIMIT clause ... takes precedence"): every
//     question carries LIMIT 1. SHOW WARNINGS is not capped by it (lab).
//   - max_statement_time stops a statement that reads a table, even a derived
//     one, after the person's limit (lab: 0.000001 stops "SELECT 1 FROM
//     (SELECT 1) AS cleared"; a SELECT that reads no table ran): on MariaDB
//     the questions run under SET STATEMENT max_statement_time=0 FOR
//     ("SET STATEMENT"), which holds the value for that one statement and
//     keeps the list of warnings (lab). reading cannot, since it asks the
//     person's own value of max_statement_time; it reads no table, and when
//     the limit stops it all the same it is asked again under SET STATEMENT
//     and the driver's limit is set before the person's statement (Run).
//   - character_set_results converts every value the server sends, numbers
//     too (lab: under utf16 ROW_COUNT() arrived as the two bytes 00 30): every
//     value is asked as CONVERT(... USING binary), which the server sends
//     unconverted ("character_set_results"; a binary string is not
//     converted), in the variable's own set (utf8, ASCII for every name of a
//     set or a mode) or as the digits of the number. SHOW WARNINGS runs under
//     SET STATEMENT character_set_results=utf8mb4 on MariaDB (lab).
//   - sql_mode (ORACLE, ANSI, MSSQL, PIPES_AS_CONCAT, ANSI_QUOTES,
//     NO_BACKSLASH_ESCAPES, IGNORE_SPACE) changes how text is read: the
//     questions hold no string, no double quote, no "||" and no function name
//     followed by a space (lab, each mode).
//   - max_join_size and sql_big_selects refuse a SELECT that would examine
//     more rows than allowed: the derived table of one row passes at
//     max_join_size = 1 (lab).
//   - optimizer_switch (derived_merge=off): the derived table still empties the
//     list of warnings (lab).
//   - max_error_count = 0 keeps no warning: @@warning_count still counts them,
//     and the console says how many were left out (refresh).
//   - autocommit, completion_type: InTransaction is @@in_transaction, the
//     server's own answer after every statement.
//   - wait_timeout, net_read_timeout, net_write_timeout end the connection;
//     the console is then lost (lose), as the contract says.
//   - Not reached by any question: sql_safe_updates, sql_auto_is_null,
//     transaction_read_only, lc_messages, time_zone, div_precision_increment,
//     group_concat_max_len, sorting and temporary table sizes, big_tables,
//     sql_buffer_result, profiling, collation_connection, old_mode.
//
// MySQL has no SET STATEMENT; its questions carry LIMIT 1 and CONVERT only
// (untested: the lab has no MySQL), and SHOW WARNINGS there arrives in
// character_set_results.
//
// A stored function named like a built-in one is not what the questions
// call: an unqualified name is the server's own function, and a stored one is
// reached only with its database's name ("Function Name Parsing and
// Resolution", MySQL; "CREATE FUNCTION", MariaDB); the words DATABASE,
// CONVERT, CURRENT_USER and CURRENT_ROLE are words of the grammar. The
// questions read no table but a derived one. TestABuiltInNamesAreTheServers
// tries it under sql_mode '', ORACLE, ANSI, IGNORE_SPACE and MSSQL.

// own makes a question of the driver's own: on MariaDB it runs without the
// person's max_statement_time.
func (c *console) own(query string) string {
	if c.s.mariadb {
		return "SET STATEMENT max_statement_time=0 FOR " + query
	}
	return query
}

// unconvertedValues writes each expression as CONVERT(x USING binary).
func unconvertedValues(exprs ...string) string {
	out := make([]string, len(exprs))
	for i, e := range exprs {
		out[i] = "CONVERT(" + e + " USING binary)"
	}
	return strings.Join(out, ", ")
}

// refreshText asks what a statement left behind (refresh).
func (c *console) refreshText() string {
	flag := "@@in_transaction"
	if !c.s.mariadb {
		flag = "@@autocommit"
	}
	return c.own("SELECT " + unconvertedValues("ROW_COUNT()", "@@warning_count", "@@sql_mode", "@@character_set_client",
		"DATABASE()", flag, "@@character_set_results", "@@autocommit + 0") + " LIMIT 1")
}

// warningsText reads the list of warnings (refresh).
func (c *console) warningsText() string {
	text := fmt.Sprintf("SHOW WARNINGS LIMIT %d", maxMessages)
	if c.s.mariadb {
		return "SET STATEMENT max_statement_time=0, character_set_results=utf8mb4 FOR " + text
	}
	return text
}

// clearText empties the list of warnings (refresh).
func (c *console) clearText() string {
	return c.own("SELECT 1 FROM (SELECT 1) AS cleared LIMIT 1")
}

// readingText asks how the connection reads a text now (reading). held asks
// it under SET STATEMENT, after the person's limit stopped it: the engine's
// time limit then reads as 0, and Run sets it again.
func (c *console) readingText(held bool) string {
	limit := "@@SESSION.max_statement_time"
	if !c.s.mariadb {
		limit = "@@SESSION.max_execution_time"
	}
	text := "SELECT " + unconvertedValues("@@sql_mode", "@@character_set_client", "DATABASE()", limit, "@@character_set_results") + " LIMIT 1"
	if held {
		return c.own(text)
	}
	return text
}

// shownText asks the databases the server lists to the account
// (listedStill). sql_big_selects=1 keeps max_join_size from refusing it.
func (c *console) shownText() string {
	text := "SELECT " + unconvertedValues("SCHEMA_NAME") + " FROM information_schema.SCHEMATA LIMIT 1001"
	if c.s.mariadb {
		return "SET STATEMENT max_statement_time=0, sql_big_selects=1 FOR " + text
	}
	return text
}

// placeText asks for the place (Place, placeQuery).
func (c *console) placeText() string {
	return c.own(placeQuery)
}
