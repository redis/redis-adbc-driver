# Redis-style Arrow command migration: intent

Date: 2026-12-16. Requestor: repository user. Status: implementation and validation.
Base: driver `72c3c7f7`; module API merged in apachearrow-module PR #109.

Update runtime calls, capability discovery, direct-refusal matching, publication
functions and integration fixtures to use the module's Redis-style command names.
Preserve payloads, snapshot ownership, acknowledged write counts and non-replay
rules. Historical benchmark sources and results remain unchanged.

See [spec](spec.md) and [plan](plan.md). No merge approval is inferred.
