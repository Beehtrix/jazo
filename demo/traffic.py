#!/usr/bin/env python3
# SPDX-License-Identifier: AGPL-3.0-only
# SPDX-FileCopyrightText: 2026 JAZO
"""Traffic generator: sends a steady stream of chat requests so that the Grafana
dashboards have something to show during a demo.

    python3 demo/traffic.py --rps 0.5 --duration 300
    python3 demo/traffic.py --key-file equipe-b.key --model chat-default
    python3 demo/traffic.py --scenario demo/scenarios/demo.json

The key is read from --key-file, else from JAZO_API_KEY, else from the admin key
of the jazo state directory. Ctrl-C (or SIGTERM) stops the run and prints the summary.

With --scenario, a JSON file describes phases played one after the other, each
with streams that run together:
    {"phases": [{"name", "duration_s", "streams": [{"key_file", "model", "rps",
                                                    "max_tokens", "end_user",
                                                    "max_in_flight"}]}]}
key_file is relative to the scenario file; max_tokens (default 48), end_user
(sent as the x-litellm-customer-id header) and max_in_flight (default 2) are
optional. A stream never has more than max_in_flight requests waiting for an
answer: a request due while the bound is reached is skipped, and counted as
such. The scenario is checked, key files included, before any request;
--rps, --duration, --model, --key-file and --max-tokens are then refused.
Keys are never printed. Python 3.9 or later.

Exit code: 1 when a request failed, unless --tolerate-errors is given (a few
failures are expected while the platform moves a GPU between tenants): the run
then goes on, counts them, reports the count in its summary and exits 0.
Exit code 2: invalid options or scenario, nothing was sent.
"""
from __future__ import annotations

import argparse
import dataclasses
import json
import os
import pathlib
import random
import re
import signal
import sys
import threading
import time

import httpx

PROMPTS = [
    "Résume en une phrase le rôle d'une DSI.",
    "Donne trois risques d'envoyer des données clients à un service externe.",
    "Explique en deux phrases ce qu'est un modèle de langage.",
    "Rédige un objet d'e-mail pour une réunion de lancement de projet.",
    "Liste trois questions à poser avant un audit de sécurité.",
    "Traduis en anglais : la plateforme est installée chez le client.",
    "Quelle est la différence entre authentification et autorisation ?",
    "Propose un nom de projet interne pour un assistant documentaire.",
]

# Defaults of the single-stream mode; None in argparse tells "not given" apart.
DEFAULT_MODEL = "chat-default"
DEFAULT_RPS = 0.5
DEFAULT_DURATION = 300
DEFAULT_MAX_TOKENS = 48
# Requests of one scenario stream waiting for an answer, at most.
DEFAULT_MAX_IN_FLIGHT = 2

# LiteLLM keys (sk-…), as a refusal message may echo them.
KEY_PATTERN = re.compile(r"sk-[A-Za-z0-9_\-.]+")


def redact(text: str, keys) -> str:
    """Hides the given keys, then anything shaped like a LiteLLM key."""
    for k in keys:
        if k:
            text = text.replace(k, "***")
    return KEY_PATTERN.sub("sk-***", text)


def state_dir(cluster: str) -> pathlib.Path:
    home = os.environ.get("JAZO_HOME") or str(pathlib.Path.home() / ".jazo")
    return pathlib.Path(home) / "clusters" / cluster


class ScenarioError(Exception):
    """Invalid scenario; the message is in French and never contains a key."""


@dataclasses.dataclass
class Stream:
    label: str
    key: str = dataclasses.field(repr=False)
    model: str
    rps: float
    max_tokens: int
    end_user: str | None
    max_in_flight: int = DEFAULT_MAX_IN_FLIGHT
    requests: int = 0  # due by the schedule: sent + skipped
    ok: int = 0
    err: int = 0
    skipped: int = 0
    tokens: int = 0
    slots: threading.Semaphore = dataclasses.field(init=False, repr=False)

    def __post_init__(self):
        self.slots = threading.Semaphore(self.max_in_flight)


@dataclasses.dataclass
class Phase:
    name: str
    duration_s: float
    streams: list


STREAM_FIELDS = {"key_file", "model", "rps", "max_tokens", "end_user", "max_in_flight"}
PHASE_FIELDS = {"name", "duration_s", "streams"}


def _positive_number(v) -> bool:
    return isinstance(v, (int, float)) and not isinstance(v, bool) and v > 0


