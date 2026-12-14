# Filter join inputs with necessary local disjunctions

TPC-H Q19 repeats its join and shipping conditions across three branches. Existing join planning exposes common conditions but loses the association among brand, container and size when it narrows the part input. Keeping those associations in an input-local predicate can reduce candidate keys and fact rows before the join.
