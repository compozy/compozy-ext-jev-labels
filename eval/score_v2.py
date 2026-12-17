"""Score Jev v2 output against two raters.

usage: score_v2.py <jev.jsonl> <split|all> [needs_t] [veto_t] [banner 0|1]
env: GOLD_DIR (items.json, rater-a-*.jsonl, rater-b-*.jsonl), BANK (title prefixes),
     NEEDS_MODE=choice|noul, NEEDS_SEC, AR_T, FOCUS_T
"""
import json, sys, collections, glob, os
G = os.environ.get("GOLD_DIR", "gold").rstrip("/") + "/"
items = {x["id"]: x for x in json.load(open(G + "items.json"))}
def load(prefix):
    out = {}
    for f in sorted(glob.glob(G + prefix + "-*.jsonl")):
        for l in open(f):
            l = l.strip()
            if l:
                r = json.loads(l); out[r["id"]] = r
    return out
A, B = load("rater-a"), load("rater-b")
jev = {json.loads(l)["id"]: json.loads(l) for l in open(sys.argv[1])}
for r in jev.values():  # bank-v2 keys
    r["a"]["agent_run"] = r["a"].get("agent_run")
split = sys.argv[2]; T = float(sys.argv[3]) if len(sys.argv) > 3 else 0.6
VETO = float(sys.argv[4]) if len(sys.argv) > 4 else 0.7; BANNER = (sys.argv[5] == "1") if len(sys.argv) > 5 else True
KINDS = ["approve", "decide", "feedback", "manual", "provide", "test", "retry"]
ids = [i for i in jev if i in A and i in B and (split == "all" or items[i]["split"] == split)]
def low(v): return (v or "").strip().lower()
BANKF = os.environ.get("BANK")
PREFIX = (json.load(open(BANKF))["single"]["type"].get("title_prefixes", {}) if BANKF else {})
def apply_prefix(i):
    name = low(items[i]["type_state"].get("session_name"))
    for p, opt in PREFIX.items():
        if name.startswith(p):
            jev[i]["a"]["type"] = {k: (1.0 if k == opt else 0.0) for k in jev[i]["a"]["type"]}
            return
def argmax(p): return max(p, key=p.get) if isinstance(p, dict) and p else None
import os
MODE = os.environ.get("NEEDS_MODE", "noul"); SEC = float(os.environ.get("NEEDS_SEC", "0.9"))
def needs(r):
    b = r["b"]
    if MODE == "choice":
        p = b.get("kind") or {}; top = max(p, key=p.get) if p else "none"
        if top == "none":
            return set()
        return {top} | {k for k in KINDS if (b.get(k) or 0) >= SEC}
    if (b.get("offer_only") or 0) >= VETO and not (BANNER and r["banner"]):
        ks = set()
    else:
        ks = {k for k in KINDS if (b.get(k) or 0) >= T}
        if not ks and BANNER and r["banner"]:
            ks = {max(KINDS[:-1], key=lambda k: b.get(k) or 0)}
    return ks
for i in ids:
    if isinstance(jev[i]["a"].get("type"), dict): apply_prefix(i)
print(f"split={split} n={len(ids)} needs_t={T} veto={VETO} banner={BANNER}")
for g in ("business", "money", "type"):
    agree = [i for i in ids if low(A[i].get(g)) == low(B[i].get(g))]
    ok = sum(1 for i in agree if argmax(jev[i]["a"].get(g)) == low(A[i][g]))
    conf = collections.Counter((low(A[i][g]), argmax(jev[i]["a"].get(g))) for i in agree if argmax(jev[i]["a"].get(g)) != low(A[i][g]))
    print(f"{g:9s} raters agree {len(agree)}/{len(ids)} ({len(agree)/len(ids):.0%})  jev acc {ok}/{len(agree)} = {ok/max(1,len(agree)):.3f}  top errors {conf.most_common(5)}")
def binary(name, gold_fn, pred_fn):
    agree = [i for i in ids if gold_fn(A[i]) == gold_fn(B[i])]
    tp = sum(1 for i in agree if gold_fn(A[i]) and pred_fn(i)); fp = sum(1 for i in agree if not gold_fn(A[i]) and pred_fn(i))
    fn = sum(1 for i in agree if gold_fn(A[i]) and not pred_fn(i)); pos = sum(1 for i in agree if gold_fn(A[i]))
    print(f"{name:9s} agree {len(agree)} pos {pos}  P {tp/max(1,tp+fp):.2f}  R {tp/max(1,tp+fn):.2f}  (tp {tp} fp {fp} fn {fn})")
nd = lambda r: {low(x) for x in (r.get("needs") or [])}
binary("needs-any", lambda r: bool(nd(r)), lambda i: bool(needs(jev[i])))
for k in KINDS:
    binary(k, lambda r, k=k: k in nd(r), lambda i, k=k: k in needs(jev[i]))
binary("agent_run", lambda r: bool(r.get("agent_run")), lambda i: (jev[i]["a"].get("agent_run") or 0) >= float(os.environ.get("AR_T", "0.5")))
binary("focus", lambda r: bool(r.get("focus")), lambda i: bool(needs(jev[i])) and (jev[i]["b"].get("focus") or 0) >= float(os.environ.get("FOCUS_T", "0.5")))
both = [i for i in ids if nd(A[i]) == nd(B[i])]
ex = sum(1 for i in both if needs(jev[i]) == nd(A[i]))
print(f"needs set: raters identical {len(both)}/{len(ids)}  jev exact {ex}/{len(both)} = {ex/max(1,len(both)):.3f}")
