# Implementation and verification

1. Run explicitly live UPDATE and MERGE repros on RAM and verified Flex
   fixtures, including the 256 MiB storage mode described by MOD-22441.
2. Add a watched scratch-HASH fallback after the native pre-execution
   refusal. Test expiration, fields, scratch failure, and concurrent writes.
3. Run the broader paired pgdiff sweep on RAM and Flex and check for new
   server defects.
4. Open one PR and post the relevant Jira validation after merge.

See the [intent](intent.md), [specification](spec.md), and [validation](validation.md).
