"""Score Jev Type runs against the rater gold set.

usage: python3 -I eval/score_type.py <items.json> <rater-a.jsonl> <rater-b.jsonl|-> <jev.jsonl> [split]
Gold = items where both raters agree (or rater A alone when rater B is '-').
"""
import collections
import json
import sys


def load(path):
    return {r["id"]: r for r in map(json.loads, open(path))}


items = {i["id"]: i for i in json.load(open(sys.argv[1]))}
a = load(sys.argv[2])
b = load(sys.argv[3]) if sys.argv[3] != "-" else None
jev = load(sys.argv[4])
split = sys.argv[5] if len(sys.argv) > 5 else None
ids = [i for i in items if (split is None or items[i]["split"] == split) and i in a and (b is None or i in b)]
agree = [i for i in ids if b is None or a[i]["type"] == b[i]["type"]]
print(f"items {len(ids)}  gold (agreed) {len(agree)}  rater agreement {len(agree)/max(1,len(ids)):.2f}")
conf = collections.Counter()
hits = 0
by_label = collections.defaultdict(lambda: [0, 0])
for i in agree:
    probs = jev[i]["probs"]
    pred = max(probs, key=probs.get)
    gold = a[i]["type"]
    by_label[gold][1] += 1
    if pred == gold:
        hits += 1
        by_label[gold][0] += 1
    else:
        conf[(gold, pred)] += 1
print(f"accuracy {hits/max(1,len(agree)):.3f}")
for lab, (h, n) in sorted(by_label.items()):
    print(f"  {lab:9s} recall {h}/{n}")
print("top confusions (gold -> jev):", conf.most_common(8))

# Precision of the label that production would write: best option with probability >= apply_min.
bank_min = 0.5
kept = [i for i in agree if max(jev[i]["probs"].values()) >= bank_min]
ok = sum(1 for i in kept if max(jev[i]["probs"], key=jev[i]["probs"].get) == a[i]["type"])
print(f"at p>={bank_min}: coverage {len(kept)/max(1,len(agree)):.2f}  precision {ok/max(1,len(kept)):.3f}")
