package api

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"net/http"
	"net/url"
	"sort"
	"strings"
	"sync"
	"time"

	"rugburn-worker/internal/config"
	"rugburn-worker/internal/providerbudget"
	internalrpc "rugburn-worker/internal/rpc"
)

const (
	fraudEndpoint           = "/telegraph/fraud"
	fraudRulesVersion       = "fraud-v1.1"
	fraudFeature            = "telegraph_fraud"
	fraudFreshTTL           = 30 * time.Minute
	fraudMaxEntries         = 5000
	fraudDeployerReviewRisk = 55
	fraudBaseScore          = 0.05
	fraudRejectWeight       = 0.30
	fraudReviewWeight       = 0.10
	fraudLowCeiling         = 0.30
	fraudElevatedFloor      = 0.30
	fraudElevatedCeiling    = 0.69
	fraudHighFloor          = 0.70
	fraudIndependentRejects = 2
	fraudScope              = "Solana on-chain evidence only; no claim about who controls any wallet."
	fraudMethod             = "risk_score = min(1, 0.05 + 0.30*n_reject + 0.10*n_review), clamped by verdict: LOW <=0.30, ELEVATED 0.30..0.69, HIGH/LIKELY_FRAUD >=0.70; rounded to 6 decimals. This is a deterministic risk index, not a calibrated probability of fraud. REJECT maps to HIGH, >=2 independent reject rules maps to LIKELY_FRAUD; REVIEW to ELEVATED; HOLD to LOW; no usable control scan to INCONCLUSIVE with null score. A honeypot flag does not independently corroborate the sell-simulation rule that produced it. Exact allowlisted JitoSOL/mSOL mints treat mint/freeze authority as expected: LOW when no other risk rule fires, otherwise INCONCLUSIVE with null score and preserved evidence; never a flagged verdict."
)

// Fraud-only policy approved by Storm. Do not broaden the shared preflight
// allowlist or infer this status from a symbol, name, or a similar address.
var fraudKnownLSTs = map[string]string{
	"J1toso1uCk3RLmjorhTtrVwY9HJ7X8V9yYac6Y7kGCPn": "JitoSOL",
	"mSoLzYCxHdYgdzU16g5QSh3i5K3z3KZK7ytfqcJm7So":  "mSOL",
}

type fraudFunderCounts struct {
	Total   int `json:"total_tokens"`
	Flagged int `json:"rugged_tokens"`
}

type fraudState struct {
	mu       sync.Mutex
	results  map[string]washResultEntry
	inflight map[string]chan struct{}
	day      string
	fetches  int
	units    int
}

var fraudGlobal = &fraudState{results: map[string]washResultEntry{}, inflight: map[string]chan struct{}{}}

// Seams are replaced only by serial tests. No key or provider error is logged.
var (
	fraudFacts = func(s *Server, ctx context.Context, mint string) preflightFacts {
		return s.preflightScanFactsFor(ctx, mint, fraudReserveUnits, fraudRecordUsage)
	}
	fraudWash = func(s *Server, ctx context.Context, mint string) map[string]interface{} {
		return s.washAnswer(ctx, mint)
	}
	fraudMint    = validateFraudMint
	fraudFunders = loadFraudFunderCounts
	fraudLoad    = loadPersistedFraudAnswer
	fraudSave    = savePersistedFraudAnswer
	fraudBudget  = func(cfg config.Config, units int) bool {
		return providerbudget.GetStatus(cfg, "helius", fraudFeature, units).Allowed
	}
	fraudLogUsage = func(cfg config.Config, key *washDevKey, r *http.Request, status int, latency time.Duration, code string, units int) {
		logDeveloperAPIUsageFor(cfg, fraudEndpoint, key, r, status, latency, code, units)
	}
)

func fraudRecordUsage(cfg config.Config, method string, units int, meta map[string]interface{}) {
	_ = providerbudget.RecordUsage(cfg, "helius", method, fraudFeature, units, false, meta)
}

func (st *fraudState) resetDay() {
	day := washNow().UTC().Format("2006-01-02")
	if st.day != day {
		st.day, st.fetches, st.units = day, 0, 0
	}
}

