"""Redis Software readback gates ClickBench timing; no database access."""
import copy
import json
import unittest

import software_api
from run import REUSE_IDENTITY, deployment_uri, loader_options, published_load, skip_repeats, system_label

FLEX = {
    "status": "active", "version": "8.8.0",
    "query_performance_factor": {"active": True, "scaling_factor": 4},
    "search": {"search-workers": 6}, "sched_policy": "mnp", "conns": 32,
    "eviction_policy": "noeviction", "tls_mode": "enabled",
    "bigstore": True, "bigstore_version": 2, "search_on_bigstore": True,
    "memory_size": 64 << 30, "bigstore_ram_size": 8 << 30, "shards_count": 1,
    "module_list": [{"module_name": "search", "semantic_version": "8.8.8"}],
}
NODES = [{"software_version": "8.2.6-58", "architecture": "aarch64", "os_version": "RHEL 9"}]
ENVIRONMENT = {"REDIS_SOFTWARE_API": "https://localhost:9443/v1", "REDIS_SOFTWARE_API_USER": "admin",
               "REDIS_SOFTWARE_API_PASSWORD": "api-secret", "REDIS_SOFTWARE_BDB_UID": "1",
               "SSL_CERT_FILE": "/fixture/ca.pem"}


class SoftwareReadback(unittest.TestCase):
    def test_flex_v2_with_search_on_disk_and_qpf4_passes(self):
        readback = software_api.check(FLEX, NODES, "flex")
        self.assertEqual(readback["qpf"], {"active": True, "scaling_factor": 4})
        self.assertEqual((readback["search_workers"], readback["sched_policy"], readback["conns"]), (6, "mnp", 32))
        self.assertEqual(readback["modules"], {"search": "8.8.8"})
        self.assertEqual(readback["software_versions"], ["8.2.6-58"])
        self.assertTrue(readback["search_on_bigstore"])

    def test_every_unmet_requirement_is_reported(self):
        cases = {
            "scaling factor 4": {"query_performance_factor": {"active": True, "scaling_factor": 2}},
            "search-workers": {"search": {"search-workers": 2}},
            "mnp": {"sched_policy": "cmp"},
            "conns": {"conns": 5},
            "noeviction": {"eviction_policy": "allkeys-lru"},
            "tls_mode": {"tls_mode": "disabled"},
            "Flex v2": {"bigstore_version": 1},
            "search_on_bigstore": {"search_on_bigstore": False},
            "active": {"status": "pending"},
        }
        for message, change in cases.items():
            with self.subTest(message), self.assertRaisesRegex(ValueError, message):
                software_api.check({**FLEX, **change}, NODES, "flex")
        with self.assertRaisesRegex(ValueError, "nodes"):
            software_api.check(FLEX, [], "flex")

    def test_storage_must_match_database_kind(self):
        with self.assertRaisesRegex(ValueError, "RAM run"):
            software_api.check(FLEX, NODES, "ram")
        ram = {**FLEX, "bigstore": False, "bigstore_version": None, "search_on_bigstore": False}
        self.assertFalse(software_api.check(ram, NODES, "ram")["bigstore"])
        with self.assertRaisesRegex(ValueError, "bigstore is not enabled"):
            software_api.check(ram, NODES, "flex")

    def test_environment_and_readback_exclude_credentials(self):
        config = software_api.config_from_environment(ENVIRONMENT)
        self.assertEqual(config["cafile"], "/fixture/ca.pem")
        paths = []

        def fetcher(config, path):
            paths.append(path)
            return NODES if path == "/nodes" else FLEX

        readback = software_api.verify(config, "flex", fetcher=fetcher)
        self.assertEqual(paths[0], f"/bdbs/1?fields={software_api.FIELDS}")
        self.assertNotIn("api-secret", json.dumps(readback))
        for missing in ("REDIS_SOFTWARE_API_PASSWORD", "REDIS_SOFTWARE_BDB_UID"):
            with self.subTest(missing), self.assertRaisesRegex(ValueError, missing):
                software_api.config_from_environment({k: v for k, v in ENVIRONMENT.items() if k != missing})
        with self.assertRaisesRegex(ValueError, "https"):
            software_api.config_from_environment({**ENVIRONMENT, "REDIS_SOFTWARE_API": "http://localhost:8080/v1"})


