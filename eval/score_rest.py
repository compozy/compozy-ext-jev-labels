"""Score the 3-way rest question (done, waiting, idle). usage: score_rest3.py <rest.jsonl> <dev|heldout|all> [errors]"""
import json, os, sys, collections
G = os.environ.get("GOLD_DIR", "gold-status") + "/"; split = sys.argv[2]
def load(fs):
    d = {}
    for f in fs:
        for l in open(G + f):
            if l.strip(): r = json.loads(l); d[r["id"]] = r["status"].lower()
    return d
A = load(["rater-a-1.jsonl", "rater-a-2.jsonl"]); B = load(["rater-b-1.jsonl", "rater-b-2.jsonl"])
WA = load(["rater-a-wait.jsonl"]); WB = load(["rater-b-wait.jsonl"])
inp = {}
for f in ("input-1.jsonl", "input-2.jsonl"):
    for l in open(G + f): r = json.loads(l); inp[r["id"]] = r
sp = {x["id"]: x["split"] for x in json.load(open(os.environ.get("ITEMS", "items.json")))}
gold, n = {}, 0
for i in A:
    if not (inp[i]["on_me_state"].get("agent_final_reply") or "").strip(): continue  # empty reply: Retry in code
    if split != "all" and sp[i] != split: continue
    n += 1
    if i in WA:
        if WA[i] == WB[i]: gold[i] = WA[i]
    elif A[i] == B[i]: gold[i] = A[i]
J = {json.loads(l)["id"]: json.loads(l)["rest"] for l in open(sys.argv[1])}
pred = {i: max(J[i], key=J[i].get) for i in gold}
ok = sum(pred[i] == gold[i] for i in gold)
print(f"{sys.argv[1]} split={split} n={n} gold {len(gold)} ({len(gold)/n:.2f}) {dict(collections.Counter(gold.values()))} acc {ok}/{len(gold)}={ok/len(gold):.3f}", end="")
for k in ("done", "waiting", "idle"):
    tp = sum(pred[i] == k == gold[i] for i in gold); fp = sum(pred[i] == k != gold[i] for i in gold); fn = sum(gold[i] == k != pred[i] for i in gold)
    print(f"  {k} P {tp/max(1,tp+fp):.2f} R {tp/max(1,tp+fn):.2f}", end="")
print()
if len(sys.argv) > 3:
    for i in gold:
        if pred[i] != gold[i]: print(" ", i, "gold", gold[i], "jev", {k: round(v, 2) for k, v in J[i].items()})