// Reserve before starting work, including failed calls. Local reservations
// prevent concurrent requests outrunning delayed provider_usage_events inserts.
func fraudReserveUnits(cfg config.Config, units int) (bool, string) {
	if units <= 0 {
		units = 12
	}
	if !fraudBudget(cfg, units) {
		return false, "provider budget unavailable"
	}
	st := fraudGlobal
	st.mu.Lock()
	defer st.mu.Unlock()
	st.resetDay()
	limit := washEnvInt("PROVIDER_HELIUS_TELEGRAPH_FRAUD_DAILY_LIMIT_UNITS", 3000)
	if st.units+units > limit {
		return false, "local unit cap reached"
	}
	st.units += units
	return true, ""
}

func (s *Server) handleTelegraphFraud(w http.ResponseWriter, r *http.Request) {
	start := time.Now()
	ctx, cancel := context.WithTimeout(r.Context(), washTotalCap)
	defer cancel()
	if r.Method != http.MethodGet && r.Method != http.MethodPost {
		w.Header().Set("Allow", "GET, POST")
		writeWashError(w, 405, "method_not_allowed", "use GET ?subject= or POST {\"subject\"}")
		return
	}
	key, status, msg := s.authorizeWashKey(extractDeveloperKey(r))
	if key == nil {
		writeWashError(w, status, "unauthorized", msg)
		return
	}
	finish := func(status int, code string, units int) {
		go fraudLogUsage(s.config, key, r, status, time.Since(start), code, units)
	}
	if !s.washAllow("fraud:" + key.ID) {
		w.Header().Set("Retry-After", "1")
		writeWashError(w, 429, "rate_limited", "per-key rate limit exceeded")
		finish(429, "rate_limited", 0)
		return
	}
	subject := r.URL.Query().Get("subject")
	if r.Method == http.MethodPost {
		var b struct {
			Subject string `json:"subject"`
		}
		dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, 8<<10))
		if err := dec.Decode(&b); err != nil {
			writeWashError(w, 400, "invalid_body", "body must contain one JSON subject")
			finish(400, "invalid_body", 0)
			return
		}
		var extra interface{}
		if dec.Decode(&extra) != io.EOF {
			writeWashError(w, 400, "invalid_body", "body must contain one JSON object")
			finish(400, "invalid_body", 0)
			return
		}
		subject = b.Subject
	}
	mint, err := ValidateWashSubject(subject)
	if err != nil {
		writeWashError(w, 400, "unsupported_subject", err.Error())
		finish(400, "unsupported_subject", 0)
		return
	}
	body, unsupported := s.fraudAnswer(ctx, mint)
	if unsupported {
		writeWashError(w, 400, "unsupported_subject", "Solana mint only; wallets, token accounts and other programs are not supported")
		finish(400, "unsupported_subject", 0)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "private, no-store")
	_ = json.NewEncoder(w).Encode(body)
	finish(200, "", usageCostUnits(body))
}

