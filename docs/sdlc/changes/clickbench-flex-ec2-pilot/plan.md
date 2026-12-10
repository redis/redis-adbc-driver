# Plan

See [intent](intent.md), [spec](spec.md) and [validation](validation.md).

1. Add the Software readback and deployment mode, with unit tests.
2. Forward TLS trust paths into isolated trials.
3. Write `host-setup.sh` and `run-pilot.sh`.
4. Check the company tagging policy, then provision one c8gd.metal-48xl with
   tags in the creation request, terminate-on-shutdown and a safety stop.
5. Run the fixture and the pilot. After the first load failed at the driver's
   15-minute statement deadline, add `--load-statement-timeout`, recreate the
   database and reload.
6. After the published load's validation reached its 20-minute default, add
   `--reuse-published-result`, a longer validation limit, a deadline before
   the scheduled shutdown, and time the retained table.
7. Validate with DuckDB, export, write the manifest, upload with a scoped
   short-lived token, and verify a full SHA-256 readback.
8. Copy the records back, terminate the instance, delete its security group,
   and write the results README and this record.
