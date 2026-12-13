# Finish proven positive EXISTS keys once

TPC-H Q4's projected witness resends keys across six waves, although a key that already passed its exact date filter cannot change the EXISTS result. Later requests can omit such keys and pages without outstanding candidates.