def load_scenario(path: str) -> list:
    """Reads and checks a scenario, key files included; raises ScenarioError."""
    p = pathlib.Path(path)
    try:
        doc = json.loads(p.read_text())
    except OSError as e:
        raise ScenarioError(f"scénario illisible : {path} : {e.strerror}") from None
    except ValueError as e:
        raise ScenarioError(f"scénario {path} : JSON invalide : {e}") from None
    if not isinstance(doc, dict) or set(doc) != {"phases"}:
        raise ScenarioError(f"scénario {path} : un objet {{\"phases\": [...]}} est attendu")
    raw_phases = doc["phases"]
    if not isinstance(raw_phases, list) or not raw_phases:
        raise ScenarioError("le scénario ne contient aucune phase")
    phases = []
    for i, ph in enumerate(raw_phases, 1):
        if not isinstance(ph, dict):
            raise ScenarioError(f"phase n° {i} : un objet est attendu")
        name = ph.get("name")
        if not isinstance(name, str) or not name.strip():
            raise ScenarioError(f"phase n° {i} : name manquant")
        where = f"phase « {name} »"
        unknown = sorted(set(ph) - PHASE_FIELDS)
        if unknown:
            raise ScenarioError(f"{where} : champ inconnu : {', '.join(unknown)}")
        if not _positive_number(ph.get("duration_s")):
            raise ScenarioError(f"{where} : duration_s doit être un nombre positif de secondes")
        raw_streams = ph.get("streams")
        if not isinstance(raw_streams, list) or not raw_streams:
            raise ScenarioError(f"{where} : aucun flux")
        streams = [_load_stream(p.parent, name, j, s) for j, s in enumerate(raw_streams, 1)]
        phases.append(Phase(name, float(ph["duration_s"]), streams))
    return phases


def _load_stream(base: pathlib.Path, phase: str, j: int, s) -> Stream:
    where = f"phase « {phase} », flux {j}"
    if not isinstance(s, dict):
        raise ScenarioError(f"{where} : un objet est attendu")
    unknown = sorted(set(s) - STREAM_FIELDS)
    if unknown:
        raise ScenarioError(f"{where} : champ inconnu : {', '.join(unknown)}")
    model = s.get("model")
    if not isinstance(model, str) or not model:
        raise ScenarioError(f"{where} : model manquant")
    if not _positive_number(s.get("rps")):
        raise ScenarioError(f"{where} : rps doit être un nombre positif (reçu {s.get('rps')!r})")
    max_tokens = s.get("max_tokens", DEFAULT_MAX_TOKENS)
    if not isinstance(max_tokens, int) or isinstance(max_tokens, bool) or max_tokens <= 0:
        raise ScenarioError(f"{where} : max_tokens doit être un entier positif")
    max_in_flight = s.get("max_in_flight", DEFAULT_MAX_IN_FLIGHT)
    if not isinstance(max_in_flight, int) or isinstance(max_in_flight, bool) or max_in_flight <= 0:
        raise ScenarioError(f"{where} : max_in_flight doit être un entier positif")
    end_user = s.get("end_user")
    if end_user is not None and (not isinstance(end_user, str) or not end_user):
        raise ScenarioError(f"{where} : end_user doit être une chaîne non vide")
    key_file = s.get("key_file")
    if not isinstance(key_file, str) or not key_file:
        raise ScenarioError(f"{where} : key_file manquant")
    kp = base / key_file
    try:
        key = kp.read_text().strip()
    except FileNotFoundError:
        raise ScenarioError(f"{where} : fichier de clé introuvable : {kp}") from None
    except OSError as e:
        raise ScenarioError(f"{where} : fichier de clé illisible : {kp} : {e.strerror}") from None
    if not key:
        raise ScenarioError(f"{where} : fichier de clé vide : {kp}")
    label = f"{phase}, flux {j} ({pathlib.Path(key_file).name}, {model})"
    return Stream(label, key, model, float(s["rps"]), max_tokens, end_user, max_in_flight)


