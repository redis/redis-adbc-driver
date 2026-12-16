# Scanner cache reuse plan and evidence

See [intent](intent.md) and [spec](spec.md).

1. Inspect recent run logs and cache visibility (done).
2. Add default-branch warming and improve ccache portability/save timing (done).
3. Validation: actionlint passed for the new workflow; all action YAML parsed;
   35 existing `test_ci_*.py` regression tests passed; `git diff --check` passed.
   Live warming remains pending until the change reaches GitHub.

## Observations

[Test 49907665864](https://github.com/redis/redis-adbc-driver/actions/runs/49907665864)
used Ubuntu ARM image 20261207.207.1 and hit scanner fingerprint `126f9cf…`.
[Test 49912842186](https://github.com/redis/redis-adbc-driver/actions/runs/49912842186)
used image 20261213.212.1 and missed fingerprint `2b2cac7…`. Its build identified
GNU C/C++ 13.3.0. The prior version banners were not logged, so the exact compiler
or linker banner difference cannot be recovered from these logs. Do not attribute
this specifically to copyright text or an ABI change.

The cache API on 2026-12-16 showed the newer binary and compiler caches only under
PR merge refs (1168, 1174, 1176); main held only the older scanner fingerprints.
PRs cannot reuse sibling PR caches. The compiler cache fallback therefore missed
even though another PR had built the same scanner. Existing nightly tests can seed
main, but do not keep up with a daytime runner rollout.

The latest scanner miss/build/save spanned 21:48:49–21:59:13 UTC. Compiler output
archives were about 33 MB compressed; this alone does not prove eviction. Retain
the existing size ceiling.

## Review

No driver/runtime behavior, Redis environment, permissions, or binary compatibility
checks change. Actual new-workflow hit rates and compiler object statistics remain
unmeasured until CI runs. No measured speedup is claimed.
