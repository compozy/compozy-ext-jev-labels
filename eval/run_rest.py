"""Ask only the rest question. usage: run_rest.py <rater-input.jsonl...> <bank.json> <out.jsonl>; STATE=on_me|type|both"""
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
*ins, bankf, outf = sys.argv[1:]
bank = json.load(open(bankf)); key = os.environ["OPENROUTER_API_KEY"]; mode = os.environ.get("STATE", "on_me")
q = {"rest": guarded(bank, bank["needs"]["questions"]["rest"])}
items = [json.loads(l) for f in ins for l in open(f) if l.strip()]
def state(it):
    if mode == "on_me": return it["on_me_state"]
    if mode == "type": return it["type_state"]
    return {**it["type_state"], **it["on_me_state"]}
def run(it):
    r, c = call(key, state(it), q)
    return {"id": it["id"], "rest": r.get("rest"), "error": r.get("error"), "cost": c}
with cf.ThreadPoolExecutor(8) as ex, open(outf, "w") as out:
    for r in ex.map(run, items):
        out.write(json.dumps(r) + "\n")
