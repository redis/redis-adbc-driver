# Verification plan

- Check that the order admission gate accepts only ascending row ID.
- Compare the Q22-shaped grouped output and derived scan order with
  filtering enabled and disabled on verified Redis Software.
- Confirm that anti-membership reduces HASH IPC and preserves the
  existing unordered path and residual error behavior.
- Record canonical Q22 timings and activation on dedicated EC2.

[Intent](intent.md) · [Specification](spec.md)
