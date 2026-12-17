# Metabase with Redis Arrow Flight

Self-hosted Metabase connects to Redis SQL tables through the companion Redis
Arrow Flight server and a community Metabase driver. Start with the
[Redis Arrow Flight Metabase guide](https://redis.github.io/redis-apache-arrow-flight/docs/integrations/metabase/)
for server setup, plugin install commands, JVM flags, sample data and cleanup.
For OLAP workloads, configure the Redis backend explicitly for managed ownership
and use its managed schema.

## Connect and verify

1. Install the [community Flight SQL plugin 0.8.0](https://github.com/J0hnG4lt/metabase-flightsql-driver/releases/tag/0.8.0)
   in Metabase's writable plugins directory. It bundles Flight SQL JDBC 19.0.0.
   Apply the JVM flags for your Java version from the Flight guide and restart
   Metabase.
2. In **Admin → Databases**, add a database using **Arrow Flight SQL**.
   Set the host and port to the Flight listener as seen from Metabase.
   For the local example, use port `8815`, catalog `redis`, and disable
   encryption. With Docker Desktop and Flight running on the host, use
   `host.docker.internal` as the host.
3. Sync the database schema and confirm the sample table and its columns
   appear. With the companion guide's sample available in the session's schema,
   run this query in the SQL editor:

   ```sql
   SELECT id, label, amount FROM flight_tool_sample ORDER BY id;
   ```

   Expect IDs 1, 2 and 3, with a NULL label on row 2.

## Write through custom SQL Actions

Enable Actions in the connection details and database settings. On a disposable
table, use one custom SQL Action per INSERT, UPDATE or DELETE and verify the
result with a fresh SELECT after each action. Create and drop the fixture
through JDBC or ADBC. The native read-query endpoint can report a missing result
set for DDL, so its error alone cannot establish the resulting table state.
[Action examples and read-back](https://redis.github.io/redis-apache-arrow-flight/docs/integrations/metabase/#write-example-with-read-back)

The November 3, 2026 validation used Metabase 0.64.2.9, plugin 0.8.0, and Redis
Open Source 8.6.2 with Search. The application API verified schema sync, native
SQL reads, generated filters and grouped counts, and custom SQL Actions with
read-back. Browser dashboards, TLS and authentication were outside that run's
scope.
[Validation record](https://redis.github.io/redis-apache-arrow-flight/docs/validation/2026-11-03-flight-integrations/)