def run_scenario(phases: list, client: httpx.Client, tolerate_errors: bool) -> int:
    """Plays the phases in order, the streams of a phase together; returns the exit code."""
    keys = [s.key for ph in phases for s in ph.streams]
    lock = threading.Lock()
    stop = threading.Event()
    requests = []

    def redact_keys(text: str) -> str:
        return redact(text, keys)

    def one(s: Stream):
        try:
            send(s)
        finally:
            s.slots.release()

    def send(s: Stream):
        headers = {"Authorization": f"Bearer {s.key}"}
        if s.end_user:
            headers["x-litellm-customer-id"] = s.end_user
        body = {"model": s.model, "max_tokens": s.max_tokens,
                "messages": [{"role": "user", "content": random.choice(PROMPTS)}]}
        try:
            r = client.post("/chat/completions", json=body, headers=headers)
            if r.status_code >= 400:
                with lock:
                    s.err += 1
                print(f"erreur {r.status_code} ({s.label}) : {redact_keys(r.text)[:160]}", file=sys.stderr)
                return
            tokens = r.json().get("usage", {}).get("total_tokens", 0)
            with lock:
                s.ok += 1
                s.tokens += tokens
        except Exception as e:  # noqa: BLE001 - a demo tool reports and carries on
            with lock:
                s.err += 1
            print(f"erreur ({s.label}) : {redact_keys(str(e))}", file=sys.stderr)

    def schedule(s: Stream, start: float, end: float):
        # The k-th request leaves at start + k/rps: no drift over a long phase.
        k = 0
        while not stop.is_set():
            at = start + k / s.rps
            if at >= end:
                return
            if stop.wait(max(0.0, at - time.monotonic())):
                return
            k += 1
            if not s.slots.acquire(blocking=False):
                # The engine is behind: skip rather than pile up requests that
                # it would still compute after the client gave up on them.
                with lock:
                    s.requests += 1
                    s.skipped += 1
                continue
            t = threading.Thread(target=one, args=(s,), daemon=True)
            with lock:
                s.requests += 1
                requests.append(t)
            t.start()

    def counts(streams, final: bool = True) -> str:
        with lock:
            n, ok, err, skipped, tok = (sum(getattr(s, f) for s in streams)
                                        for f in ("requests", "ok", "err", "skipped", "tokens"))
        # A request still waiting has neither succeeded nor failed: normal while
        # the run goes on ("en cours"), unanswered once it is over (Ctrl-C).
        pending = n - ok - err - skipped
        text = f"{n} requêtes, {ok} réussies, {err} erreurs, {skipped} sautées"
        if pending:
            text += f", {pending} {'sans réponse' if final else 'en cours'}"
        return f"{text}, {tok} jetons"

    def stop_signal(signum, frame):  # noqa: ARG001 - same path as Ctrl-C
        raise KeyboardInterrupt

    signal.signal(signal.SIGTERM, stop_signal)
    try:
        for ph in phases:
            print(f"phase « {ph.name} » : {ph.duration_s:g} s, {len(ph.streams)} flux", flush=True)
            start = time.monotonic()
            end = start + ph.duration_s
            schedulers = [threading.Thread(target=schedule, args=(s, start, end), daemon=True)
                          for s in ph.streams]
            for t in schedulers:
                t.start()
            next_report = start + 10
            while any(t.is_alive() for t in schedulers):
                for t in schedulers:
                    t.join(timeout=0.2)
                if time.monotonic() >= next_report:
                    print(f"  {ph.name} : {counts(ph.streams, final=False)}", flush=True)
                    next_report += 10
        for t in list(requests):
            t.join(timeout=120)
    except KeyboardInterrupt:
        stop.set()
        print("\ninterrompu", file=sys.stderr)
    streams = [s for ph in phases for s in ph.streams]
    print("bilan par flux :")
    for s in streams:
        print(f"  {s.label} : {counts([s])}")
    print(f"terminé : {counts(streams)}")
    with lock:
        failed = sum(s.err for s in streams)
    return 0 if failed == 0 or tolerate_errors else 1


