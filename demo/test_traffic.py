# SPDX-License-Identifier: AGPL-3.0-only
# SPDX-FileCopyrightText: 2026 JAZO

"""Tests of demo/traffic.py, without network: httpx.MockTransport stands in for
the gateway. Run with `make test-demo` (python3 -m unittest, httpx required)."""
import contextlib
import io
import json
import pathlib
import tempfile
import threading
import time
import unittest

import httpx

import traffic

KEY_A = "sk-test-SECRET-equipe-a-0123456789"
KEY_B = "sk-test-SECRET-equipe-b-9876543210"


class Recorder:
    """MockTransport handler: records each request, answers like LiteLLM."""

    def __init__(self, status=200, body=None):
        self.status = status
        self.body = body
        self.requests = []
        self.lock = threading.Lock()

    def __call__(self, request: httpx.Request) -> httpx.Response:
        with self.lock:
            self.requests.append((time.monotonic(), request))
        if self.status >= 400:
            return httpx.Response(self.status, text=self.body or "refus")
        return httpx.Response(200, json={"choices": [], "usage": {"total_tokens": 10}})

    def by_key(self, key):
        return [r for _, r in self.requests if r.headers.get("authorization") == f"Bearer {key}"]


def run_main(argv, transport):
    out, err = io.StringIO(), io.StringIO()
    with contextlib.redirect_stdout(out), contextlib.redirect_stderr(err):
        code = traffic.main(argv, transport=transport)
    return code, out.getvalue(), err.getvalue()