class SoftwareDeployment(unittest.TestCase):
    def test_software_uses_local_redis_uri_only(self):
        local = {"REDIS_URI": "rediss://default:p@localhost:12000/0"}
        self.assertEqual(deployment_uri("software", local), local["REDIS_URI"])
        with self.assertRaises(ValueError):
            deployment_uri("software", {"REDIS_URI": "rediss://default:p@db.example.com:12000/0"})
        with self.assertRaises(ValueError):
            deployment_uri("software", {"REDIS_CLOUD_URI": local["REDIS_URI"]})

    def test_labels(self):
        self.assertEqual(system_label("software", "flex"), "Redis Software Flex + Redis ADBC")
        self.assertEqual(system_label("software", "ram"), "Redis Software + Redis ADBC")
        self.assertEqual(system_label("cloud", "ram"), "Redis Cloud + Redis ADBC")

    def test_loader_connections_carry_the_load_statement_deadline(self):
        options = loader_options("rediss://localhost:12000", "flex", 21600)
        self.assertEqual(options["adbc.redis.statement_timeout"], "21600")
        self.assertEqual(options["adbc.redis.flex"], "true")
        self.assertEqual(options["adbc.redis.aggregate_pushdown"], "exact")
        self.assertEqual(loader_options("u", "ram", 0)["adbc.redis.statement_timeout"], "0")
        self.assertEqual(loader_options("u", "ram", 90.5)["adbc.redis.statement_timeout"], "90.5")
        for invalid in (-1, float("inf"), float("nan")):
            with self.subTest(invalid), self.assertRaises(ValueError):
                loader_options("u", "flex", invalid)

    def test_only_a_first_trial_query_deadline_skips_repeats(self):
        self.assertTrue(skip_repeats(True, {"trial": 1, "error_type": "QueryDeadline"}))
        self.assertFalse(skip_repeats(False, {"trial": 1, "error_type": "QueryDeadline"}))
        for record in ({"trial": 1, "error_type": "MemoryLimit"}, {"trial": 1, "seconds": 2.0},
                       {"trial": 2, "error_type": "QueryDeadline"}):
            with self.subTest(record):
                self.assertFalse(skip_repeats(True, record))


IDENTITY = {"storage": "flex", "requested_rows": 10, "driver_commit": "abc", "driver_binary_sha256": "d",
            "upstream_commit": "u", "schema_sha256": "s", "arrow_schema_sha256": "a",
            "source_fingerprint": {"bytes": 1, "row_groups": [10]}}
PUBLISHED = {"trials": [], "metadata": {**IDENTITY, "load_strategy": "managed-streams", "loaded_rows": 10,
             "namespace": "clickbench_0123456789ab", "preserve_owned_data": False,
             "stream_load": {"acknowledged_rows": 10, "workers": [
                 {"phase": "published", "worker_finished": True, "cancel_requested": False,
                  "acknowledged_rows": 10, "source_complete_seconds": 5.0, "publication_ack_seconds": 9.5}]}}}


class ReusePublishedLoad(unittest.TestCase):
    def test_fully_published_untimed_load_is_reused(self):
        reuse = published_load(PUBLISHED, {**IDENTITY, "namespace": "clickbench_ffffffffffff"})
        self.assertEqual(reuse, {"namespace": "clickbench_0123456789ab", "rows": 10,
                                 "publication_seconds": 9.5, "source_complete_seconds": 5.0})

    def test_identity_must_match(self):
        for key in REUSE_IDENTITY:
            with self.subTest(key), self.assertRaisesRegex(ValueError, key):
                published_load(PUBLISHED, {**IDENTITY, key: "other"})

    def test_partial_uncertain_timed_or_cleaned_loads_are_refused(self):
        def changed(edit):
            previous = copy.deepcopy(PUBLISHED)
            edit(previous)
            return previous
        worker = lambda p: p["metadata"]["stream_load"]["workers"][0]
        cases = {
            "batches": lambda p: p["metadata"].update(load_strategy="batches"),
            "timed": lambda p: p["trials"].append({"query": 1}),
            "cleaned": lambda p: p["metadata"].update(cleaned_up=True),
            "uncertain": lambda p: p["metadata"].update(preserve_owned_data=True),
            "partial": lambda p: p["metadata"]["stream_load"].update(acknowledged_rows=9),
            "loaded": lambda p: p["metadata"].update(loaded_rows=0),
            "unpublished": lambda p: worker(p).update(phase="source_complete_awaiting_append_ack"),
            "unfinished": lambda p: worker(p).update(worker_finished=False),
            "cancelled": lambda p: worker(p).update(cancel_requested=True),
            "worker rows": lambda p: worker(p).update(acknowledged_rows=9),
            "no workers": lambda p: p["metadata"]["stream_load"].update(workers=[]),
            "namespace": lambda p: p["metadata"].update(namespace="public"),
        }
        for name, edit in cases.items():
            with self.subTest(name), self.assertRaises(ValueError):
                published_load(changed(edit), IDENTITY)


if __name__ == "__main__":
    unittest.main()
