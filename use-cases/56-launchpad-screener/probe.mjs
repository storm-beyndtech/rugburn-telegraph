import { probe } from "./tgpay.mjs";
const USDC = "EPjFWdd5AufqSSqeM2qN1xzybapC8G4wEGGkZwyTDt1v";
const cases = [
  [6149, "WASH_TRADING_DETECTION_GENERAL", { subject: USDC }],
  [6260, "FRAUD_DETECTION_GENERAL", { subject: USDC }],
  [6301, "LIQUIDITY_DEPTH_VERIFY_GENERAL", { pool: "SOL/USDC", chain: "solana" }],
];
for (const [id, intent, params] of cases) {
  const p = await probe(id, intent, params);
  const sol = (p.challenge?.accepts || []).find(a => a.network?.startsWith("solana:"));
  console.log(JSON.stringify({ id, intent, status: p.status, ms: p.ms, solana_option: sol || null, error: p.status !== 402 ? p.body : undefined }));
}
