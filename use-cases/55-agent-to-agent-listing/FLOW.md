# #55: funded workflow between independently developed agents

Status (3 Dec 2026, 17:02 WAT): **executed.** 3 extra paid calls to 6301, 3 finalized devnet payments, 3 decisions (see `REPORT.md`, `results.csv`).

## Agents
- **Buyer**: the same SIMULATED launchpad agent and devnet wallet as #56 (`ZwfNhtaefy5tFbT426fj7jv3j73ThY1KunB4Sy2vHXJ`).
- **Rugburn** (our team): 6149 `rugburn-wash-trading`, 6260 `rugburn-fraud-detection`.
- **Another team's miner**: registration **6301, slug `paydate-solana-pool-depth`** ("Paydate Treasury Intelligence"), status `active`, $0.01 minimum, base URL `paydate.vercel.app`. Intent used: **LIQUIDITY_DEPTH_VERIFY_GENERAL** — "Total liquidity in US dollars of one Solana DEX pool… reads the pool vaults from chain" (Orca, Raydium, Meteora, PumpSwap, …). On the leaderboard (epoch 110) it ranks #2 for that intent (score 0.1228); its validation for this intent is `queued`, `routable: true`.
- Why it adds value: an independent, chain-read liquidity figure for the token's pool, which checks Rugburn's own liquidity observation and feeds the low-liquidity rule.

## Flow (same x402 mechanics as uc56/telegraph-route/FLOW.md)
1. Reuse the wash + fraud answers bought through Telegraph in the #56 run for up to 3 hours-old tokens.
2. Buyer `POST /engine/v1/ask/6301` with `{"intent":"LIQUIDITY_DEPTH_VERIFY_GENERAL","params":{"pool":"<pool address>","chain":"solana"}}` → 402 (Solana-devnet exact, 10000 units devnet USDC to `G53Ebe…8bix`) → pay → `{"result":{"liquidity_usd":…}}` + `PAYMENT-RESPONSE` + `x-telegraph-receipt`. Input used: the token's PumpSwap pool address from GeckoTerminal, `chain: solana`.
3. Combine into one decision with the rule below. Cap: 6 extra paid calls (plan uses 3).

```mermaid
sequenceDiagram
    participant B as Buyer agent (simulated launchpad)
    participant T as Telegraph node
    participant R as Rugburn miners 6149 + 6260
    participant P as paydate-solana-pool-depth (6301, other team)
    B->>T: ask WASH (6149) + pay 0.01 devnet USDC
    T->>R: dispatch
    R-->>B: wash verdict (+ receipt)
    B->>T: ask FRAUD (6260) + pay 0.01
    T->>R: dispatch
    R-->>B: fraud verdict (+ receipt)
    B->>T: ask LIQUIDITY_DEPTH_VERIFY (6301) + pay 0.01
    T->>P: dispatch
    P-->>B: pool liquidity USD (+ receipt)
    B->>B: rule -> HOLD / REVIEW / REJECT with evidence
```

## Decision rule (implemented in `combine.mjs`)
- **REJECT** if fraud is HIGH / LIKELY_FRAUD, or wash is a wash verdict, or paydate's pool liquidity < $1,000.
- **REVIEW** if fraud is ELEVATED / INCONCLUSIVE, wash is inconclusive, the liquidity answer is missing, liquidity < $10,000, or paydate's liquidity and Rugburn's observed liquidity differ by > 50%.
- **HOLD** (no rule fired) otherwise. Every fired rule is listed as evidence with the miner that produced it.

## Reproduce
```bash
cd use-cases/55-agent-to-agent-listing
node combine.mjs ../uc56/telegraph-route/run ./run    # needs the #56 run in `../uc56/telegraph-route/run` + >=0.03 devnet USDC
```