def main(argv=None, transport: httpx.BaseTransport | None = None) -> int:
    p = argparse.ArgumentParser(description=__doc__, formatter_class=argparse.RawDescriptionHelpFormatter)
    p.add_argument("--cluster", default="jazo")
    p.add_argument("--base-url", default="https://api.127.0.0.1.sslip.io:8443/v1")
    p.add_argument("--scenario", help="fichier JSON de scénario (phases et flux) ; exclut --rps, --duration, --model, --key-file et --max-tokens")
    p.add_argument("--model", help="modèle ou alias appelé (défaut chat-default)")
    p.add_argument("--key-file", help="fichier contenant la clé d'API (défaut : JAZO_API_KEY, sinon admin.key)")
    p.add_argument("--rps", type=float, help="requêtes par seconde (défaut 0,5)")
    p.add_argument("--duration", type=int, help="durée en secondes (défaut 300)")
    p.add_argument("--max-tokens", type=int)
    p.add_argument("--tolerate-errors", action="store_true",
                   help="les requêtes en erreur n'échouent pas l'exécution (code de sortie 0) ; elles sont comptées dans le bilan")
    args = p.parse_args(argv)

    d = state_dir(args.cluster)
    if args.scenario:
        for opt in ("rps", "duration", "model", "key_file", "max_tokens"):
            if getattr(args, opt) is not None:
                print(f"erreur : --{opt.replace('_', '-')} ne s'utilise pas avec --scenario "
                      "(chaque flux du scénario porte ses propres valeurs)", file=sys.stderr)
                return 2
        try:
            phases = load_scenario(args.scenario)
        except ScenarioError as e:
            print(f"erreur : {e}", file=sys.stderr)
            return 2
        if transport is None and not (d / "ca.crt").is_file():
            print(f"erreur : certificat introuvable : {d / 'ca.crt'} (cluster {args.cluster} installé ?)",
                  file=sys.stderr)
            return 2
        client = httpx.Client(base_url=args.base_url, verify=str(d / "ca.crt"), timeout=120,
                              transport=transport)
        return run_scenario(phases, client, args.tolerate_errors)

    args.model = args.model if args.model is not None else DEFAULT_MODEL
    args.rps = args.rps if args.rps is not None else DEFAULT_RPS
    args.duration = args.duration if args.duration is not None else DEFAULT_DURATION
    args.max_tokens = args.max_tokens if args.max_tokens is not None else DEFAULT_MAX_TOKENS
    if args.key_file:
        key_path = pathlib.Path(args.key_file)
    elif os.environ.get("JAZO_API_KEY"):
        key_path = None
    else:
        key_path = d / "admin.key"
    try:
        api_key = key_path.read_text().strip() if key_path else os.environ["JAZO_API_KEY"]
    except OSError:
        print(f"erreur : clé d'API introuvable : {key_path} (cluster {args.cluster} installé ? "
              "sinon --key-file ou JAZO_API_KEY)", file=sys.stderr)
        return 2
    client = httpx.Client(base_url=args.base_url, verify=str(d / "ca.crt"),
                          headers={"Authorization": f"Bearer {api_key}"}, timeout=120,
                          transport=transport)
    stats = {"ok": 0, "err": 0, "tokens": 0}
    lock = threading.Lock()

    def one():
        body = {"model": args.model, "max_tokens": args.max_tokens,
                "messages": [{"role": "user", "content": random.choice(PROMPTS)}]}
        try:
            r = client.post("/chat/completions", json=body)
            if r.status_code >= 400:
                # The gateway explains refusals in the body (blocked team, model not allowed).
                with lock:
                    stats["err"] += 1
                print(f"erreur {r.status_code} : {redact(r.text, [api_key])[:160]}", file=sys.stderr)
                return
            with lock:
                stats["ok"] += 1
                stats["tokens"] += r.json().get("usage", {}).get("total_tokens", 0)
        except Exception as e:  # noqa: BLE001 - a demo tool reports and carries on
            with lock:
                stats["err"] += 1
            print(f"erreur : {redact(str(e), [api_key])}", file=sys.stderr)

    def stop(signum, frame):  # noqa: ARG001 - same path as Ctrl-C: summary, then exit
        raise KeyboardInterrupt

    signal.signal(signal.SIGTERM, stop)

    deadline = time.monotonic() + args.duration
    interval = 1.0 / args.rps
    threads = []
    next_report = time.monotonic() + 10
    try:
        while time.monotonic() < deadline:
            t = threading.Thread(target=one, daemon=True)
            t.start()
            threads.append(t)
            if time.monotonic() >= next_report:
                with lock:
                    print(f"{stats['ok']} ok, {stats['err']} erreurs, {stats['tokens']} jetons", flush=True)
                next_report += 10
            time.sleep(interval)
        for t in threads:
            t.join(timeout=120)
    except KeyboardInterrupt:
        print("\ninterrompu", file=sys.stderr)
    print(f"terminé : {stats['ok']} ok, {stats['err']} erreurs, {stats['tokens']} jetons")
    return 0 if stats["err"] == 0 or args.tolerate_errors else 1


if __name__ == "__main__":
    sys.exit(main())
