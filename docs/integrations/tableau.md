# Tableau with Redis Arrow Flight

Tableau Desktop connects to Redis SQL tables through the companion Redis Arrow
Flight server and Tableau's **Other Databases (JDBC)** connector. The JDBC URL
uses the Flight listener's host and port. Start with the
[Redis Arrow Flight Tableau guide](https://redis.github.io/redis-apache-arrow-flight/docs/integrations/tableau/)
for server setup, sample data and cleanup. For OLAP workloads, configure the
Redis backend explicitly for managed ownership and use its managed schema.

## Connect and verify

1. In the Redis Arrow Flight checkout, run
   `make bin/flight-sql-jdbc-driver-19.0.0.jar`.
2. Copy the JAR into Tableau's JDBC driver directory and restart Tableau.
   On macOS the directory is `~/Library/Tableau/Drivers/`.
   [JDBC driver locations by platform](https://help.tableau.com/current/pro/desktop/en-us/examples_otherdatabases_jdbc.htm)
3. Under **To a Server**, open **Other Databases (JDBC)**. For a local,
   unauthenticated Flight listener, use
   `jdbc:arrow-flight-sql://localhost:8815/?useEncryption=false`.
   Select the generic **SQL-92** dialect and sign in with empty credentials
   for this local example.
4. Select catalog `redis` and the schema containing your table. For the
   companion guide's sample, select `public`, add `flight_tool_sample`, and
   click **Update Now**. The preview should show three rows with a NULL label
   on row 2.

The November 3, 2026 validation used Tableau Desktop Free Edition 2026.3,
Flight SQL JDBC 19.0.0, and Redis Open Source 8.6.2 with Search. It verified
connection, catalog/schema/table/column discovery, and a three-row preview.
Worksheets, joins, extracts, dashboards, Tableau write-back, and TLS and
authentication were outside that run's scope.
[Validation record](https://redis.github.io/redis-apache-arrow-flight/docs/validation/2026-11-03-flight-integrations/)
