# Leading row key range proof

- Recognize the SQL row-ordering form whose first comparison uses a
  byte-exact physical key and whose equality branch uses that same
  endpoint. A lower and an upper bound with the same leading key
  restrict the lookup to that key.
- Recheck the original row predicate, including trailing fields, strict
  comparisons, and expressions with evaluation effects. Trailing
  expressions only run at the boundary key under the ordinary SQL rules.
- Keep the original key request budgets and the application-index
  proof limit of 16,383 documents. Differing endpoints, padding-sensitive
  keys, and preceding expressions keep ordinary planning.

See the [intent](intent.md), [plan](plan.md), and [validation](validation.md).
