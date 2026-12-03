# Buying Rugburn's answers through Telegraph's paid flow (#56)

Status (3 Dec 2026, 17:02 WAT): **executed end to end.** 10 paid calls, 10 finalized devnet payments, 10 Telegraph receipts (see `REPORT.md`, `results.csv`). Every step below was observed live.

## Actors
- **Buyer** (SIMULATED launchpad customer): new devnet-only keypair, address `ZwfNhtaefy5tFbT426fj7jv3j73ThY1KunB4Sy2vHXJ`. Key file `./buyer-keypair.json (set BUYER_KEYPAIR to override; never commit it)` (chmod 600, never printed).
- **Telegraph node**: `https://devnode.telegraphprotocol.com`, endpoint `POST /engine/v1/ask/{registrationId}` (direct ask to one miner; `POST /engine/v1/ask` lets Telegraph pick by rank).
- **Facilitator / fee payer**: `2wKupLR9q6wXYppw8Gr2NvWxKBUqm4PPJKkQfoxHDBg4` (from the challenge's `extra.feePayer`; it pays the Solana fee, so the buyer needs no SOL).
- **Pay-to**: `G53EbeTZSNsAn7bj6iMFUQnq3zpDdEbHhKkPRywo8bix` (Telegraph, devnet).
- **Miners**: 6149 `rugburn-wash-trading` (WASH_TRADING_DETECTION_GENERAL), 6260 `rugburn-fraud-detection` (FRAUD_DETECTION_GENERAL), both served by `rugburn-worker.fly.dev`.

## Steps
1. Buyer `POST /engine/v1/ask/6149` with `{"intent":"WASH_TRADING_DETECTION_GENERAL","params":{"subject":"<mint>"}}`.
2. Telegraph answers **HTTP 402**. Body lists `accepts`; header `payment-required` (base64 JSON, x402 v2) carries the exact terms. Observed for 6149, 6260 and 6301 (`probe-402.jsonl`):
   - `scheme: exact`, `network: solana:EtWTRABZaYq6iMfeYKouRu166VU2xqa1` (Solana devnet), `asset: 4zMMC9srt5Ri5X14GAgXhaHii3GnPAEERYPJgZJDncDU` (Circle devnet USDC), `amount: 10000` (= $0.01), `payTo: G53Ebe…8bix`, `extra.feePayer: 2wKup…DBg4`, `maxTimeoutSeconds: 60`.
   - Also offered (not used): `exact` on Base Sepolia (`eip155:84532`) and `escrow` on Sepolia (`eip155:11155111`, pre-funded Telegraph ledger balance).
3. Buyer's x402 client (`@x402/svm` ExactSvmScheme) builds a devnet `TransferChecked` of 0.01 USDC from its USDC account to pay-to, fee payer = facilitator, signs it, and resends the same POST with header `PAYMENT-SIGNATURE: <base64 payload>`. `tgpay.mjs` only accepts the Solana-devnet exact option and refuses any amount above 10000.
4. Telegraph verifies/settles the transfer, dispatches the ask to the requested registration (via the node's miner-dispatcher, which calls the miner's base URL with the API key installed at `/miner-dispatcher/miners/{slug}/api-key`; the dispatcher step itself is inferred from our miner setup notes; the dispatched answer and its `miner_id` were observed), and returns HTTP 200 with the answer envelope and two headers: `PAYMENT-RESPONSE` (`success`, `transaction` = devnet signature, `network`, `payer`) and `x-telegraph-receipt` (base64 JSON: `receipt_hash`, `rail: x402`, `payer`, `miner`, `intent`, `amount_uusdc: 10000`, `settlement: onchain`, `chain`, `tx_hash`, `timestamp`). The envelope has `miner_id`, `miner_name`, `result` (normalised: verdict, score or pct, signal names, summary), `cost_usd`, `duration_ms`, `signal_hash`. It does **not** include our `cost_units`.
5. Screener records ids, the devnet tx signature, the answering miner, verdict, latency and our `cost_units` (if Telegraph passes that field through).

Routing to our miner: confirmed. The direct-ask path takes the registration id; asking 6260 for the wash intent returns `503 no_compatible_miner` ("miner rugburn-fraud-detection does not serve intent WASH_TRADING_DETECTION_GENERAL"), so the node enforces which miner serves which intent.

Note: Telegraph's activity feed is public; only token mints are sent.

```mermaid
sequenceDiagram
    participant B as Buyer (simulated launchpad)
    participant T as Telegraph node /engine/v1/ask/{id}
    participant F as Facilitator (fee payer)
    participant S as Solana devnet
    participant D as miner-dispatcher
    participant M as Rugburn miner (6149 / 6260)
    B->>T: POST {intent, params:{subject: mint}}
    T-->>B: 402 payment-required (exact, devnet USDC 10000 to G53Ebe…)
    B->>B: build + sign TransferChecked 0.01 USDC (fee payer = facilitator)
    B->>T: POST same body + PAYMENT-SIGNATURE
    T->>F: verify / settle
    F->>S: submit transfer
    S-->>F: signature
    T->>D: dispatch ask
    D->>M: GET /telegraph/wash or /telegraph/fraud?subject=mint
    M-->>D: answer (verdict, signals, cost_units)
    D-->>T: answer
    T-->>B: 200 answer + PAYMENT-RESPONSE (tx signature)
```

## Reproduce
```bash
cd use-cases/56-launchpad-screener
npm install                      # @x402/fetch @x402/svm @solana/kit ...
node probe.mjs                   # free: shows the 402 challenge for 6149, 6260, 6301
# fund the buyer with devnet USDC (https://faucet.circle.com -> Solana Devnet -> paste the buyer address)
python3 select_tokens.py tokens.json          # 3 hours-old active pump.fun tokens + 2 fresh launches
node screener.mjs ./run ./tokens.json         # <=5 tokens, <=10 paid calls, aborts on >2,500 units / stale / budget
```
A different buyer: generate a devnet keypair as a 64-byte JSON array and point `loadBuyer(path)` at it.

## Observed timings
End-to-end 8.7–18.7 s per call (median 11.0 s) including payment settlement; miner-side `duration_ms` 0.4–8.5 s. Funding: the buyer was funded with 20 devnet USDC from Circle's faucet (reCAPTCHA, done by Storm); no SOL was needed because the facilitator pays the fee.