// Per-mint single flight, bounded memory, and a caller deadline independent of
// legacy scanner/storage helpers which cannot yet accept cancellation.
func (s *Server) fraudAnswer(ctx context.Context, mint string) (map[string]interface{}, bool) {
	st := fraudGlobal
	for {
		st.mu.Lock()
		if e, ok := st.results[mint]; ok && validFraudPrior(e.body, mint, e.computedAt) && washNow().Sub(e.computedAt) < fraudFreshTTL {
			st.mu.Unlock()
			b := washMarkCached(e.body)
			b["cost_units"] = 0
			return b, false
		}
		if ch, busy := st.inflight[mint]; busy {
			st.mu.Unlock()
			select {
			case <-ch:
				continue
			case <-ctx.Done():
				return fraudUnknown(mint, "computation deadline reached"), false
			}
		}
		if len(st.inflight) >= 64 {
			st.mu.Unlock()
			return fraudUnknown(mint, "computation capacity reached"), false
		}
		ch := make(chan struct{})
		st.inflight[mint] = ch
		st.mu.Unlock()
		type result struct {
			body        map[string]interface{}
			unsupported bool
		}
		done := make(chan result, 1)
		go func() {
			b, unsupported, cacheable := s.computeFraud(ctx, mint)
			at := washNow()
			st.mu.Lock()
			if cacheable && ctx.Err() == nil {
				if len(st.results) >= fraudMaxEntries {
					var oldest string
					var oldestAt time.Time
					for k, e := range st.results {
						if oldest == "" || e.computedAt.Before(oldestAt) {
							oldest, oldestAt = k, e.computedAt
						}
					}
					delete(st.results, oldest)
				}
				st.results[mint] = washResultEntry{body: b, computedAt: at}
			} else {
				cacheable = false
			}
			close(ch)
			delete(st.inflight, mint)
			st.mu.Unlock()
			if cacheable {
				go fraudSave(s.config, mint, b, at)
			}
			done <- result{b, unsupported}
		}()
		select {
		case out := <-done:
			return out.body, out.unsupported
		case <-ctx.Done():
			return fraudUnknown(mint, "computation deadline reached"), false
		}
	}
}

func (s *Server) computeFraud(ctx context.Context, mint string) (map[string]interface{}, bool, bool) {
	// Across restarts, persisted fresh answers are still free. They must be
	// this rules version, this subject and have a valid timestamp.
	prior, at, _ := fraudLoad(ctx, s.config, mint)
	if validFraudPrior(prior, mint, at) && washNow().Sub(at) < fraudFreshTTL {
		b := washMarkCached(prior)
		b["cost_units"] = 0
		st := fraudGlobal
		st.mu.Lock()
		// Retain the original expiry, rather than extending TTL on a restart.
		if len(st.results) < fraudMaxEntries {
			st.results[mint] = washResultEntry{body: prior, computedAt: at}
		}
		st.mu.Unlock()
		return b, false, false
	}
	spent := 0
	fallback := func(reason string) (map[string]interface{}, bool, bool) {
		st := fraudGlobal
		st.mu.Lock()
		e, ok := st.results[mint]
		st.mu.Unlock()
		if ok && validFraudPrior(e.body, mint, e.computedAt) {
			prior, at = e.body, e.computedAt
		}
		if validFraudPrior(prior, mint, at) {
			b := washStaleBody(prior, at, reason, "last_answer")
			b["cached"], b["cost_units"] = true, spent
			// washStaleBody accepts generic JSON lists; normalise typed fraud signals.
			b["signals"] = append(fraudSignals(prior["signals"]), PreflightReason{Name: "stale_answer", Category: catObserved, Effect: effectNone, Evidence: map[string]interface{}{"source": "last_answer", "reason": reason, "computed_at": at.UTC().Format(time.RFC3339)}})
			return b, false, false
		}
		b := fraudUnknown(mint, reason)
		b["cost_units"] = spent
		return b, false, false
	}
	if ctx.Err() != nil {
		return fallback("computation deadline reached")
	}
	st := fraudGlobal
	st.mu.Lock()
	st.resetDay()
	if st.fetches >= washEnvInt("TELEGRAPH_FRAUD_MAX_FETCHES_PER_DAY", 60) {
		st.mu.Unlock()
		return fallback("daily computation cap reached")
	}
	st.fetches++
	st.mu.Unlock()
	if ok, _ := fraudReserveUnits(s.config, 1); !ok {
		return fallback("fraud provider budget exhausted")
	}
	spent = 1
	isMint, err := fraudMint(ctx, s.config, mint)
	go fraudRecordUsage(s.config, "getAccountInfo", 1, map[string]interface{}{"address": mint, "ok": err == nil})
	if err != nil {
		return fallback("mint account could not be verified")
	}
	if !isMint {
		return nil, true, false
	}
	f := fraudFacts(s, ctx, mint)
	spent += f.ScanCostUnits
	if ctx.Err() != nil {
		return fallback("computation deadline reached")
	}
	if f.Source == "" || f.Source == "none" || f.Authority == nil {
		return fallback("no usable on-chain control scan available")
	}
	wash := fraudWash(s, ctx, mint)
	if ctx.Err() != nil {
		return fallback("computation deadline reached")
	}
	counts, countsErr := fraudFunders(ctx, s.config, f.DeployerWallet)
	b := BuildFraudResponse(mint, f, wash, counts)
	if countsErr != nil {
		b["signals"] = append(fraudSignals(b["signals"]), PreflightReason{Name: "funder_history_unavailable", Category: catObserved, Effect: effectNone, Evidence: map[string]interface{}{"source": "deployer_clusters"}})
	}
	b["cost_units"] = BuildPreflightResponse(mint, f, wash)["cost_units"].(int) + 1
	b["fraud_cost_units"] = f.ScanCostUnits + 1
	b["wash_budget_bucket"] = washBudgetFeature
	b["stale"] = !f.ScannedAt.IsZero() && washNow().Sub(f.ScannedAt) > washFreshScanMaxAge || wash["stale"] == true
	return b, false, b["stale"] != true && b["verdict"] != "INCONCLUSIVE"
}

