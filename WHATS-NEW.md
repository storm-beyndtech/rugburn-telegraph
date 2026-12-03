# What's new (3 Dec 2026)

Source and tests re-synced from Rugburn `main` at commit `8104ba1c89c0b3a321831775441caea020d28163`. The previous snapshot was `1b58079` (23 Nov).

## Fraud miner (6260)
- `rugburn-fraud-detection`, registration 6260, serves `FRAUD_DETECTION_GENERAL` on Solana through Telegraph.
- Source: `source/rugburn-worker/internal/api/telegraph_fraud.go`. Tests: `tests/rugburn-worker/internal/api/telegraph_fraud_test.go`, plus a synthetic fixture set in `testdata/fraud_cases.json`. Miner config: `miner/miner.fraud.v1.yaml`.
- It states observed signals and doesn't infer intent. The signals are authority state (mint and freeze), holder concentration, LP lock state, liquidity, token age, scanner honeypot and sell-simulation tax, deployer and funder rug history from stored clusters, and the wash result when one exists. There's a policy for known LSTs and stablecoins, so those don't get flagged.
- Mint validation goes through the RPC pool (#32).

## Fixes since 23 Nov
- **#35:** wash now caches the full control scan, so a fraud call right after a wash on the same mint reuses it. Before the fix that order returned INCONCLUSIVE 6 of 6. In the paid run it returned a verdict 5 of 5, taking 0.4 to 0.8 s on the miner side and costing about 1 unit.
- **#34:** Telegraph calls now record the real Helius units used in `api_usage_events`, instead of a flat estimate.

## Paid use cases, run through Telegraph on devnet
These were run on 3 Dec 2026. The customer is simulated, but every payment and receipt is a real, finalized devnet record. There were 13 settled payments of $0.01 in total.
- [`use-cases/56-launchpad-screener/`](use-cases/56-launchpad-screener/) covers recurring use (#56). A launchpad screens 5 new tokens by buying wash and then fraud from our miners, which made 10 paid calls. Revenue was $0.10 against about $0.012 of estimated Helius cost (an upper bound), so the margin is about 88% before hosting and 71% after the Fly server. 8 of 10 answers were conclusive, and the median end-to-end time was 11 s. See `FLOW.md` to rerun it and `REPORT.md` for the numbers and caveats.
- [`use-cases/55-agent-to-agent-listing/`](use-cases/55-agent-to-agent-listing/) covers a funded workflow between agents (#55). The same buyer also paid another team's liquidity miner, `paydate-solana-pool-depth` (6301), and combined the three answers into HOLD / REVIEW / REJECT. All 3 tokens came out REVIEW. paydate's liquidity matched GeckoTerminal within 2 to 4%.

Known limits:
- Fraud returns ELEVATED for anything under 24 hours old, because of the `very_new_token` signal.
- Telegraph doesn't pass our cost units or evidence values through to the buyer, so the cost figures are our own estimates.
- How much of each $0.01 reaches the miner can't be seen from the receipt.

## Next: funding topology
This is a premium tier that traces who funded a deployer and whether those funders sit behind earlier rugs. It's planned as its own paid route, with cached, shallow and deep levels and a hard credit cap per call. A partial result will be marked as partial. It will be proposed as a child intent under `FRAUD_DETECTION`.
