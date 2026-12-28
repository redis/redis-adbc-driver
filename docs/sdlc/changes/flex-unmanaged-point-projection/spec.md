# Point-read contract

Flex runs its existing source definition, catalog and singleton Search
membership checks before fetching rows and retains the checks before yielding
the page. An ambiguous large-HASH membership miss still fails the read.

An eligible point read fetches the fields needed for projection, filters, DML
expressions and `RETURNING` through the existing bounded projection reader.
The reader retains complete-HASH fallbacks for all-NULL results and direct
native permission refusals. Foreign discovery, full scans and retained
partitions keep their existing fetch selection.

See the [intent](intent.md) and [plan](plan.md).
