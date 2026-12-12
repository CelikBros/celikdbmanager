package postgres

// What a sign-in bound to a list of databases (engine.OpenOptions.Databases)
// holds on PostgreSQL. Every connection belongs to the one database it was
// made to ("Connection Strings", libpq documentation, parameter dbname;
// "Managing Databases": a client connection "can only access the data in a
// single database, the one specified in the connection request"). So the
// driver holds the list whole by never opening a connection to a database
// outside it: the sign-in's own database must be listed (open), every pool
// (pool) and every console (Console) is refused for another before anything
// is sent, and the server's databases are listed only where listed
// (listedOnly). A place, a plan or a console naming another database is
// refused with engine.CodeDatabaseNotListed (the Ref and Path checks at each
// method's start). What a person writes in a console runs on its scope's
// database alone and is never parsed; the server's own grants hold the rest
// (dblink or postgres_fdw, where an administrator installed them, reach
// other databases through a connection the server makes, which only the
// server's grants bound).

// listedOnly is the condition that the column names a listed database: param
// is a text[] parameter holding the list, or NULL for no bound.
func listedOnly(column, param string) string {
	return "(" + param + "::text[] IS NULL OR " + column + "::text = ANY(" + param + "::text[]))"
}
