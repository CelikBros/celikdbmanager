package postgres

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/CelikBros/celikdbmanager/internal/engine"
)

// session is one sign-in. A PostgreSQL connection is bound to one database, so
// the session keeps a small pool per database it has been asked about, all with
// the same user.
type session struct {
	settings settings
	// application marks this session's connections in the server's activity
	// list, so that its own statements can be told from the user's others.
	application string
	server      engine.Server
	features    engine.Set

	mu       sync.Mutex
	closed   bool
	pools    map[string]*pgxpool.Pool
	consoles map[*console]struct{}
}

func newSession(st settings) *session {
	mark := make([]byte, 6)
	_, _ = rand.Read(mark)
	return &session{
		settings:    st,
		application: "celikdbmanager-" + hex.EncodeToString(mark),
		pools:       make(map[string]*pgxpool.Pool),
		consoles:    make(map[*console]struct{}),
	}
}

func (s *session) Server() engine.Server { return s.server }
func (s *session) Features() engine.Set  { return s.features }

func notFound(format string, name string) error {
	return &engine.Error{Code: engine.CodeNotFound, Message: strings.ReplaceAll(format, "%s", strconv.Quote(name)), Position: -1}
}

// pool returns the pool for one database, connecting on first use.
func (s *session) pool(ctx context.Context, database string) (*pgxpool.Pool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return nil, &engine.Error{Code: engine.CodeConnectionLost, Message: "the session is closed", Position: -1}
	}
	if p, ok := s.pools[database]; ok {
		return p, nil
	}
	cfg, err := pgxpool.ParseConfig(placeholder)
	if err != nil {
		return nil, invalid("the connection settings could not be prepared")
	}
	s.settings.fill(&cfg.ConnConfig.Config, database, s.application)
	cfg.MaxConns = 4
	cfg.MinConns = 0
	cfg.MaxConnIdleTime = 2 * time.Minute
	p, err := pgxpool.NewWithConfig(ctx, cfg)
	if err != nil {
		return nil, s.wrap(ctx, err)
	}
	if err := p.Ping(ctx); err != nil {
		p.Close()
		return nil, s.wrap(ctx, err)
	}
	s.pools[database] = p
	return p, nil
}

// home is the database the sign-in was made to.
func (s *session) database(path engine.Path) string {
	if len(path) > 0 {
		return path[0]
	}
	return s.settings.database
}

func (s *session) List(ctx context.Context, parent engine.Path, kinds ...engine.Kind) ([]engine.Object, error) {
	wanted := func(k engine.Kind) bool {
		if len(kinds) == 0 {
			return true
		}
		for _, w := range kinds {
			if w == k {
				return true
			}
		}
		return false
	}
	if len(parent) > 2 {
		return nil, notFound("there is no container inside the schema %s", parent[1])
	}
	pool, err := s.pool(ctx, s.database(parent))
	if err != nil {
		return nil, err
	}

	var out []engine.Object
	add := func(kind engine.Kind, name, comment string, container bool) {
		if wanted(kind) {
			out = append(out, engine.Object{
				Ref:       engine.Ref{Path: append(engine.Path(nil), parent...), Kind: kind, Name: name},
				Container: container,
				Comment:   comment,
			})
		}
	}

	switch len(parent) {
	case 0:
		// Catalog pg_database; has_database_privilege is in "Access
		// Privilege Inquiry Functions".
		rows, err := pool.Query(ctx, `
			SELECT d.datname::text, coalesce(shobj_description(d.oid, 'pg_database'), '')
			FROM pg_database d
			WHERE d.datallowconn AND NOT d.datistemplate AND has_database_privilege(d.oid, 'CONNECT')
			ORDER BY d.datname`)
		if err != nil {
			return nil, s.wrap(ctx, err)
		}
		defer rows.Close()
		for rows.Next() {
			var name, comment string
			if err := rows.Scan(&name, &comment); err != nil {
				return nil, s.wrap(ctx, err)
			}
			add(engine.KindDatabase, name, comment, true)
		}
		return out, s.wrap(ctx, rows.Err())

	case 1:
		rows, err := pool.Query(ctx, `
			SELECT n.nspname::text, coalesce(obj_description(n.oid, 'pg_namespace'), '')
			FROM pg_namespace n
			WHERE n.nspname !~ '^pg_' AND n.nspname <> 'information_schema'
			  AND has_schema_privilege(n.oid, 'USAGE')
			ORDER BY n.nspname`)
		if err != nil {
			return nil, s.wrap(ctx, err)
		}
		defer rows.Close()
		for rows.Next() {
			var name, comment string
			if err := rows.Scan(&name, &comment); err != nil {
				return nil, s.wrap(ctx, err)
			}
			add(engine.KindSchema, name, comment, true)
		}
		return out, s.wrap(ctx, rows.Err())
	}

	var exists bool
	err = pool.QueryRow(ctx, `SELECT EXISTS (SELECT FROM pg_namespace WHERE nspname = $1)`, parent[1]).Scan(&exists)
	if err != nil {
		return nil, s.wrap(ctx, err)
	}
	if !exists {
		return nil, notFound("there is no schema %s", parent[1])
	}
	// Catalog pg_class: relkind r is a table, p a partitioned table, f a
	// foreign table, v a view, m a materialized view.
	rows, err := pool.Query(ctx, `
		SELECT c.relname::text, c.relkind::text, coalesce(obj_description(c.oid, 'pg_class'), '')
		FROM pg_class c JOIN pg_namespace n ON n.oid = c.relnamespace
		WHERE n.nspname = $1 AND c.relkind IN ('r', 'p', 'f', 'v', 'm')
		ORDER BY c.relname`, parent[1])
	if err != nil {
		return nil, s.wrap(ctx, err)
	}
	defer rows.Close()
	for rows.Next() {
		var name, relkind, comment string
		if err := rows.Scan(&name, &relkind, &comment); err != nil {
			return nil, s.wrap(ctx, err)
		}
		add(kindOf(relkind), name, comment, false)
	}
	return out, s.wrap(ctx, rows.Err())
}