class ScenarioTest(unittest.TestCase):
    def setUp(self):
        self.tmp = tempfile.TemporaryDirectory()
        self.dir = pathlib.Path(self.tmp.name)
        (self.dir / "a.key").write_text(KEY_A + "\n")
        (self.dir / "b.key").write_text(KEY_B + "\n")

    def tearDown(self):
        self.tmp.cleanup()

    def scenario(self, phases):
        path = self.dir / "scenario.json"
        path.write_text(json.dumps({"phases": phases}))
        return str(path)

    def stream(self, key_file="a.key", rps=2, **extra):
        s = {"key_file": key_file, "model": "chat-default", "rps": rps, "max_tokens": 16}
        s.update(extra)
        return s

    def test_rate_two_per_second_for_three_seconds(self):
        rec = Recorder()
        path = self.scenario([{"name": "calme", "duration_s": 3, "streams": [self.stream()]}])
        code, out, _ = run_main(["--scenario", path], httpx.MockTransport(rec))
        self.assertEqual(code, 0)
        self.assertLessEqual(abs(len(rec.requests) - 6), 1, out)
        body = json.loads(rec.requests[0][1].content)
        self.assertEqual(body["model"], "chat-default")
        self.assertEqual(body["max_tokens"], 16)
        self.assertEqual(rec.requests[0][1].url.path, "/v1/chat/completions")

    def test_streams_of_a_phase_run_together(self):
        rec = Recorder()
        path = self.scenario([{"name": "pointe", "duration_s": 2, "streams": [
            self.stream("a.key", 2), self.stream("b.key", 2)]}])
        start = time.monotonic()
        code, _, _ = run_main(["--scenario", path], httpx.MockTransport(rec))
        elapsed = time.monotonic() - start
        self.assertEqual(code, 0)
        self.assertLess(elapsed, 3.5, "the two streams of a phase must run concurrently")
        self.assertLessEqual(abs(len(rec.by_key(KEY_A)) - 4), 1)
        self.assertLessEqual(abs(len(rec.by_key(KEY_B)) - 4), 1)
        # Both streams start at the beginning of the phase.
        first_b = min(t for t, r in rec.requests if r.headers["authorization"] == f"Bearer {KEY_B}")
        self.assertLess(first_b - start, 1.0)

    def test_phases_run_in_order(self):
        rec = Recorder()
        path = self.scenario([
            {"name": "un", "duration_s": 1, "streams": [self.stream("a.key", 2)]},
            {"name": "deux", "duration_s": 1, "streams": [self.stream("b.key", 2)]},
        ])
        code, _, _ = run_main(["--scenario", path], httpx.MockTransport(rec))
        self.assertEqual(code, 0)
        last_a = max(t for t, r in rec.requests if r.headers["authorization"] == f"Bearer {KEY_A}")
        first_b = min(t for t, r in rec.requests if r.headers["authorization"] == f"Bearer {KEY_B}")
        self.assertLess(last_a, first_b)

    def test_end_user_becomes_customer_header(self):
        rec = Recorder()
        path = self.scenario([{"name": "calme", "duration_s": 1, "streams": [
            self.stream("a.key", 2, end_user="alice@example.org"), self.stream("b.key", 2)]}])
        code, _, _ = run_main(["--scenario", path], httpx.MockTransport(rec))
        self.assertEqual(code, 0)
        self.assertTrue(rec.by_key(KEY_A))
        for r in rec.by_key(KEY_A):
            self.assertEqual(r.headers["x-litellm-customer-id"], "alice@example.org")
        for r in rec.by_key(KEY_B):
            self.assertNotIn("x-litellm-customer-id", r.headers)

    def test_summary_counts_requests_errors_tokens_per_stream(self):
        ok, refused = Recorder(), Recorder(status=401, body="Team=equipe-b is blocked")

        def handler(request):
            if request.headers["authorization"] == f"Bearer {KEY_B}":
                return refused(request)
            return ok(request)

        path = self.scenario([{"name": "calme", "duration_s": 1, "streams": [
            self.stream("a.key", 3), self.stream("b.key", 2)]}])
        code, out, err = run_main(["--scenario", path], httpx.MockTransport(handler))
        self.assertEqual(code, 1, "an error fails the run without --tolerate-errors")
        n_a, n_b = len(ok.requests), len(refused.requests)
        self.assertIn(f"calme, flux 1 (a.key, chat-default) : {n_a} requêtes, {n_a} réussies, 0 erreurs, "
                      f"0 sautées, {10 * n_a} jetons", out)
        self.assertIn(f"calme, flux 2 (b.key, chat-default) : {n_b} requêtes, 0 réussies, {n_b} erreurs, "
                      "0 sautées, 0 jetons", out)
        self.assertIn(f"terminé : {n_a + n_b} requêtes, {n_a} réussies, {n_b} erreurs, 0 sautées, "
                      f"{10 * n_a} jetons", out)
        self.assertNotIn("sans réponse", out)
        self.assertIn("erreur 401", err)

    def test_in_flight_bound_skips_and_counts(self):
        # Each answer takes 0.7 s; 10 rps for 1 s schedules 10 requests, of
        # which at most max_in_flight may be waiting at any time.
        lock = threading.Lock()
        state = {"now": 0, "max": 0, "calls": 0}

        def slow(request):
            with lock:
                state["now"] += 1
                state["calls"] += 1
                state["max"] = max(state["max"], state["now"])
            time.sleep(0.7)
            with lock:
                state["now"] -= 1
            return httpx.Response(200, json={"usage": {"total_tokens": 10}})

        path = self.scenario([{"name": "pointe", "duration_s": 1, "streams": [
            self.stream(rps=10, max_in_flight=2)]}])
        code, out, _ = run_main(["--scenario", path], httpx.MockTransport(slow))
        self.assertEqual(code, 0, "a skipped request is not an error")
        self.assertLessEqual(state["max"], 2)
        sent, skipped = state["calls"], 10 - state["calls"]
        self.assertGreaterEqual(skipped, 5)
        self.assertIn(f"pointe, flux 1 (a.key, chat-default) : 10 requêtes, {sent} réussies, 0 erreurs, "
                      f"{skipped} sautées, {10 * sent} jetons", out)
        self.assertIn(f"terminé : 10 requêtes, {sent} réussies, 0 erreurs, {skipped} sautées", out)

    def test_default_in_flight_bound_is_two(self):
        lock = threading.Lock()
        state = {"now": 0, "max": 0}

        def slow(request):
            with lock:
                state["now"] += 1
                state["max"] = max(state["max"], state["now"])
            time.sleep(1.0)  # longer than the phase: the first two sends always overlap
            with lock:
                state["now"] -= 1
            return httpx.Response(200, json={"usage": {"total_tokens": 1}})

        path = self.scenario([{"name": "pointe", "duration_s": 1, "streams": [self.stream(rps=10)]}])
        code, out, _ = run_main(["--scenario", path], httpx.MockTransport(slow))
        self.assertEqual(code, 0)
        self.assertEqual(state["max"], 2)
        self.assertRegex(out, r"10 requêtes, \d+ réussies, 0 erreurs, [1-9]\d* sautées")

    def test_tolerate_errors(self):
        rec = Recorder(status=500)
        path = self.scenario([{"name": "calme", "duration_s": 1, "streams": [self.stream()]}])
        code, out, _ = run_main(["--scenario", path, "--tolerate-errors"], httpx.MockTransport(rec))
        self.assertEqual(code, 0)
        self.assertIn("erreurs", out)

    def test_key_cut_by_truncation_not_printed(self):
        # A key that does not start with sk- is hidden by exact match only:
        # the body must be redacted before it is cut to 160 characters.
        key = "plainkey-SECRET-0123456789abcdefghijklmnop"
        (self.dir / "c.key").write_text(key + "\n")
        rec = Recorder(status=401, body="x" * 140 + key)
        path = self.scenario([{"name": "calme", "duration_s": 1, "streams": [self.stream("c.key")]}])
        code, out, err = run_main(["--scenario", path], httpx.MockTransport(rec))
        self.assertEqual(code, 1)
        self.assertIn("erreur 401", err)
        self.assertNotIn("SECRET", out + err)

    def assert_refused(self, argv, fragment):
        rec = Recorder()
        code, out, err = run_main(argv, httpx.MockTransport(rec))
        self.assertEqual(code, 2)
        self.assertEqual(rec.requests, [], "nothing may be sent before validation")
        self.assertIn(fragment, err)
        self.assertNotIn("Traceback", err)
        return out + err

    def test_missing_key_file(self):
        path = self.scenario([{"name": "calme", "duration_s": 1, "streams": [
            self.stream(), self.stream("absent.key")]}])
        self.assert_refused(["--scenario", path], "fichier de clé introuvable")

    def test_phase_without_streams(self):
        path = self.scenario([
            {"name": "calme", "duration_s": 1, "streams": [self.stream()]},
            {"name": "vide", "duration_s": 1, "streams": []},
        ])
        self.assert_refused(["--scenario", path], "phase « vide » : aucun flux")

    def test_non_positive_rps(self):
        for rps in (0, -1):
            with self.subTest(rps=rps):
                path = self.scenario([{"name": "calme", "duration_s": 1, "streams": [self.stream(rps=rps)]}])
                self.assert_refused(["--scenario", path], "rps doit être un nombre positif")

    def test_other_invalid_scenarios(self):
        cases = [
            ({"phases": []}, "aucune phase"),
            ({"phases": [{"name": "x", "duration_s": 0, "streams": [self.stream()]}]}, "duration_s"),
            ({"phases": [{"name": "x", "duration_s": 1, "streams": [self.stream(rps=True)]}]}, "rps"),
            ({"phases": [{"name": "x", "duration_s": 1, "streams": [self.stream(max_tokens=0)]}]}, "max_tokens"),
            ({"phases": [{"name": "x", "duration_s": 1, "streams": [self.stream(modele="x")]}]}, "champ inconnu"),
            ({"phases": [{"name": "x", "duration_s": 1, "streams": [self.stream(end_user=3)]}]}, "end_user"),
            ({"phases": [{"name": "x", "duration_s": 1, "streams": [self.stream(max_in_flight=0)]}]}, "max_in_flight doit être un entier positif"),
            ({"phases": [{"name": "x", "duration_s": 1, "streams": [self.stream(max_in_flight=1.5)]}]}, "max_in_flight doit être un entier positif"),
            ({"phases": [{"name": "x", "duration_s": 1, "streams": [self.stream(max_in_flight=True)]}]}, "max_in_flight doit être un entier positif"),
        ]
        for doc, fragment in cases:
            with self.subTest(fragment=fragment):
                path = self.dir / "bad.json"
                path.write_text(json.dumps(doc))
                self.assert_refused(["--scenario", str(path)], fragment)
        (self.dir / "broken.json").write_text("{")
        self.assert_refused(["--scenario", str(self.dir / "broken.json")], "JSON invalide")
        self.assert_refused(["--scenario", str(self.dir / "nowhere.json")], "scénario illisible")

    def test_scenario_excludes_single_stream_options(self):
        path = self.scenario([{"name": "calme", "duration_s": 1, "streams": [self.stream()]}])
        for extra in (["--rps", "1"], ["--duration", "5"], ["--model", "m"], ["--key-file", "a.key"],
                      ["--max-tokens", "10"]):
            with self.subTest(option=extra[0]):
                self.assert_refused(["--scenario", path] + extra, f"{extra[0]} ne s'utilise pas avec --scenario")

    def test_key_never_printed(self):
        # LiteLLM may echo the key it refused; the generator must not repeat it.
        rec = Recorder(status=401, body=f"Authentication Error, Invalid key {KEY_A} / {KEY_B}")
        path = self.scenario([{"name": "calme", "duration_s": 1, "streams": [
            self.stream("a.key"), self.stream("b.key")]}])
        code, out, err = run_main(["--scenario", path], httpx.MockTransport(rec))
        self.assertEqual(code, 1)
        self.assertTrue(rec.requests)
        for key in (KEY_A, KEY_B):
            self.assertNotIn(key, out)
            self.assertNotIn(key, err)
        self.assertNotIn("SECRET", out + err)
        # Refusals before any send do not print it either.
        bad = self.scenario([{"name": "calme", "duration_s": 1, "streams": [self.stream(rps=0)]}])
        text = self.assert_refused(["--scenario", bad], "rps")
        self.assertNotIn("SECRET", text)


