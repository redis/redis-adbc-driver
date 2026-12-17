# Intent: dynamic typed source windows

Date: 2026-12-17 UTC. Requestor: repository user. Base: 1b27646b7.
Status: implementation and validation in progress.

Remove the accidental 4,096-row source-conversion cap that prevents eligible
live/unmanaged Arrow writes from using an accepted 16,384-row setting. Fastest
auto should follow configured shard admission limits; module defaults still
bound normal operation. Preserve managed publication and ordinary row conversion.

See [spec](spec.md), [plan](plan.md), and
[dynamic batching](../../../arrow-dynamic-batching.md).
