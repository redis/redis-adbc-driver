# Eligibility and SQL semantics

`REDIS_ARROW_LOCAL_JOIN_DISJUNCTION=1` enables the experiment. Each eligible disjunction has at most eight arms, each with at most sixteen conjunction terms from the existing safe common-predicate grammar. A table gets a derived disjunction only when every arm contributes at least one predicate on it. The existing nullable-side and join-boundary checks still apply.

Small literal membership lists inside an arm use the existing Search union builder. The complete derived disjunction is rechecked after Search, and the original SQL disjunction still runs on joined rows.

Search planning tries the complete bounded local arms first. It can still use a wider single-column union if some arm cannot be expressed in the index.
