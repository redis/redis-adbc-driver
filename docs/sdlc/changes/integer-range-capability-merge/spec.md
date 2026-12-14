# Specification

Date: 2026-12-13. Status: implemented.
See [intent](intent.md) and [plan](plan.md).

Retain every existing optional command in its main-branch probe position. Append
V11 integer-range plans after the positive-join plan and execution commands.
Positive joins require both their advertised commands (reply indexes 22 and 23).
Integer ranges require the projection capability and their own advertisement
(index 24). Neither capability may be inferred from another command's reply.
The later join-cleanup DROP command uses index 25 and requires table-join support.
Missing and truncated replies disable the corresponding capability safely.

Retain both client flags and all automatically merged query paths. The main risk
is silently enabling an unsupported native command through an incorrect index;
name-based synthetic replies verify independently advertised commands without
opening a Redis connection.
