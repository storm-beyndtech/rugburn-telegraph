// #55 funded agent-to-agent workflow. SIMULATED customer.
// For 2-3 tokens: reuse the wash (6149) + fraud (6260) answers bought through Telegraph in the #56 run,
// buy ONE liquidity answer per token from another team's miner (paydate-solana-pool-depth, 6301) through Telegraph,
// and combine into HOLD / REVIEW / REJECT with a documented rule. Cap: 6 extra paid calls.
import fs from "node:fs";
import { loadBuyer, usdcBalance, payingFetch, paidAsk } from "../uc56/telegraph-route/tgpay.mjs";

const RUN56 = process.argv[2] || "../uc56/telegraph-route/run";
const OUT = process.argv[3] || "./run";
const MAX_EXTRA = 6, N_TOKENS = 3, OTHER = 6301, OTHER_SLUG = "paydate-solana-pool-depth";
fs.mkdirSync(`${OUT}/raw`, { recursive: true });
const tokens = JSON.parse(fs.readFileSync(`${RUN56}/../tokens.json`, "utf8")).tokens;
const raws = fs.readdirSync(`${RUN56}/raw`).map(f => ({ f, j: JSON.parse(fs.readFileSync(`${RUN56}/raw/${f}`, "utf8")) }));
const findAnswer = (o, d = 0) => { if (!o || typeof o !== "object" || d > 6) return null; if ("verdict" in o && ("subject" in o || "signals" in o)) return o; for (const v of Object.values(o)) { const x = findAnswer(v, d + 1); if (x) return x; } return null; };
const findNum = (o, re, d = 0) => { if (!o || typeof o !== "object" || d > 6) return null; for (const [k, v] of Object.entries(o)) { if (re.test(k) && typeof v === "number") return { key: k, value: v }; } for (const v of Object.values(o)) { const x = findNum(v, re, d + 1); if (x) return x; } return null; };

const signer = await loadBuyer();
const bal = await usdcBalance(signer.address);
if (bal < 0.03) { console.log(`ABORT: buyer devnet USDC ${bal} < 0.03`); process.exit(0); }
const pfetch = payingFetch(signer);
let extra = 0; const rows = [];

// Rule (transparent, documented in REPORT.md):
// REJECT if fraud in {HIGH, LIKELY_FRAUD} or wash in {wash, likely_wash} or independent pool liquidity < $1,000.
// REVIEW if fraud in {ELEVATED, INCONCLUSIVE}, wash inconclusive, liquidity answer missing, liquidity < $10,000,
//        or the independent liquidity differs from Rugburn's own observed liquidity by more than 50%.
// HOLD (no rule fired) otherwise.
function decide(w, f, liq, ourLiq) {
  const reasons = [];
  const fv = String(f?.verdict || "").toUpperCase(), wv = String(w?.verdict || "").toLowerCase();
  if (["HIGH", "LIKELY_FRAUD"].includes(fv)) reasons.push(["REJECT", `fraud miner 6260 verdict ${fv}`]);
  if (["wash", "likely_wash", "wash_trading", "likely_wash_trading"].includes(wv)) reasons.push(["REJECT", `wash miner 6149 verdict ${wv}`]);
  if (liq != null && liq < 1000) reasons.push(["REJECT", `${OTHER_SLUG} pool liquidity $${liq.toFixed(0)} < $1,000`]);
  if (["ELEVATED", "INCONCLUSIVE", ""].includes(fv)) reasons.push(["REVIEW", `fraud miner 6260 verdict ${fv || "missing"}`]);
  if (["inconclusive", ""].includes(wv)) reasons.push(["REVIEW", `wash miner 6149 verdict ${wv || "missing"}`]);
  if (liq == null) reasons.push(["REVIEW", `${OTHER_SLUG} liquidity answer missing`]);
  else if (liq < 10000) reasons.push(["REVIEW", `${OTHER_SLUG} pool liquidity $${liq.toFixed(0)} < $10,000`]);
  if (liq != null && ourLiq != null && ourLiq > 0 && Math.abs(liq - ourLiq) / ourLiq > 0.5) reasons.push(["REVIEW", `independent liquidity $${liq.toFixed(0)} vs Rugburn-observed $${ourLiq.toFixed(0)} differ >50%`]);
  const decision = reasons.some(r => r[0] === "REJECT") ? "REJECT" : reasons.length ? "REVIEW" : "HOLD";
  return { decision, reasons: reasons.map(r => `${r[0]}: ${r[1]}`) };
}

for (const tok of tokens.filter(t => t.cohort === "older_active").slice(0, N_TOKENS)) {
  const w = raws.find(r => r.f.includes("_6149_" + tok.mint.slice(0, 8)));
  const f = raws.find(r => r.f.includes("_6260_" + tok.mint.slice(0, 8)));
  if (!w || !f || w.j.status !== 200 || f.j.status !== 200) { console.log("skip (no paid #56 answers)", tok.symbol); continue; }
  if (extra >= MAX_EXTRA) break;
  extra++;
  const r = await paidAsk(pfetch, OTHER, "LIQUIDITY_DEPTH_VERIFY_GENERAL", { pool: tok.pool, chain: "solana" });
  fs.writeFileSync(`${OUT}/raw/${String(extra).padStart(2, "0")}_${OTHER}_${tok.mint.slice(0, 8)}.json`, JSON.stringify(r, null, 1));
  const wa = findAnswer(w.j.body), fa = findAnswer(f.j.body);
  const liqHit = r.status === 200 ? findNum(r.body, /liquidity_usd|total_liquidity|liquidity|value_usd|^value$|^answer$/i) : null;
  const ourLiq = (fa?.signals || []).map(s => s?.evidence?.liquidity_usd).find(v => typeof v === "number") ?? null;
  const d = decide(wa, fa, liqHit?.value ?? null, ourLiq);
  const row = { symbol: tok.symbol, mint: tok.mint, pool: tok.pool,
    wash_verdict: wa?.verdict, wash_pct: wa?.wash_volume_pct, wash_tx: w.j.settlement?.transaction || "",
    fraud_verdict: fa?.verdict, fraud_score: fa?.risk_score, fraud_tx: f.j.settlement?.transaction || "",
    other_miner: OTHER_SLUG, other_http: r.status, other_latency_ms: r.ms, other_liquidity_usd: liqHit?.value ?? "", other_liquidity_field: liqHit?.key ?? "",
    other_summary: String(r.body?.summary || findAnswer(r.body)?.summary || JSON.stringify(r.body).slice(0, 200)).slice(0, 240),
    other_tx: r.settlement?.transaction || "", other_paid: r.status === 200 && !!r.settlement?.success,
    rugburn_observed_liquidity_usd: ourLiq ?? "", decision: d.decision, reasons: d.reasons.join(" | ") };
  rows.push(row);
  console.log(tok.symbol, row.decision, "liq", row.other_liquidity_usd, "tx", row.other_tx.slice(0, 12));
}
const cols = rows.length ? Object.keys(rows[0]) : [];
const esc = (v) => { const s = String(v ?? ""); return /[",\n]/.test(s) ? `"${s.replace(/"/g, '""')}"` : s; };
fs.writeFileSync(`${OUT}/results.csv`, [cols.join(","), ...rows.map(r => cols.map(c => esc(r[c])).join(","))].join("\n") + "\n");
console.log("DONE extra paid calls", extra, "usdc after", await usdcBalance(signer.address));
