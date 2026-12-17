"""Run the Type question of bank.json over eval items and write Jev probabilities.

usage: python3 -I eval/run_type.py <items.json> <out.jsonl> [bank.json]
Reads OPENROUTER_API_KEY from the environment.
"""
import concurrent.futures as cf
import json
import os
import sys
import urllib.request

URL = "https://openrouter.ai/api/alpha/decisions"


def question(bank):
    q = bank["type"]["question"]
    return {"type": q["type"], "instructions": {"guard": bank["guard"], **q["instructions"]}, "criteria": q["criteria"]}


def ask(key, q, state):
    body = json.dumps({"model": "typesafe/jev-1.14", "state": state, "questions": {"type": q}}).encode()
    for _ in range(3):
        try:
            req = urllib.request.Request(URL, data=body, method="POST", headers={
                "Authorization": "Bearer " + key, "Content-Type": "application/json"})
            with urllib.request.urlopen(req, timeout=30) as r:
                d = json.load(r)
            return d["answers"]["type"]["probabilities"], d.get("usage", {}).get("cost")
        except Exception as e:  # retried, then reported
            err = str(e)
    return None, err


def main():
    items = json.load(open(sys.argv[1]))
    bank = json.load(open(sys.argv[3] if len(sys.argv) > 3 else os.path.join(os.path.dirname(__file__), "..", "bank.json")))
    q, key = question(bank), os.environ["OPENROUTER_API_KEY"]
    with cf.ThreadPoolExecutor(8) as ex, open(sys.argv[2], "w") as out:
        futs = {ex.submit(ask, key, q, it["type_state"]): it for it in items}
        for f in cf.as_completed(futs):
            probs, cost = f.result()
            out.write(json.dumps({"id": futs[f]["id"], "probs": probs, "cost": cost, "bank": bank["type"]["version"]}) + "\n")


if __name__ == "__main__":
    main()