func validFraudPrior(b map[string]interface{}, mint string, at time.Time) bool {
	if b == nil || at.IsZero() || at.After(washNow()) || b["subject"] != mint || b["rules_version"] != fraudRulesVersion {
		return false
	}
	score, ok := b["risk_score"].(float64)
	if !ok || math.IsNaN(score) || math.IsInf(score, 0) || score < 0 || score > 1 || b["stale"] == true {
		return false
	}
	switch b["verdict"] {
	case "LOW", "ELEVATED", "HIGH", "LIKELY_FRAUD":
		if _, knownLST := fraudKnownLSTs[mint]; knownLST && b["verdict"] != "LOW" {
			return false
		}
		return b["risk_score"] != nil
	}
	return false
}

func fraudSignals(v interface{}) []PreflightReason {
	if rs, ok := v.([]PreflightReason); ok {
		return append([]PreflightReason{}, rs...)
	}
	var rs []PreflightReason
	b, _ := json.Marshal(v)
	_ = json.Unmarshal(b, &rs)
	if rs == nil {
		rs = []PreflightReason{}
	}
	return rs
}

func fraudUnknown(mint, reason string) map[string]interface{} {
	return map[string]interface{}{
		"subject": mint, "verdict": "INCONCLUSIVE", "risk_score": nil,
		"signals": []PreflightReason{}, "summary": "INCONCLUSIVE: " + reason + ". " + fraudScope,
		"inconclusive_reason": reason, "chain": "solana", "source": "rugburn",
		"as_of": washNow().UTC().Format(time.RFC3339), "rules_version": fraudRulesVersion,
		"cost_units": 0, "cached": false, "stale": false, "method": fraudMethod,
	}
}