func kindOf(relkind string) engine.Kind {
	switch relkind {
	case "v":
		return engine.KindView
	case "m":
		return KindMaterializedView
	default:
		return engine.KindTable
	}
}

// relation is a described relation with what the driver needs to read it.
type relation struct {
	engine.Relation
	oid uint32
}

func (s *session) Describe(ctx context.Context, ref engine.Ref) (engine.Relation, error) {
	rel, err := s.describe(ctx, ref)
	return rel.Relation, err
}

func (s *session) describe(ctx context.Context, ref engine.Ref) (relation, error) {
	var rel relation
	if len(ref.Path) != 2 {
		return rel, notFound("%s is not inside a schema", ref.Name)
	}
	pool, err := s.pool(ctx, ref.Path[0])
	if err != nil {
		return rel, err
	}
	var relkind string
	err = pool.QueryRow(ctx, `
		SELECT c.oid, c.relkind::text, coalesce(obj_description(c.oid, 'pg_class'), '')
		FROM pg_class c JOIN pg_namespace n ON n.oid = c.relnamespace
		WHERE n.nspname = $1 AND c.relname = $2 AND c.relkind IN ('r', 'p', 'f', 'v', 'm')`,
		ref.Path[1], ref.Name).Scan(&rel.oid, &relkind, &rel.Comment)
	if err == pgx.ErrNoRows {
		return rel, notFound("there is no table or view %s", ref.Name)
	}
	if err != nil {
		return rel, s.wrap(ctx, err)
	}
	rel.Ref = engine.Ref{Path: append(engine.Path(nil), ref.Path...), Kind: kindOf(relkind), Name: ref.Name}

	// Catalogs pg_attribute, pg_type, pg_attrdef and pg_enum. A domain is
	// classed by the type it is built on.
	rows, err := pool.Query(ctx, `
		SELECT a.attname::text,
		       format_type(a.atttypid, a.atttypmod),
		       NOT a.attnotnull,
		       pg_get_expr(d.adbin, d.adrelid),
		       a.attgenerated::text <> '',
		       coalesce(col_description(a.attrelid, a.attnum), ''),
		       b.typname::text, b.typtype::text, b.typcategory::text,
		       CASE WHEN b.typtype = 'e' THEN ARRAY(
		           SELECT e.enumlabel::text FROM pg_enum e WHERE e.enumtypid = b.oid ORDER BY e.enumsortorder)
		       END
		FROM pg_attribute a
		JOIN pg_type t ON t.oid = a.atttypid
		JOIN pg_type b ON b.oid = CASE WHEN t.typtype = 'd' THEN t.typbasetype ELSE t.oid END
		LEFT JOIN pg_attrdef d ON d.adrelid = a.attrelid AND d.adnum = a.attnum
		WHERE a.attrelid = $1 AND a.attnum > 0 AND NOT a.attisdropped
		ORDER BY a.attnum`, rel.oid)
	if err != nil {
		return rel, s.wrap(ctx, err)
	}
	defer rows.Close()
	for rows.Next() {
		var (
			col                        engine.Column
			expr                       *string
			typname, typtype, category string
			labels                     []string
		)
		if err := rows.Scan(&col.Name, &col.Type, &col.Nullable, &expr, &col.Generated, &col.Comment,
			&typname, &typtype, &category, &labels); err != nil {
			return rel, s.wrap(ctx, err)
		}
		if !col.Generated {
			col.Default = expr
		}
		col.Class = classOf(typname, typtype, category)
		col.Choices = labels
		rel.Columns = append(rel.Columns, col)
	}
	if err := rows.Err(); err != nil {
		return rel, s.wrap(ctx, err)
	}
	rows.Close()

	// The key: the primary key, or else the smallest unique index that is
	// complete (no condition, no expression), checked at once, and has no
	// column that may be NULL. Catalog pg_index.
	err = pool.QueryRow(ctx, `
		SELECT ARRAY(
		    SELECT a.attname::text
		    FROM unnest(i.indkey::int2[]) WITH ORDINALITY k(attnum, ord)
		    JOIN pg_attribute a ON a.attrelid = i.indrelid AND a.attnum = k.attnum
		    WHERE k.ord <= i.indnkeyatts
		    ORDER BY k.ord)
		FROM pg_index i
		WHERE i.indrelid = $1 AND i.indisunique AND i.indisvalid AND i.indimmediate
		  AND i.indpred IS NULL AND i.indexprs IS NULL
		  AND (i.indisprimary OR NOT EXISTS (
		        SELECT FROM unnest(i.indkey::int2[]) WITH ORDINALITY k(attnum, ord)
		        JOIN pg_attribute a ON a.attrelid = i.indrelid AND a.attnum = k.attnum
		        WHERE k.ord <= i.indnkeyatts AND NOT a.attnotnull))
		ORDER BY i.indisprimary DESC, i.indnkeyatts, i.indexrelid
		LIMIT 1`, rel.oid).Scan(&rel.Key)
	if err != nil && err != pgx.ErrNoRows {
		return rel, s.wrap(ctx, err)
	}
	return rel, nil
}

