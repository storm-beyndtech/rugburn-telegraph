// SIMULATED launchpad customer (#56): buys wash then fraud for each token THROUGH TELEGRAPH's x402 flow.
// Caps: <=5 tokens, <=10 paid calls, abort if cumulative reported Helius units > 2500 (predictive),
// or any stale / budget-limited answer. One-shot, no loop left running.
import fs from "node:fs";
import { loadBuyer, usdcBalance, payingFetch, paidAsk } from "./tgpay.mjs";

const OUT = process.argv[2] || "./run";
const TOKENS = process.argv[3] || "./tokens.json";
const MAX_TOKENS = 5, MAX_PAID = 10, MAX_UNITS = 2500;
fs.mkdirSync(`${OUT}/raw`, { recursive: true });
const { tokens } = JSON.parse(fs.readFileSync(TOKENS, "utf8"));
const signer = await loadBuyer();
const state = { paid_calls: 0, units: 0, max_pair_units: 0, abort: null, buyer: signer.address };
const rows = [], events = [];
const log = (e) => events.push({ at: new Date().toISOString(), ...e });
const pfetch = payingFetch(signer, log);

const bal0 = await usdcBalance(signer.address);
state.usdc_before = bal0;
if (bal0 < 0.10) { state.abort = `buyer devnet USDC ${bal0} < 0.10 needed for 10 calls`; finish(); }

// Find the answer object inside Telegraph's envelope (we don't assume its exact shape).
function findAnswer(o, depth = 0) {
  if (!o || typeof o !== "object" || depth > 6) return null;
  if ("verdict" in o && ("subject" in o || "signals" in o)) return o;
  for (const v of Object.values(o)) { const f = findAnswer(v, depth + 1); if (f) return f; }
  return null;
}
function pick(o, re, depth = 0, out = {}) {
  if (!o || typeof o !== "object" || depth > 4) return out;
  for (const [k, v] of Object.entries(o)) {
    if (re.test(k) && (typeof v === "string" || typeof v === "number")) out[k] = v;
    else if (v && typeof v === "object" && !Array.isArray(v) && k !== "signals") pick(v, re, depth + 1, out);
  }
  return out;
}

async function buy(tok, regId, intent) {
  if (state.paid_calls >= MAX_PAID) throw new Error("paid-call cap");
  state.paid_calls++;
  const r = await paidAsk(pfetch, regId, intent, { subject: tok.mint });
  fs.writeFileSync(`${OUT}/raw/${String(state.paid_calls).padStart(2, "0")}_${regId}_${tok.mint.slice(0, 8)}.json`, JSON.stringify(r, null, 1));
  const a = findAnswer(r.body) || {};
  const ids = pick(r.body, /(^|_)(id|request_id|receipt|receipt_id|job_id|task_id|trace_id)$|^(miner|miner_id|miner_slug|registration_id|answered_by)$/i);
  const units = a.cost_units ?? a.cost?.budget_units ?? null;
  const row = {
    cohort: tok.cohort, symbol: tok.symbol, mint: tok.mint, age_at_selection: tok.age, why_chosen: tok.why_chosen,
    requested_miner: regId, intent, http_status: r.status, latency_ms: r.ms,
    telegraph_ids: JSON.stringify(ids), answered_by: ids.miner_slug || ids.miner || ids.miner_id || ids.registration_id || "",
    payment_tx: r.settlement?.transaction || "", payment_network: r.settlement?.network || "", payment_success: r.settlement?.success ?? "",
    payer: r.settlement?.payer || "", price_usdc: r.status === 200 && r.settlement?.success ? 0.01 : 0,
    verdict: a.verdict ?? "", risk_score: a.risk_score ?? "", wash_volume_pct: a.wash_volume_pct ?? "",
    cached: a.cached ?? "", stale: a.stale ?? "", cost_units: units ?? "", cost_units_source: units == null ? "not exposed in Telegraph response" : "answer.cost_units",
    inconclusive_reason: (a.inconclusive_reason || "").slice(0, 200),
  };
  rows.push(row);
  console.log(`  ${intent.split("_")[0]} ${tok.symbol} -> http ${r.status} ${row.verdict} units=${row.cost_units} tx=${row.payment_tx.slice(0, 12)} ${r.ms}ms`);
  if (units != null) state.units += Number(units);
  if (r.status !== 200) state.abort = `${intent} http ${r.status}`;
  else if (a.stale === true) state.abort = `${intent} stale answer`;
  else if (/budget exhausted|daily computation cap|budget unavailable|unit cap/i.test(JSON.stringify(r.body))) state.abort = `${intent} budget-limited`;
  else if (state.units > MAX_UNITS) state.abort = `units ${state.units} > ${MAX_UNITS}`;
  return row;
}

function writeCsv() {
  if (!rows.length) return;
  const cols = Object.keys(rows[0]);
  const esc = (v) => { const s = String(v ?? ""); return /[",\n]/.test(s) ? `"${s.replace(/"/g, '""')}"` : s; };
  fs.writeFileSync(`${OUT}/results.csv`, [cols.join(","), ...rows.map(r => cols.map(c => esc(r[c])).join(","))].join("\n") + "\n");
}
function finish() {
  writeCsv();
  fs.writeFileSync(`${OUT}/run_state.json`, JSON.stringify({ state, events, finished_at: new Date().toISOString() }, null, 1));
  console.log("DONE", JSON.stringify(state));
  process.exit(0);
}

console.log(`SIMULATED launchpad customer, buyer ${signer.address}, devnet USDC ${bal0}`);
for (const tok of tokens.slice(0, MAX_TOKENS)) {
  if (state.max_pair_units && state.units + state.max_pair_units > MAX_UNITS) { state.abort = `predictive guard: ${state.units} + ${state.max_pair_units} > ${MAX_UNITS}`; break; }
  const before = state.units;
  await buy(tok, 6149, "WASH_TRADING_DETECTION_GENERAL"); writeCsv(); if (state.abort) break;
  await buy(tok, 6260, "FRAUD_DETECTION_GENERAL"); writeCsv(); if (state.abort) break;
  state.max_pair_units = Math.max(state.max_pair_units, state.units - before);
}
state.usdc_after = await usdcBalance(signer.address);
finish();
