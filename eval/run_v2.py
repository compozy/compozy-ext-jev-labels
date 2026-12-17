"""Run the v2 banks over gold items. usage: run_v2.py <items.json> <bank.json> <out.jsonl>"""
import concurrent.futures as cf, json, os, sys, urllib.request
URL = "https://openrouter.ai/api/alpha/decisions"
def guarded(bank, q):
    return {"type": q["type"], "instructions": {"guard": bank["guard"], **q["instructions"]}, "criteria": q["criteria"]}
def call(key, state, questions):
    body = json.dumps({"model": "typesafe/jev-1.14", "state": state, "questions": questions}).encode()
    err = None
    for _ in range(3):
        try:
            req = urllib.request.Request(URL, data=body, method="POST", headers={"Authorization": "Bearer " + key, "Content-Type": "application/json"})
            with urllib.request.urlopen(req, timeout=40) as r:
                d = json.load(r)
            out = {}
            for k, a in d["answers"].items():
                out[k] = a.get("probabilities") if a.get("type") == "choice" else a.get("noul")
            return out, d.get("usage", {}).get("cost") or 0
        except Exception as e:
            err = str(e)
    return {"error": err}, 0
def run(key, bank, it):
    a = {k: guarded(bank, g["question"]) for k, g in {**bank["single"], **bank["flags"]}.items()}
    b = {k: guarded(bank, q) for k, q in bank["needs"]["questions"].items()}
    ra, ca = call(key, it["type_state"], a)
    rb, cb = call(key, it["on_me_state"], b)
    banner = any(p in (it["on_me_state"].get("agent_final_reply") or "") for p in bank["needs"]["banner_patterns"])
    return {"id": it["id"], "a": ra, "b": rb, "banner": banner, "cost": ca + cb}
items = json.load(open(sys.argv[1])); bank = json.load(open(sys.argv[2])); key = os.environ["OPENROUTER_API_KEY"]
with cf.ThreadPoolExecutor(8) as ex, open(sys.argv[3], "w") as out:
    for r in ex.map(lambda it: run(key, bank, it), items):
        out.write(json.dumps(r) + "\n")