// classOf picks the grid's cell for a type, by the type's name in pg_type, its
// typtype and its typcategory ("pg_type", system catalogs).
func classOf(typname, typtype, category string) engine.TypeClass {
	if typtype == "e" {
		return engine.ClassEnum
	}
	if category == "A" || strings.HasPrefix(typname, "_") {
		return engine.ClassArray
	}
	switch typname {
	case "int2", "int4", "int8", "oid":
		return engine.ClassInteger
	case "numeric":
		return engine.ClassDecimal
	case "float4", "float8":
		return engine.ClassFloat
	case "bool":
		return engine.ClassBoolean
	case "date":
		return engine.ClassDate
	case "time", "timetz":
		return engine.ClassTime
	case "timestamp":
		return engine.ClassDateTime
	case "timestamptz":
		return engine.ClassDateTimeZone
	case "interval":
		return engine.ClassInterval
	case "bytea":
		return engine.ClassBinary
	case "json", "jsonb":
		return engine.ClassJSON
	case "uuid":
		return engine.ClassUUID
	case "text", "varchar", "bpchar", "name", "char", "citext":
		return engine.ClassText
	}
	return engine.ClassOther
}

func (s *session) Activity(ctx context.Context) ([]engine.Activity, error) {
	pool, err := s.pool(ctx, s.settings.database)
	if err != nil {
		return nil, err
	}
	// View pg_stat_activity, "The Cumulative Statistics System". A user who
	// may not see another user's statement gets a fixed text in its place.
	rows, err := pool.Query(ctx, `
		SELECT a.pid::text, coalesce(a.usename::text, ''), coalesce(a.datname::text, ''),
		       coalesce(a.query, ''), coalesce(a.query_start, now()),
		       a.application_name = $1 AND a.usename = current_user
		FROM pg_stat_activity a
		WHERE a.state = 'active' AND a.pid <> pg_backend_pid() AND a.backend_type = 'client backend'
		ORDER BY a.query_start`, s.application)
	if err != nil {
		return nil, s.wrap(ctx, err)
	}
	defer rows.Close()
	var out []engine.Activity
	for rows.Next() {
		var a engine.Activity
		if err := rows.Scan(&a.ID, &a.User, &a.Container, &a.Statement, &a.Since, &a.Own); err != nil {
			return nil, s.wrap(ctx, err)
		}
		if a.Statement == "<insufficient privilege>" {
			a.Statement = ""
		}
		out = append(out, a)
	}
	return out, s.wrap(ctx, rows.Err())
}

func (s *session) Stop(ctx context.Context, id string) error {
	pid, err := strconv.ParseInt(id, 10, 32)
	if err != nil {
		return notFound("there is no running statement %s", id)
	}
	pool, err := s.pool(ctx, s.settings.database)
	if err != nil {
		return err
	}
	// pg_cancel_backend, "Server Signaling Functions": it stops the
	// statement and leaves the connection and its transaction to their owner.
	var sent bool
	if err := pool.QueryRow(ctx, `SELECT pg_cancel_backend($1)`, int32(pid)).Scan(&sent); err != nil {
		return s.wrap(ctx, err)
	}
	if !sent {
		return notFound("there is no running statement %s", id)
	}
	return nil
}

func (s *session) Close() error {
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return nil
	}
	s.closed = true
	consoles := make([]*console, 0, len(s.consoles))
	for c := range s.consoles {
		consoles = append(consoles, c)
	}
	pools := s.pools
	s.pools = nil
	s.mu.Unlock()

	for _, c := range consoles {
		_ = c.Close()
	}
	for _, p := range pools {
		p.Close()
	}
	return nil
}
