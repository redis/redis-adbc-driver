# Flex application indexes above 16,383 documents

On 2026-12-29, the repository maintainer requested a native RAM/Flex reproduction
at 16,384 indexed documents and a driver fix. The starting revision is
`98283553` (PR #1255). SQL that uses an application-owned Search index must
keep its FILTER and prefix rules at this cardinality. The native INKEYS issue
is tracked in [MOD-21916](https://redislabs.atlassian.net/browse/MOD-21916).

See the [contract](spec.md), [plan](plan.md) and [validation](validation.md).
