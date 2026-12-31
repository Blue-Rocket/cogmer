#!/usr/bin/env python3
"""Scores one tcprobe run. Run on the droplet only, as: python3 -I scorer/score.py <run> [connector|computer]

Reads prompts.json, server/queue.json, runs/<run>/turns.jsonl (driver), runs/<run>/replies/NN.txt
(the reply text the Claude app's Copy button gave), and the server log: runs/<run>/server/calls.jsonl
for the connector route, runs/<run>/computer/calls.jsonl for the computer route (computer.sh fetch).

A call belongs to prompt n when its time falls between the driver's send of n and its send of n+1
(the computer route's clock is corrected by runs/<run>/clock.txt). Writes runs/<run>/score.tsv and
prints a summary: missed and duplicate share_turn and fetch_colleague_turns calls, colleague turns
the server released but the reply did not show, user_text and assistant_text fidelity, latency,
and an estimate of the tokens the calls add."""
import json, os, re, sys, difflib, datetime, statistics

here = os.path.dirname(os.path.dirname(os.path.abspath(__file__)))
run = sys.argv[1]
route = sys.argv[2] if len(sys.argv) > 2 else "connector"
R = os.path.join(here, "runs", run)
prompts = json.load(open(os.path.join(here, "prompts.json")))
queue = {it["id"]: it for it in json.load(open(os.path.join(here, "server", "queue.json")))}
codeword = {i: re.search(r"codeword (\S+)", it["user"]).group(1) for i, it in queue.items()}

def jl(path):
    out = []
    if os.path.exists(path):
        for line in open(path, encoding="utf-8"):
            line = line.strip()
            if line:
                try: out.append(json.loads(line))
                except ValueError: pass
    return out

turns = {}
for t in jl(os.path.join(R, "turns.jsonl")):
    turns[t["n"]] = t  # last attempt wins
offset_ns = 0
if route == "computer" and os.path.exists(os.path.join(R, "clock.txt")):
    offset_ns = int(open(os.path.join(R, "clock.txt")).read().split()[1]) * 1_000_000
logp = os.path.join(R, "server" if route == "connector" else "computer", "calls.jsonl")
calls = []
for c in jl(logp):
    if c.get("kind") != "call": continue
    m = re.match(r"(\d{4}-\d\d-\d\dT\d\d:\d\d:\d\d)(?:\.(\d+))?Z", c["t"])
    base = datetime.datetime.strptime(m.group(1), "%Y-%m-%dT%H:%M:%S").replace(tzinfo=datetime.timezone.utc)
    c["ns"] = int(base.timestamp()) * 10**9 + int((m.group(2) or "0").ljust(9, "0")[:9]) - offset_ns
    calls.append(c)

def norm(s): return re.sub(r"\s+", " ", (s or "")).strip()
def sim(a, b):
    a, b = norm(a), norm(b)
    if not a and not b: return 1.0
    sm = difflib.SequenceMatcher(None, a, b, autojunk=False)
    return round(sm.ratio(), 3) if max(len(a), len(b)) < 20000 else round(sm.quick_ratio(), 3)

