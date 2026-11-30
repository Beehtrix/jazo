#!/usr/bin/env python3
# SPDX-License-Identifier: AGPL-3.0-only
# SPDX-FileCopyrightText: 2026 JAZO
"""Demo client: ask the JAZO platform a question through its OpenAI-compatible API.

Reads the admin key and the local CA from the jazo state directory, streams the
answer token by token. Any OpenAI SDK client works the same way: only base_url,
api_key and the CA change.

    python3 demo/chat.py "Résume en deux phrases ce qu'est un contrat d'assurance."
"""
import argparse
import os
import pathlib
import sys
import time

import httpx
from openai import OpenAI


def state_dir(cluster: str) -> pathlib.Path:
    home = os.environ.get("JAZO_HOME") or str(pathlib.Path.home() / ".jazo")
    return pathlib.Path(home) / "clusters" / cluster


def main() -> int:
    p = argparse.ArgumentParser(description=__doc__, formatter_class=argparse.RawDescriptionHelpFormatter)
    p.add_argument("question", nargs="?", default="Dis bonjour en un mot.")
    p.add_argument("--cluster", default="jazo", help="nom du cluster jazo (défaut : jazo)")
    p.add_argument("--base-url", default="https://api.127.0.0.1.sslip.io:8443/v1")
    p.add_argument("--model", default="chat-default")
    p.add_argument("--max-tokens", type=int, default=200)
    p.add_argument("--no-stream", action="store_true")
    args = p.parse_args()

    d = state_dir(args.cluster)
    key_file, ca_file = d / "admin.key", d / "ca.crt"
    if not key_file.exists() or not ca_file.exists():
        print(f"état introuvable dans {d} : lancez d'abord `jazo install --profile local`", file=sys.stderr)
        return 2
    api_key = os.environ.get("JAZO_API_KEY") or key_file.read_text().strip()

    client = OpenAI(base_url=args.base_url, api_key=api_key, http_client=httpx.Client(verify=str(ca_file)))
    messages = [{"role": "user", "content": args.question}]
    start = time.monotonic()

    if args.no_stream:
        r = client.chat.completions.create(model=args.model, messages=messages, max_tokens=args.max_tokens)
        print(r.choices[0].message.content)
        usage = r.usage
    else:
        usage = None
        with client.chat.completions.create(
            model=args.model, messages=messages, max_tokens=args.max_tokens, stream=True,
            stream_options={"include_usage": True},
        ) as stream:
            for chunk in stream:
                if chunk.usage:
                    usage = chunk.usage
                if chunk.choices and chunk.choices[0].delta.content:
                    print(chunk.choices[0].delta.content, end="", flush=True)
        print()

    elapsed = time.monotonic() - start
    if usage:
        print(f"\n[{args.model} · {usage.completion_tokens} jetons générés en {elapsed:.1f} s · "
              f"{usage.total_tokens} jetons au total]", file=sys.stderr)
    return 0


if __name__ == "__main__":
    sys.exit(main())
