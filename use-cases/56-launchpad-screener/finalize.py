#!/usr/bin/env python3
"""Builds results.csv for #56 and #55 from raw Telegraph responses. Reads no keys."""
import json, glob, base64, csv, statistics as st, os
EXP = "https://explorer.solana.com/tx/{}?cluster=devnet"
RATE = 5e-6   # $ per Helius credit (https://www.helius.dev/pricing, $5/1M); 1 worker unit = 1 credit -> upper bound
FLY_DAY = 0.139557692355  # lhr shared-cpu-1x 512MB, https://fly.io/docs/about/pricing/
toks = {t["mint"]: t for t in json.load(open("uc56/telegraph-route/tokens.json"))["tokens"]}
ver = json.load(open("uc56/telegraph-route/run/onchain_verification.json"))
def load(p):
    d = json.load(open(p)); b = d["body"]; r = b.get("result", {})
    rc = json.loads(base64.b64decode(d["headers"]["x-telegraph-receipt"] + "=="))
    return d, b, r, rc
# estimated worker units (Telegraph does not pass cost_units through):
#  wash with >=20 priced swaps (verdict organic/wash): 700 (single direct measurement, rerun, 3 pages + 4 funder + 3 activity lookups)
#  wash inconclusive: 120 (mean of the 5 inconclusive direct-run answers: 150,100,100,100,150)
#  fraud after wash: 1 (direct measurement; scan reused from wash)
def est_units(miner, verdict):
    if miner == "6149": return 700 if verdict in ("organic", "wash", "likely_wash") else 120
    return 1
rows = []
for p in sorted(glob.glob("uc56/telegraph-route/run/raw/*.json")):
    d, b, r, rc = load(p); mint = r["subject"]; t = toks[mint]; tx = d["settlement"]["transaction"]; miner = rc["miner"]
    rows.append({"cohort": t["cohort"], "symbol": t["symbol"], "mint": mint, "age_at_selection": t["age"], "why_chosen": t["why_chosen"],
      "miner": f"{miner} " + ("rugburn-wash-trading" if miner == "6149" else "rugburn-fraud-detection"), "intent": b["intent"],
      "http_status": d["status"], "end_to_end_latency_ms": d["ms"], "miner_duration_ms": b.get("duration_ms"),
      "verdict": r["verdict"], "risk_score": r.get("risk_score", ""), "wash_volume_pct": r.get("wash_volume_pct", ""),
      "conclusive": "no" if str(r["verdict"]).lower() == "inconclusive" else "yes",
      "payment_tx_devnet": tx, "explorer_link": EXP.format(tx), "tx_confirmation": ver[tx]["confirmation"], "paid_usdc": ver[tx]["amount_usdc"],
      "telegraph_receipt_hash": rc["receipt_hash"], "telegraph_receipt_rail": rc["rail"], "telegraph_settlement": rc["settlement"], "telegraph_signal_hash": b.get("signal_hash"),
      "telegraph_cost_usd": b.get("cost_usd"), "cost_units_reported": "not exposed by Telegraph", "est_cost_units": est_units(miner, r["verdict"]),
      "est_helius_usd_upper_bound": round(est_units(miner, r["verdict"]) * RATE, 6), "summary": r.get("summary", "")})
cols = list(rows[0]); w = csv.DictWriter(open("uc56/telegraph-route/results.csv", "w", newline=""), fieldnames=cols); w.writeheader(); w.writerows(rows)
n = len(rows); rev = sum(r["paid_usdc"] for r in rows); units = sum(r["est_cost_units"] for r in rows); hel = units * RATE
lat = [r["end_to_end_latency_ms"] for r in rows]
conc = sum(r["conclusive"] == "yes" for r in rows)
wr = [r for r in rows if r["miner"].startswith("6149")]; fr = [r for r in rows if r["miner"].startswith("6260")]
fly_alloc = n * FLY_DAY / 80   # full machine allocated at the stated 80 answers/day
S = {"n": n, "revenue": rev, "units": units, "helius_usd": hel, "fly_alloc": fly_alloc, "margin_excl_fly": rev - hel, "margin_incl_fly": rev - hel - fly_alloc,
     "lat_median": st.median(lat), "lat_min": min(lat), "lat_max": max(lat), "dur_wash": [r["miner_duration_ms"] for r in wr], "dur_fraud": [r["miner_duration_ms"] for r in fr],
     "conclusive": f"{conc}/{n}", "wash_conclusive": f"{sum(r['conclusive']=='yes' for r in wr)}/{len(wr)}", "fraud_conclusive": f"{sum(r['conclusive']=='yes' for r in fr)}/{len(fr)}"}
json.dump(S, open("uc56/telegraph-route/economics.json", "w"), indent=1); print(json.dumps(S, indent=1))
# ---- #55
rows55 = list(csv.DictReader(open("uc55/run/results.csv"))); out55 = []
for r in rows55:
    p = glob.glob(f"uc55/run/raw/*_6301_{r['mint'][:8]}.json")[0]; d, b, rr, rc = load(p) if False else (None,)*4
    d = json.load(open(p)); rc = json.loads(base64.b64decode(d["headers"]["x-telegraph-receipt"] + "=="))
    gt = toks[r["mint"]]["reserve_usd"]; liq = float(r["other_liquidity_usd"])
    r2 = {"symbol": r["symbol"], "mint": r["mint"], "pool": r["pool"], "wash_verdict": r["wash_verdict"], "wash_pct": r["wash_pct"], "wash_tx": r["wash_tx"],
      "fraud_verdict": r["fraud_verdict"], "fraud_score": r["fraud_score"], "fraud_tx": r["fraud_tx"],
      "other_miner": "6301 paydate-solana-pool-depth (other team)", "other_liquidity_usd": liq, "other_http": r["other_http"],
      "other_end_to_end_latency_ms": r["other_latency_ms"], "other_miner_duration_ms": d["body"].get("duration_ms"),
      "other_payment_tx_devnet": r["other_tx"], "other_explorer_link": EXP.format(r["other_tx"]), "other_receipt_hash": rc["receipt_hash"],
      "geckoterminal_reserve_usd_at_selection": gt, "liquidity_diff_vs_geckoterminal_pct": round(abs(liq - gt) / gt * 100, 1),
      "decision": r["decision"], "evidence": r["reasons"]}
    out55.append(r2)
w = csv.DictWriter(open("uc55/results.csv", "w", newline=""), fieldnames=list(out55[0])); w.writeheader(); w.writerows(out55)
json.dump(out55, open("uc55/decisions.json", "w"), indent=1)
print([ (o["symbol"], o["decision"], o["other_liquidity_usd"], o["liquidity_diff_vs_geckoterminal_pct"]) for o in out55])
