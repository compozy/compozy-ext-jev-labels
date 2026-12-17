"""Score the rest question. usage: score_rest.py <rest.jsonl> <dev|heldout|all> [IDLE_T]"""
import json, os, sys
G = os.environ.get("GOLD_DIR", "gold-status") + "/"; split = sys.argv[2]; T = float(sys.argv[3]) if len(sys.argv) > 3 else 0.5
def load(fs):
    d = {}
    for f in fs:
        for l in open(G + f):
            if l.strip(): r = json.loads(l); d[r["id"]] = r["status"].lower()
    return d
A = load(["rater-a-1.jsonl", "rater-a-2.jsonl"]); B = load(["rater-b-1.jsonl", "rater-b-2.jsonl"])
sp = {x["id"]: x["split"] for x in json.load(open(os.environ.get("ITEMS", "items.json")))}
J = {json.loads(l)["id"]: json.loads(l)["rest"] for l in open(sys.argv[1])}
ids = [i for i in A if i in B and (split == "all" or sp[i] == split)]
agree = [i for i in ids if A[i] == B[i]]
pred = {i: "idle" if J[i]["idle"] >= T else "done" for i in agree}
ok = sum(pred[i] == A[i] for i in agree)
print(f"{sys.argv[1]} split={split} n={len(ids)} raters agree {len(agree)}/{len(ids)}={len(agree)/len(ids):.2f} jev acc {ok}/{len(agree)}={ok/len(agree):.3f}", end="")
for k in ("idle", "done"):
    tp = sum(pred[i] == k and A[i] == k for i in agree); fp = sum(pred[i] == k and A[i] != k for i in agree); fn = sum(pred[i] != k and A[i] == k for i in agree)
    print(f"  {k} P {tp/max(1,tp+fp):.2f} R {tp/max(1,tp+fn):.2f} (gold {tp+fn})", end="")
print()
if len(sys.argv) > 4:
    for i in agree:
        if pred[i] != A[i]: print(" ", i, "gold", A[i], "jev idle", round(J[i]["idle"], 2))
