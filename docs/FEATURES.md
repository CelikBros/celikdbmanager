# Features by engine

This file is generated from the drivers' own answers. Do not edit it: run
`go test ./internal/drivers -update` after a driver's answers change.

"yes" and "differs" mean the feature works; "differs" says how it is different on
that engine. "no" means the engine does not have it and the screens leave it out.
An answer is what the driver declares for its engine family; which engine versions
the drivers have been proven on is written in `docs/DRIVER-MODEL.md`.

| Feature | MariaDB / MySQL | PostgreSQL |
|---|---|---|
| Browse the tree of objects | yes | yes |
| Read a table: page, sort, filter | yes | yes |
| Run SQL under a time limit and a row limit | yes | yes |
| Stop a running statement | yes | yes |
| List the running statements | differs: Without the PROCESS right a user sees only the statements of their own connections. | yes |
| Show an object's parts and facts, and the groups of a container with their counts | yes | yes |
| Row count without reading the whole table | differs: The figure is the storage engine's own: exact for some engines, an estimate that may be far off for InnoDB; a view is always counted. | differs: The estimate exists only after the table has been analysed; until then the rows are counted. |
| Time limit enforced by the engine itself | differs: MariaDB ends any statement that runs past its limit; MySQL ends only SELECT statements. | yes |
| Connect through a local socket | yes | yes |
| Connect over the network with TLS | yes | yes |
| Show a table's indexes | yes | yes |
| Show a table's foreign keys | yes | yes |
| Show the foreign keys of other tables that point at a table | differs: Only the foreign keys of tables in the same database are shown. | differs: A foreign key that points at a partitioned table is shown on that table, not again on each of its partitions. |
| Show a table's check constraints | differs: Shown on MariaDB only, not on MySQL. | yes |
| Insert, change and delete rows, each shown as SQL before it runs | differs: On MariaDB only, not on MySQL; a table whose storage engine cannot roll back is changed one row at a time, and what a failed change did there stays. | yes |
| Make, change and drop tables, columns, constraints and indexes, each shown as SQL before it runs | differs: On MariaDB only, not on MySQL; a plan is one statement, which the engine makes whole or not at all, and which commits at once. | differs: A plan runs in one transaction; an index is built without CONCURRENTLY, so writes to the table wait while it is built. |
| Choose a column's place among the table's columns | differs: On MariaDB only, not on MySQL. | no: A new column always comes last; the engine has no way to choose a column's place. |
| Make an index of only the rows that meet a condition | no: The engine indexes every row of a table. | yes |
| Make an index of only the beginning of a column's values | differs: On MariaDB only, not on MySQL. | no: The engine indexes whole values, or an expression of them. |
| Rename an index | differs: On MariaDB only, not on MySQL. | yes |
| Make, replace, rename and drop views, functions, procedures, triggers and the other objects defined by a text, each shown as SQL before it runs | differs: On MariaDB only, not on MySQL; each change is one statement that commits at once, a stored routine and a trigger cannot be renamed, and the server does not refuse a drop that others depend on. | differs: A materialized view, and a trigger before version 14, are replaced by a drop and a make; a replace of a view or a trigger always asks for a confirmation, as the text sets every option anew. Each change runs in one transaction. |
| Export to an SQL file with the engine's own client program | differs: MariaDB only, not MySQL; mariadb-dump must be on this computer. | differs: pg_dump of the server's major version or newer, and 16 at least, must be on this computer; owners and rights are left out of the file. |
| Import an SQL file, after an inspection, with the engine's own client program | differs: MariaDB only, not MySQL; mariadb must be on this computer; the file does not run in one transaction, so a failure keeps what ran before it; a user with rights beyond databases is refused. | differs: psql 17.6 or newer must be on this computer; the file runs in one transaction; a superuser, or a user who may make roles, run programs or reach the server's files, is refused. |