class SingleStreamTest(unittest.TestCase):
    """Without --scenario, the generator behaves as before J3a."""

    def setUp(self):
        self.tmp = tempfile.TemporaryDirectory()
        self.home = pathlib.Path(self.tmp.name)
        self.key = self.home / "k.key"
        self.key.write_text(KEY_A + "\n")
        self.admin = self.home / "clusters" / "jazo" / "admin.key"
        self.admin.parent.mkdir(parents=True)
        self.admin.write_text(KEY_B + "\n")
        self._env = traffic.os.environ.copy()
        traffic.os.environ["JAZO_HOME"] = str(self.home)
        traffic.os.environ.pop("JAZO_API_KEY", None)

    def tearDown(self):
        traffic.os.environ.clear()
        traffic.os.environ.update(self._env)
        self.tmp.cleanup()

    def test_defaults_and_key_file(self):
        rec = Recorder()
        code, out, _ = run_main(["--key-file", str(self.key), "--rps", "2", "--duration", "1"],
                                httpx.MockTransport(rec))
        self.assertEqual(code, 0)
        self.assertEqual(len(rec.requests), 2)
        req = rec.requests[0][1]
        self.assertEqual(req.headers["authorization"], f"Bearer {KEY_A}")
        self.assertNotIn("x-litellm-customer-id", req.headers)
        self.assertEqual(str(req.url), "https://api.127.0.0.1.sslip.io:8443/v1/chat/completions")
        body = json.loads(req.content)
        self.assertEqual((body["model"], body["max_tokens"]), ("chat-default", 48))
        self.assertIn("terminé : 2 ok, 0 erreurs, 20 jetons", out)

    def test_key_from_environment_then_admin_key(self):
        rec = Recorder()
        traffic.os.environ["JAZO_API_KEY"] = "sk-from-env"
        run_main(["--rps", "1", "--duration", "1", "--model", "m"], httpx.MockTransport(rec))
        self.assertEqual(rec.requests[0][1].headers["authorization"], "Bearer sk-from-env")
        self.assertEqual(json.loads(rec.requests[0][1].content)["model"], "m")
        del traffic.os.environ["JAZO_API_KEY"]
        rec = Recorder()
        run_main(["--rps", "1", "--duration", "1"], httpx.MockTransport(rec))
        self.assertEqual(rec.requests[0][1].headers["authorization"], f"Bearer {KEY_B}")

    def test_errors_fail_unless_tolerated(self):
        code, out, err = run_main(["--rps", "1", "--duration", "1"], httpx.MockTransport(Recorder(status=401)))
        self.assertEqual(code, 1)
        self.assertIn("terminé : 0 ok, 1 erreurs, 0 jetons", out)
        self.assertIn("erreur 401", err)
        code, _, _ = run_main(["--rps", "1", "--duration", "1", "--tolerate-errors"],
                              httpx.MockTransport(Recorder(status=401)))
        self.assertEqual(code, 0)

    def test_error_body_redacted(self):
        body = f"clé refusée : {KEY_A} (voir aussi sk-other-key-42)"
        code, out, err = run_main(["--key-file", str(self.key), "--rps", "1", "--duration", "1"],
                                  httpx.MockTransport(Recorder(status=401, body=body)))
        self.assertEqual(code, 1)
        self.assertIn("erreur 401", err)
        self.assertNotIn("SECRET", out + err)
        self.assertNotIn("sk-other-key-42", out + err)

    def test_missing_admin_key(self):
        self.admin.unlink()
        rec = Recorder()
        code, out, err = run_main(["--rps", "1", "--duration", "1"], httpx.MockTransport(rec))
        self.assertEqual(code, 2)
        self.assertEqual(rec.requests, [])
        self.assertIn("clé d'API introuvable", err)
        self.assertIn("--key-file", err)
        self.assertNotIn("Traceback", err)


if __name__ == "__main__":
    unittest.main()
