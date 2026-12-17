# Contract

See [intent](intent.md) and [plan](plan.md).

The public database/connection option accepts auto or 1..16384. Discovery accepts
row ceilings 128..16384, including 8192 and 16384, and rejects 16385. Fastest auto
remains 4096 and standard auto 128. Live/unmanaged conversion windows stay 4096;
a larger preference does not promise larger driver commands. Existing byte and
cell clamping remains authoritative. A 105-field request with a 16384-row
preference fits the discovered 2,097,152-value / 16-MiB budgets at the negotiation
layer; encoding and source windows still constrain execution. Update the driver
before advertising a larger module cap. No storage, ACL or wire changes.
