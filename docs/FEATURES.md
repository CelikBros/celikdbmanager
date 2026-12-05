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
