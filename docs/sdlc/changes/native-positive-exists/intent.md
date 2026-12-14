# Count preserved rows once after positive membership

TPC-H Q4 currently copies the filtered orders and tests their keys against projected lineitem pages. A bounded native build can retain the filtered orders, exchange only positive membership bitmap partials, and count the original order groups after these partials are combined.
