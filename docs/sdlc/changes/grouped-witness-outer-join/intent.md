# Reduce join rows before witness scans

TPC-H Q21 decodes the lineitem, supplier, nation, and order join inputs before
using Arrow's compact correlated witnesses. Apply compatible outer join
filters and count duplicate rows in the module. The driver can then test a
witness once per group and add its exact multiplicity.

[Specification](spec.md) · [Plan](plan.md)
