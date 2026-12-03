#!/usr/bin/env python3
"""Pick 3 hours-old active pump.fun tokens + 2 fresh launches from GeckoTerminal (public). Writes tokens.json."""
import json, sys, urllib.request, datetime
OUT = sys.argv[1] if len(sys.argv) > 1 else "tokens.json"
EXCLUDE = set(sys.argv[2].split(",")) if len(sys.argv) > 2 else set()
def get(u):
    with urllib.request.urlopen(urllib.request.Request(u, headers={"User-Agent": "Mozilla/5.0"}), timeout=20) as r:
        return json.loads(r.read().decode())
now = datetime.datetime.now(datetime.timezone.utc)
age = lambda s: (now - datetime.datetime.fromisoformat(s.replace("Z", "+00:00"))).total_seconds()
older, fresh, seen = [], [], set(EXCLUDE)
for dex, page in [(d, pg) for d in ("pumpswap", "pump-fun") for pg in range(1, 5)]:
    for p in get(f"https://api.geckoterminal.com/api/v2/networks/solana/dexes/{dex}/pools?page={page}").get("data", []):
        a, r = p["attributes"], p["relationships"]
        mint = r["base_token"]["data"]["id"].split("_", 1)[1]
        if dex == "pumpswap" and not mint.endswith("pump"): continue
        h, liq = age(a["pool_created_at"]) / 3600, float(a["reserve_in_usd"] or 0)
        t = a["transactions"]["h24"]; n = t["buys"] + t["sells"]
        if mint in seen or not (2 <= h <= 16) or n < 500 or liq < 1000 or min(t["buyers"], t["sellers"]) < 0.5 * max(t["buyers"], t["sellers"]):
            continue
        seen.add(mint)
        older.append({"cohort": "older_active", "dex": dex, "mint": mint, "symbol": a["name"].split(" / ")[0], "pool": p["attributes"]["address"],
            "pool_created_at": a["pool_created_at"], "age": f"{h:.2f}h", "txns": n, "unique_traders": t.get("unique_traders"), "reserve_usd": round(liq, 2),
            "why_chosen": f"pump.fun-launched token ({'graduated to PumpSwap' if dex == 'pumpswap' else 'still on the bonding curve'}) {h:.1f}h old with {n} 24h txns, {t.get('unique_traders')} unique traders, buyers {t['buyers']}/sellers {t['sellers']} (balanced), reserve ${liq:.0f}: enough activity for >=20 priced swaps."})
for page in range(1, 4):
    for p in get(f"https://api.geckoterminal.com/api/v2/networks/solana/new_pools?page={page}").get("data", []):
        a, r = p["attributes"], p["relationships"]
        if r["dex"]["data"]["id"] != "pump-fun": continue
        mint = r["base_token"]["data"]["id"].split("_", 1)[1]
        m, liq = age(a["pool_created_at"]) / 60, float(a["reserve_in_usd"] or 0)
        t = a["transactions"]["h1"]; n = t["buys"] + t["sells"]
        if mint in seen or m > 20 or n < 40 or liq < 200: continue
        seen.add(mint)
        fresh.append({"cohort": "fresh_launch", "dex": "pump-fun", "mint": mint, "symbol": a["name"].split(" / ")[0], "pool": a["address"],
            "pool_created_at": a["pool_created_at"], "age": f"{m:.1f}min", "txns": n, "unique_traders": t.get("unique_traders"), "reserve_usd": round(liq, 2),
            "why_chosen": f"Fresh pump.fun launch {m:.1f} min old ({n} txns in its first hour, reserve ${liq:.0f}), included to show the cold-start case."})
older.sort(key=lambda x: (x["dex"] != "pumpswap", -(x["unique_traders"] or 0))); fresh.sort(key=lambda x: -x["txns"])
toks = older[:3] + fresh[:2]
json.dump({"selected_at": now.isoformat(timespec="seconds"), "source": "GeckoTerminal public API", "tokens": toks}, open(OUT, "w"), indent=1)
for t in toks: print(t["cohort"], t["symbol"], t["age"], t["txns"], t["reserve_usd"], t["mint"])
