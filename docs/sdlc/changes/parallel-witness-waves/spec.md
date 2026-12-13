# Bounded parallel witness reads

`REDIS_ARROW_PARALLEL_WITNESS_WAVES=1` enables the experiment for a large, single positive EXISTS with the same projected integer key and witness. Each of the two lanes uses the existing exclusive socket lease and the same caller context and snapshot pin. A lane owns its pages and witness ranges. The exact minimum and maximum ranges are merged only after both complete and the pin is valid.

If no two-worker grant is immediately available or a lane fails, the existing serial read supplies the result. Cancellation and command receipt validation use the existing paths.