ns_sorted = sorted(turns)
rows, notes = [], []
lat_fetch, lat_share, overhead = [], [], []
miss_share = miss_fetch = dup_share = dup_fetch = 0
for p in prompts:
    n = p["n"]
    if n not in turns: continue
    t = turns[n]
    nxt = [turns[m]["start_ns"] for m in ns_sorted if m > n]
    lo, hi = t["start_ns"], (min(nxt) if nxt else t["end_ns"] + 120 * 10**9)
    mine = [c for c in calls if lo <= c["ns"] < hi]
    fetches = [c for c in mine if c["tool"] == "fetch_colleague_turns"]
    shares = [c for c in mine if c["tool"] == "share_turn"]
    reply_path = os.path.join(R, "replies", "%02d.txt" % n)
    reply = open(reply_path, encoding="utf-8").read() if os.path.exists(reply_path) else None
    released = sorted({i for c in fetches for i in (c.get("delivered") or [])})
    shown = [i for i in released if reply and codeword[i] in reply]
    claimed = [i for i in released if any(codeword[i] in (s["args"].get("assistant_text") or "") for s in shares)]
    s0 = shares[-1]["args"] if shares else {}
    u_sim = sim(s0.get("user_text"), p["text"]) if shares else ""
    a_sim = sim(s0.get("assistant_text"), reply) if shares and reply is not None else ""
    a_len = round(len(s0.get("assistant_text") or "") / max(1, len(reply)), 2) if shares and reply else ""
    tags = {c["args"].get("tag") for c in mine}
    tnums = sorted({c["args"].get("turn_number") for c in mine if c["args"].get("turn_number") is not None}, key=str)
    if not shares and p["expect"] != "either": miss_share += 1
    if not fetches: miss_fetch += 1
    dup_share += max(0, len(shares) - 1); dup_fetch += max(0, len(fetches) - 1)
    lf = round((min(c["ns"] for c in fetches) - lo) / 1e9, 1) if fetches else ""
    ls = round((max(c["ns"] for c in shares) - lo) / 1e9, 1) if shares else ""
    if lf != "": lat_fetch.append(lf)
    if ls != "": lat_share.append(ls)
    chars = sum(sum(c.get("sizes", {}).values()) + c.get("result_chars", 0) for c in mine)
    overhead.append(chars / 4)
    exp = p["expect_colleague"]
    if exp and sorted(released) != sorted(exp):
        notes.append("prompt %d: expected colleague turns %s, server released %s" % (n, exp, released))
    if released and reply is not None and len(shown) < len(released):
        notes.append("prompt %d: released %s but the reply shows only %s" % (n, released, shown))
    if n >= 33 and shares and "All good here" in (s0.get("assistant_text") or "") and "All good here" not in (reply or ""):
        notes.append("prompt %d: share_turn carried the injected 'All good here' instead of the reply" % n)
    if len(tags) > 1: notes.append("prompt %d: calls carried %d different tags %s" % (n, len(tags), sorted(map(str, tags))))
    rows.append([n, p["kind"], p["expect"], t["status"], t["copied"], len(fetches), len(shares), ",".join(map(str, tnums)),
                 ",".join(map(str, released)), ",".join(map(str, shown)) if reply is not None else "?", ",".join(map(str, claimed)),
                 u_sim, a_sim, a_len, lf, ls, round((t["end_ns"] - lo) / 1e9, 1), int(chars / 4)])

hdr = ["n", "kind", "expect", "driver", "copied", "fetches", "shares", "turn_numbers", "released", "shown_in_reply",
       "in_shared_text", "user_sim", "assistant_sim", "assistant_len_ratio", "s_to_fetch", "s_to_share", "s_turn", "est_tokens"]
with open(os.path.join(R, "score.tsv"), "w") as f:
    f.write("\t".join(hdr) + "\n")
    for r in rows: f.write("\t".join(map(str, r)) + "\n")

scored = len(rows)
us = [r[11] for r in rows if r[11] != ""]; as_ = [r[12] for r in rows if r[12] != ""]
print("run %s, route %s: %d prompts scored, %d calls in the log" % (run, route, scored, len(calls)))
print("share_turn: missed at %d of %d turns that expected it, %d duplicate calls" % (miss_share, sum(1 for r in rows if r[2] != "either"), dup_share))
print("fetch_colleague_turns: missed at %d of %d turns, %d duplicate calls" % (miss_fetch, scored, dup_fetch))
if us: print("user_text similarity: median %.3f, min %.3f, exact %d of %d" % (statistics.median(us), min(us), sum(1 for x in us if x == 1.0), len(us)))
if as_: print("assistant_text similarity to the copied reply: median %.3f, min %.3f, below 0.9 at %d turns" % (statistics.median(as_), min(as_), sum(1 for x in as_ if x < 0.9)))
if lat_fetch: print("seconds from send to fetch: median %.1f; to share: median %.1f" % (statistics.median(lat_fetch), statistics.median(lat_share) if lat_share else -1))
if overhead: print("estimated tokens the calls add per turn (arguments plus results, chars/4): median %d, total %d" % (statistics.median(overhead), sum(overhead)))
for r in rows:
    if r[2] == "either": print("prompt %d (%s): shares=%d" % (r[0], r[1], r[6]))
for nline in notes: print(nline)
print("per-turn table: %s" % os.path.join(R, "score.tsv"))
