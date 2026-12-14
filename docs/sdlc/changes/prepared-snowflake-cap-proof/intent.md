# Avoid oversize prepared snowflake attempts

TPC-DS Q72 can decode a substantial part of its dimensions for a prepared Arrow aggregate before the first oversized dimension trips the preparation cap. The ordinary streamed join then reads those dimensions again. Establish an exact input bound before reading either copy.

[Specification](spec.md) · [Verification](plan.md)
