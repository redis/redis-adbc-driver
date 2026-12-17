# Release recovery and verification

1. Keep PyPI publishing disabled while the version exclusion is deployed.
2. Verify the tag exclusion and the packaged CLI smoke commands. The [initial release run](https://github.com/redis/redis-adbc-driver/actions/runs/50105713618) passed the builds, wheel clients and Flex suite, but all ten Linux distribution jobs failed at the CLI smoke step.
3. Dispatch the updated release workflow for the existing v0.0.38 tag with no test skips. Verify the stable release, attached artifacts and continued absence from PyPI.

The updated CLI smoke commands and source-field checks passed against a disposable Redis Software database after the 4x QPF setup gate. The PyPI resolver passed automatic and manual cases for v0.0.38 and a control tag.

[Intent](intent.md) · [Specification](spec.md)
