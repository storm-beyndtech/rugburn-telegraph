// Telegraph paid-ask client (x402 "exact" scheme, Solana devnet USDC).
// The buyer key is read from a file and never printed or written anywhere else.
import fs from "node:fs";
import { x402Client, wrapFetchWithPayment, decodePaymentResponseHeader } from "@x402/fetch";
import { ExactSvmScheme } from "@x402/svm/exact/client";
import { createKeyPairSignerFromBytes } from "@solana/kit";

export const NODE = "https://devnode.telegraphprotocol.com";
export const SOLANA_DEVNET = "solana:EtWTRABZaYq6iMfeYKouRu166VU2xqa1";
export const DEVNET_USDC = "4zMMC9srt5Ri5X14GAgXhaHii3GnPAEERYPJgZJDncDU";
export const RPC = "https://api.devnet.solana.com";
export const MAX_ATOMIC = 10000n; // refuse any challenge above $0.01 (6 decimals)

export async function loadBuyer(path = process.env.BUYER_KEYPAIR || "./buyer-keypair.json") {
  const bytes = Uint8Array.from(JSON.parse(fs.readFileSync(path, "utf8")));
  return createKeyPairSignerFromBytes(bytes);
}

export async function usdcBalance(owner) {
  const r = await fetch(RPC, { method: "POST", headers: { "content-type": "application/json" },
    body: JSON.stringify({ jsonrpc: "2.0", id: 1, method: "getTokenAccountsByOwner",
      params: [owner, { mint: DEVNET_USDC }, { encoding: "jsonParsed" }] }) }).then(r => r.json());
  let ui = 0;
  for (const a of r.result?.value || []) ui += Number(a.account.data.parsed.info.tokenAmount.uiAmount || 0);
  return ui;
}

export function payingFetch(signer, log) {
  const client = new x402Client();
  client.register(SOLANA_DEVNET, new ExactSvmScheme(signer, { rpcUrl: RPC }));
  // Only the Solana-devnet exact option, and never more than $0.01.
  client.registerPolicy((v, reqs) => reqs.filter(r => r.network === SOLANA_DEVNET && r.scheme === "exact" && BigInt(r.amount) <= MAX_ATOMIC));
  client.onAfterPaymentCreation(async (ctx) => { log && log({ event: "payment_created", requirements: ctx?.selectedRequirements || ctx?.paymentRequirements }); });
  return wrapFetchWithPayment(fetch, client);
}

// Unpaid probe: returns the 402 challenge (free, no signing).
export async function probe(registrationId, intent, params) {
  const t0 = Date.now();
  const r = await fetch(`${NODE}/engine/v1/ask/${registrationId}`, { method: "POST",
    headers: { "content-type": "application/json" }, body: JSON.stringify({ intent, params }) });
  const body = await r.json().catch(() => ({}));
  const pr = r.headers.get("payment-required");
  let challenge = null;
  if (pr) challenge = JSON.parse(Buffer.from(pr, "base64").toString("utf8"));
  return { status: r.status, ms: Date.now() - t0, body, challenge };
}

// Paid ask: 402 -> sign devnet USDC transfer -> resend with PAYMENT-SIGNATURE -> answer + PAYMENT-RESPONSE.
export async function paidAsk(pfetch, registrationId, intent, params) {
  const t0 = Date.now();
  const r = await pfetch(`${NODE}/engine/v1/ask/${registrationId}`, { method: "POST",
    headers: { "content-type": "application/json" }, body: JSON.stringify({ intent, params }) });
  const ms = Date.now() - t0;
  const text = await r.text();
  let body; try { body = JSON.parse(text); } catch { body = { raw: text.slice(0, 2000) }; }
  const hdr = r.headers.get("payment-response") || r.headers.get("x-payment-response");
  let settlement = null;
  if (hdr) { try { settlement = decodePaymentResponseHeader(hdr); } catch { settlement = { undecoded: true }; } }
  const headers = {};
  for (const [k, v] of r.headers) if (/^x-|request|receipt|trace|telegraph/i.test(k) && !/cf-|nel|report/i.test(k)) headers[k] = v;
  return { status: r.status, ms, body, settlement, headers };
}
