# #55 — funded workflow between independently developed agents — REPORT

**Run: 3 Dec 2026, 17:00 WAT. SIMULATED buyer agent; real tokens, real answers, devnet test money.** The buyer agent bought wash and fraud answers from **our** miners and a pool-liquidity answer from **another team's** miner, all through Telegraph, then combined them into one decision.

- Other team's miner: **`paydate-solana-pool-depth`** (registration 6301, "Paydate Treasury Intelligence", active, $0.01 minimum), intent `LIQUIDITY_DEPTH_VERIFY_GENERAL`, leaderboard rank #2 for that intent at epoch 110.
- Paid calls in this phase: **3 of the allowed 6**, each $0.01 devnet USDC, all settled (finalized on devnet). The wash and fraud answers were the paid #56 answers (10 payments there), so each decision rests on 3 payments.
- Same buyer wallet `ZwfNhtaefy5tFbT426fj7jv3j73ThY1KunB4Sy2vHXJ`.

## Decisions
| Token | Wash 6149 | Fraud 6260 | Liquidity 6301 (paydate) | GeckoTerminal reserve | Decision | Evidence |
|---|---|---|---|---|---|---|
| S-CLAUDIA | organic (22.25%) [tx](https://explorer.solana.com/tx/5noym1d36sophcuS3xSvyyjK4fr5BvKhu32kEYi4yXW9Agnmswh8QVMkQjatTn6LwjNEJWifXUcarTzXnhNDxo7u?cluster=devnet) | ELEVATED 0.3 [tx](https://explorer.solana.com/tx/4pF4AGLtRr5nKeC3CqBdvrnreYLfpcg6VDDUgeCzY8HUfkPJdVE7LHXzKBeTTDEcDXyWm4mCi7ALxBbFXxexvQYh?cluster=devnet) | $30,957 [tx](https://explorer.solana.com/tx/2An1MzdxA1eR1JyDDbUBjmacv1rhddZ1Wd1SfQk2GCULudScdb8whD6Rio6YJoUwFrXFP8Aaw6WmD3bVK38GPjJD?cluster=devnet) | $29,676 (4.3% apart) | **REVIEW** | REVIEW: fraud miner 6260 verdict ELEVATED |
| MARS | organic (0.60%) [tx](https://explorer.solana.com/tx/4svbBjSbkBF8vgAZWt3DqRyEQn6kuviHdpZRXwt4vfZkeTuz5tndBsXaWoWMJ9hhcj8mR7sJ6UF5v5eo8kGozb4d?cluster=devnet) | ELEVATED 0.3 [tx](https://explorer.solana.com/tx/4m3fZbE9fJfdg1vynNygSV34WZKqU8oxHWKwu5J6ktzhSTdKSHvJYFPRpBLE9Ak6NJpdnow5Mx2sJSLMg2EzvELq?cluster=devnet) | $77,021 [tx](https://explorer.solana.com/tx/2FcZfsFUh6waJnHxGQkD4QBkHvcwqphM6KBCfPcUVzKUuPoHycZ6AxRcf8AigCMUJ1wkE1QJEKfs4pDRbSnjUmja?cluster=devnet) | $75,307 (2.3% apart) | **REVIEW** | REVIEW: fraud miner 6260 verdict ELEVATED |
| GROKIA | organic (0.00%) [tx](https://explorer.solana.com/tx/3YLPxSo42xRbBjgSyZmrxsK5Y7fiWwX598C5qJpv7xBctZw3EJgF6JEbT2YavpDHFx6ftCRpri8i7nbigLMc8DQL?cluster=devnet) | ELEVATED 0.3 [tx](https://explorer.solana.com/tx/32xbzTGyHAxyWgSYbV8kwuRSDx9JaRkxQedbEheYA3hYKykiLyaKZLLxQxqN2wFMF1fkejgLWFGdq9KME4eZBYHP?cluster=devnet) | $1,766 [tx](https://explorer.solana.com/tx/2sFEfBgcsonyGoDtXbSatKJY4ft59ZZTcp8A4X8E9H2CvvnsESNTHdq8jKrdWQnCqGrhnEoTEpFd4qa5aChtQ3Mp?cluster=devnet) | $1,848 (4.4% apart) | **REVIEW** | REVIEW: fraud miner 6260 verdict ELEVATED | REVIEW: paydate-solana-pool-depth pool liquidity $1766 < $10,000 |

Details per token are in `results.csv` / `decisions.json`; raw Telegraph responses in `run/raw/`.

## Rule (transparent, in `combine.mjs`)
REJECT if fraud is HIGH / LIKELY_FRAUD, or wash is a wash verdict, or the independent pool liquidity is under $1,000. REVIEW if fraud is ELEVATED or INCONCLUSIVE, wash is inconclusive, the liquidity answer is missing, liquidity is under $10,000, or the independent and Rugburn-observed liquidity differ by more than 50%. HOLD only when no rule fires.

## Findings
- **All three decisions are REVIEW.** For all three tokens the fraud miner's 0.30 ELEVATED (all three carry `very_new_token`, under 24 hours old) fires REVIEW by itself; GROKIA also trips the liquidity rule ($1,766 under $10,000). So the combined rule did not change any decision that fraud alone had not already set; the other agent's answer only added a second reason on GROKIA.
- **Independent corroboration of liquidity.** paydate's chain-read figures are within 2.3–4.4% of GeckoTerminal's reserve at selection ($30,957 vs $29,676; $77,021 vs $75,307; $1,766 vs $1,848), so the buyer has a figure from a third party that does not come from Rugburn.
- **What the rule's age gate does.** Because every token under 24 hours gets ELEVATED, nothing launched today can reach HOLD under this rule. If the age flag were ignored, S-CLAUDIA and MARS (organic wash, liquidity over $10k) would be HOLD and GROKIA REVIEW. That is a sensitivity note, not the decision.
- **Rule limit:** the cross-check between paydate's liquidity and Rugburn's own observed liquidity could not run, because Telegraph's response carries only signal names, not Rugburn's evidence values. It stayed inert.

## Cost and revenue of the workflow
3 extra payments = $0.03. paydate's 6301 answers took 3.8–5.4 s end-to-end through Telegraph (first call 5,367 ms, miner-side 1,128 ms). Cost to the other team is theirs; for our part, the wash and fraud estimates are in the #56 report (about 2345 units ≈ $0.0117 for all 10 answers). The paydate answers cost us nothing but the $0.01 each.

## Limits
Three tokens, one pool-liquidity answer each; paydate's validation for this intent was still `queued` (routable) when probed. Decisions are an illustrative rule, not a calibrated model, and say nothing about who controls any wallet.
