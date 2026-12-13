# Verification plan

- Compare against independent SQL expectations with active 4× QPF on Redis Software.
- Exercise duplicate returns, demographic matches and promotion keys, NULL dates, missing and NULL promotions, duplicate item lookup fallback and date overflow.
- Check the harness supplies every retained TABLEJOIN key, filtered field and grouped field, including both date aliases' shared day projection and the week.
- Compare alternating full fetches on the cumulative driver. Check that the grouped method still helps when the demographics and date dimensions are large enough to exceed the warm build-cache limit.

[Intent](intent.md) · [Specification](spec.md)