func BuildFraudResponse(mint string, f preflightFacts, wash map[string]interface{}, counts fraudFunderCounts) map[string]interface{} {
	if f.Source == "" || f.Source == "none" || f.Authority == nil {
		return fraudUnknown(mint, "no usable on-chain control scan available")
	}
	_, rs := EvaluatePreflight(mint, f, wash)
	lstName, knownLST := fraudKnownLSTs[mint]
	if knownLST {
		for i := range rs {
			switch rs[i].Name {
			case "mint_authority_active", "freeze_authority_active":
				rs[i].Effect = effectNone
				rs[i].Note = "Expected authority on this exact allowlisted liquid-staking mint; not a fraud signal."
			}
		}
		rs = append(rs, PreflightReason{
			Name: "known_lst_policy", Category: catObserved, Effect: effectNone,
			Evidence: map[string]interface{}{"source": "rugburn fraud exact-mint allowlist", "mint": mint, "list_entry": lstName},
			Note:     "Expected mint/freeze authority does not flag this LST. Other risk signals are preserved and result in INCONCLUSIVE rather than a flagged verdict; this is a policy exception, not proof of safety.",
		})
	}
	if h := f.DeployerHistory; h.Known && h.Risk >= fraudDeployerReviewRisk {
		rs = append(rs, PreflightReason{Name: "deployer_history_risk", Category: catDerived, Effect: effectReview,
			Evidence: map[string]interface{}{"source": "token_scan.deployer_intelligence.history", "risk": h.Risk, "review_at": fraudDeployerReviewRisk, "total_scans": h.TotalScans, "weak_scans": h.WeakScans, "honeypot_scans": h.HoneypotScans}})
	}
	if counts.Flagged >= 1 {
		rs = append(rs, PreflightReason{Name: "funder_prior_rugs", Category: catDerived, Effect: effectReview,
			Evidence: map[string]interface{}{"source": "deployer_clusters", "total_tokens": counts.Total, "rugged_tokens": counts.Flagged},
			Note:     "Stored cluster counts flag honeypots or safety scores below 50; these are risk classifications, not proof of theft or common wallet ownership."})
	}
	nr, nv := 0, 0
	// Deduplicate by named rule. Never count IsHoneypot again after the
	// sell-simulation reason: the scanner derives that flag from the same tax.
	seen := map[string]bool{}
	for _, r := range rs {
		if seen[r.Name] {
			continue
		}
		seen[r.Name] = true
		if r.Effect == effectReject {
			nr++
		}
		if r.Effect == effectReview {
			nv++
		}
	}
	if knownLST && (nr > 0 || nv > 0) {
		b := fraudUnknown(mint, "known liquid-staking mint has additional risk signals; this policy abstains rather than flags it")
		b["signals"] = rs
		b["scan_as_of"] = f.ScannedAt.UTC().Format(time.RFC3339)
		return b
	}
	v := "LOW"
	score := min(1.0, fraudBaseScore+fraudRejectWeight*float64(nr)+fraudReviewWeight*float64(nv))
	switch {
	case nr >= fraudIndependentRejects:
		v = "LIKELY_FRAUD"
		score = max(fraudHighFloor, score)
	case nr > 0:
		v = "HIGH"
		score = max(fraudHighFloor, score)
	case nv > 0:
		v = "ELEVATED"
		score = max(fraudElevatedFloor, min(fraudElevatedCeiling, score))
	default:
		score = min(fraudLowCeiling, score)
	}
	rank := map[string]int{effectReject: 0, effectReview: 1, effectNone: 2}
	sort.SliceStable(rs, func(i, j int) bool { return rank[rs[i].Effect] < rank[rs[j].Effect] })
	top := []string{}
	for _, r := range rs {
		if r.Effect != effectNone && len(top) < 2 {
			top = append(top, r.Name)
		}
	}
	if len(top) == 0 {
		top = append(top, "no reject or review rule fired")
	}
	b := fraudUnknown(mint, "")
	delete(b, "inconclusive_reason")
	b["verdict"], b["risk_score"], b["signals"] = v, roundTo(score, 6), rs
	b["summary"] = fmt.Sprintf("%s (risk index %.6f): %s. %s", v, score, strings.Join(top, ", "), fraudScope)
	b["scan_as_of"] = f.ScannedAt.UTC().Format(time.RFC3339)
	return b
}

// Confirm account type, not merely base58 shape. Wallets and SPL token
// accounts share the same address syntax as mints.
// fraudMintRPC runs getAccountInfo through the shared RPC provider pool
// (critical tier: Alchemy, Alchemy fallback, Chainstack, then gatekeeper), so a
// single throttled or exhausted provider no longer turns every answer into
// INCONCLUSIVE. Replaced only by serial tests.
var fraudMintRPC = func(ctx context.Context, cfg config.Config, params []any, out any) error {
	return internalrpc.GetProviderPool(cfg).For(internalrpc.TierCritical).RawCall(ctx, "getAccountInfo", params, out)
}

const fraudMintTimeout = 8 * time.Second

