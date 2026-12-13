# Apply ordered limits over pure prefix windows

In the December 13 matched Q51 run, the driver evaluated 122,464 outer
running extrema while fetching 100 final rows. Only about 30 ms of the
658.61 ms median was measured as Redis request time. The client can skip
later window work after observing enough qualifying ordered rows.

[Specification](spec.md) · [Verification plan](plan.md)
