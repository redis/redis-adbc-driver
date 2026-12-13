# Preserve positional rows across derived window inputs

On December 13, the Q51 benchmark still spent most of its time in driver
execution after the module grouped both sales arms. The driver held the arms
by position, expanded each into maps for the full join, and built more maps
at subsequent window and ordering stages. Keep the existing row positions
available to all eligible stages.

[Specification](spec.md) · [Verification plan](plan.md)