func validateFraudMint(ctx context.Context, cfg config.Config, mint string) (bool, error) {
	ctx, cancel := context.WithTimeout(ctx, fraudMintTimeout)
	defer cancel()
	var result *struct {
		Value *struct {
			Owner string `json:"owner"`
			Data  struct {
				Parsed struct {
					Type string `json:"type"`
				} `json:"parsed"`
			} `json:"data"`
		} `json:"value"`
	}
	params := []any{mint, map[string]string{"encoding": "jsonParsed", "commitment": "confirmed"}}
	if err := fraudMintRPC(ctx, cfg, params, &result); err != nil || result == nil {
		return false, errors.New("RPC unavailable")
	}
	if result.Value == nil {
		return false, nil
	}
	a := result.Value
	return (a.Owner == "TokenkegQfeZyiNwAJbNbGKPFXCWuBvf9Ss623VQ5DA" || a.Owner == "TokenzQdBNbLqP5VEhdkAS6EPFLC1PHnBqCXEpPxuEb") && a.Data.Parsed.Type == "mint", nil
}

func fraudGet(ctx context.Context, cfg config.Config, path string, out interface{}) error {
	if cfg.SupabaseURL == "" || cfg.SupabaseServiceRole == "" {
		return errors.New("storage unavailable")
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, strings.TrimRight(cfg.SupabaseURL, "/")+path, nil)
	if err != nil {
		return errors.New("storage unavailable")
	}
	req.Header.Set("apikey", cfg.SupabaseServiceRole)
	req.Header.Set("Authorization", "Bearer "+cfg.SupabaseServiceRole)
	resp, err := (&http.Client{Timeout: 3 * time.Second}).Do(req)
	if err != nil {
		return errors.New("storage unavailable")
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		return errors.New("storage unavailable")
	}
	return json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(out)
}

func loadFraudFunderCounts(ctx context.Context, cfg config.Config, deployer string) (fraudFunderCounts, error) {
	if deployer == "" {
		return fraudFunderCounts{}, nil
	}
	if _, err := ValidateWashSubject(deployer); err != nil {
		return fraudFunderCounts{}, err
	}
	q := url.Values{"select": {"total_tokens,rugged_tokens"}, "member_burners": {"cs.{" + deployer + "}"}, "order": {"rugged_tokens.desc"}, "limit": {"1"}}
	var rows []fraudFunderCounts
	err := fraudGet(ctx, cfg, "/rest/v1/deployer_clusters?"+q.Encode(), &rows)
	if len(rows) > 0 {
		return rows[0], err
	}
	return fraudFunderCounts{}, err
}

func loadPersistedFraudAnswer(ctx context.Context, cfg config.Config, mint string) (map[string]interface{}, time.Time, error) {
	var rows []struct {
		Body map[string]interface{} `json:"body"`
		At   time.Time              `json:"computed_at"`
	}
	q := url.Values{"select": {"body,computed_at"}, "mint": {"eq." + mint}, "limit": {"1"}}
	err := fraudGet(ctx, cfg, "/rest/v1/telegraph_fraud_answers?"+q.Encode(), &rows)
	if len(rows) > 0 {
		return rows[0].Body, rows[0].At, err
	}
	return nil, time.Time{}, err
}

func savePersistedFraudAnswer(cfg config.Config, mint string, b map[string]interface{}, at time.Time) {
	if cfg.SupabaseURL == "" || cfg.SupabaseServiceRole == "" {
		return
	}
	row := map[string]interface{}{"mint": mint, "verdict": b["verdict"], "risk_score": b["risk_score"], "body": b, "computed_at": at.UTC().Format(time.RFC3339Nano), "updated_at": at.UTC().Format(time.RFC3339Nano)}
	payload, err := json.Marshal(row)
	if err != nil {
		return
	}
	req, err := http.NewRequest(http.MethodPost, strings.TrimRight(cfg.SupabaseURL, "/")+"/rest/v1/telegraph_fraud_answers?on_conflict=mint", bytes.NewReader(payload))
	if err != nil {
		return
	}
	req.Header.Set("apikey", cfg.SupabaseServiceRole)
	req.Header.Set("Authorization", "Bearer "+cfg.SupabaseServiceRole)
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Prefer", "resolution=merge-duplicates,return=minimal")
	resp, err := (&http.Client{Timeout: 3 * time.Second}).Do(req)
	if err == nil {
		resp.Body.Close()
	}
}
