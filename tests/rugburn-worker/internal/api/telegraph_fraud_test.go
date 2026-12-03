package api

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"rugburn-worker/internal/config"
	"rugburn-worker/internal/scanner"
)

func installFraudStubs(t *testing.T) {
	t.Helper()
	installWashStubs(t, &washStubs{})
	oldState := fraudGlobal
	oldFacts, oldWash, oldMint, oldFunders := fraudFacts, fraudWash, fraudMint, fraudFunders
	oldLoad, oldSave, oldBudget, oldLog := fraudLoad, fraudSave, fraudBudget, fraudLogUsage
	fraudGlobal = &fraudState{results: map[string]washResultEntry{}, inflight: map[string]chan struct{}{}}
	fraudFacts = func(*Server, context.Context, string) preflightFacts { return cleanFacts() }
	fraudWash = func(*Server, context.Context, string) map[string]interface{} { return pfWashOrganic }
	fraudMint = func(context.Context, config.Config, string) (bool, error) { return true, nil }
	fraudFunders = func(context.Context, config.Config, string) (fraudFunderCounts, error) {
		return fraudFunderCounts{}, nil
	}
	fraudLoad = func(context.Context, config.Config, string) (map[string]interface{}, time.Time, error) {
		return nil, time.Time{}, nil
	}
	fraudSave = func(config.Config, string, map[string]interface{}, time.Time) {}
	fraudBudget = func(config.Config, int) bool { return true }
	fraudLogUsage = func(config.Config, *washDevKey, *http.Request, int, time.Duration, string, int) {}
	t.Cleanup(func() {
		fraudGlobal = oldState
		fraudFacts, fraudWash, fraudMint, fraudFunders = oldFacts, oldWash, oldMint, oldFunders
		fraudLoad, fraudSave, fraudBudget, fraudLogUsage = oldLoad, oldSave, oldBudget, oldLog
	})
}

func doFraud(t *testing.T, method, subject, body string, auth bool) (*httptest.ResponseRecorder, map[string]interface{}) {
	t.Helper()
	r := httptest.NewRequest(method, fraudEndpoint+"?subject="+subject, strings.NewReader(body))
	if auth {
		r.Header.Set("Authorization", "Bearer "+washTestKey)
	}
	w := httptest.NewRecorder()
	(&Server{}).handleTelegraphFraud(w, r)
	var b map[string]interface{}
	if err := json.Unmarshal(w.Body.Bytes(), &b); err != nil {
		t.Fatal(err)
	}
	return w, b
}

func assertFraudSchema(t *testing.T, b map[string]interface{}) {
	t.Helper()
	for _, key := range []string{"subject", "verdict", "risk_score", "signals", "summary", "chain", "as_of", "rules_version", "method", "cached", "stale", "cost_units"} {
		if _, ok := b[key]; !ok {
			t.Fatalf("missing %s: %v", key, b)
		}
	}
	switch b["verdict"] {
	case "INCONCLUSIVE":
		if b["risk_score"] != nil {
			t.Fatal("unknown must have null score")
		}
	case "LOW", "ELEVATED", "HIGH", "LIKELY_FRAUD":
		s, ok := b["risk_score"].(float64)
		if !ok || s < 0 || s > 1 {
			t.Fatalf("invalid score: %v", b)
		}
	default:
		t.Fatalf("invalid v1 verdict: %v", b)
	}
	if !strings.HasSuffix(b["summary"].(string), fraudScope) {
		t.Fatal("missing scope")
	}
}

func TestFraudRules(t *testing.T) {
	for _, tc := range []struct {
		name, verdict string
		mutate        func(*preflightFacts)
		wash          map[string]interface{}
		counts        fraudFunderCounts
	}{
		{"hold", "LOW", func(*preflightFacts) {}, pfWashOrganic, fraudFunderCounts{}},
		{"wash", "ELEVATED", func(*preflightFacts) {}, pfWashLikely, fraudFunderCounts{}},
		{"one reject", "HIGH", func(f *preflightFacts) { f.Authority.MintAuthority = "a" }, pfWashOrganic, fraudFunderCounts{}},
		{"two controls", "LIKELY_FRAUD", func(f *preflightFacts) { f.Authority.MintAuthority = "a"; f.Authority.FreezeAuthority = "b" }, pfWashOrganic, fraudFunderCounts{}},
		{"tax not double counted", "HIGH", func(f *preflightFacts) { f.IsHoneypot = true; f.Tax.HiddenTaxPct = 50 }, pfWashOrganic, fraudFunderCounts{}},
		{"tax plus authority", "LIKELY_FRAUD", func(f *preflightFacts) { f.IsHoneypot = true; f.Tax.HiddenTaxPct = 50; f.Authority.MintAuthority = "a" }, pfWashOrganic, fraudFunderCounts{}},
		{"history boundary", "ELEVATED", func(f *preflightFacts) { f.DeployerHistory = scanner.DeployerHistory{Known: true, Risk: 55} }, pfWashOrganic, fraudFunderCounts{}},
		{"history below", "LOW", func(f *preflightFacts) { f.DeployerHistory = scanner.DeployerHistory{Known: true, Risk: 54} }, pfWashOrganic, fraudFunderCounts{}},
		{"unknown history ignored", "LOW", func(f *preflightFacts) { f.DeployerHistory = scanner.DeployerHistory{Risk: 99} }, pfWashOrganic, fraudFunderCounts{}},
		{"funder flags", "ELEVATED", func(*preflightFacts) {}, pfWashOrganic, fraudFunderCounts{Total: 3, Flagged: 1}},
		{"missing scan", "INCONCLUSIVE", func(f *preflightFacts) { f.Source = "none" }, pfWashLikely, fraudFunderCounts{Flagged: 10}},
		{"missing authority", "INCONCLUSIVE", func(f *preflightFacts) { f.Authority = nil }, pfWashOrganic, fraudFunderCounts{}},
		{"nil wash", "LOW", func(*preflightFacts) {}, nil, fraudFunderCounts{}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := cleanFacts()
			tc.mutate(&f)
			b := BuildFraudResponse(pfToken, f, tc.wash, tc.counts)
			assertFraudSchema(t, b)
			if b["verdict"] != tc.verdict {
				t.Fatalf("%v", b)
			}
			if s, ok := b["risk_score"].(float64); ok {
				switch tc.verdict {
				case "LOW":
					if s > fraudLowCeiling {
						t.Fatal(s)
					}
				case "ELEVATED":
					if s < fraudElevatedFloor || s > fraudElevatedCeiling {
						t.Fatal(s)
					}
				default:
					if s < fraudHighFloor {
						t.Fatal(s)
					}
				}
			}
			for _, r := range fraudSignals(b["signals"]) {
				if r.Category != catObserved && r.Category != catDerived && r.Category != catHypothesis {
					t.Fatal(r)
				}
			}
		})
	}
}

func TestFraudControls(t *testing.T) {
	for mint := range preflightAllowlist {
		f := cleanFacts()
		f.Authority.MintAuthority, f.Authority.FreezeAuthority = "issuer", "issuer"
		b := BuildFraudResponse(mint, f, pfWashInconclusive, fraudFunderCounts{})
		if b["verdict"] != "LOW" {
			t.Fatal(b)
		}
	}
}

func TestFraudKnownLSTPolicy(t *testing.T) {
	for mint := range fraudKnownLSTs {
		for _, tc := range []struct {
			name   string
			mutate func(*preflightFacts)
			wash   map[string]interface{}
			want   string
		}{
			{"expected authorities", func(*preflightFacts) {}, pfWashOrganic, "LOW"},
			{"wash unavailable", func(*preflightFacts) {}, pfWashInconclusive, "LOW"},
			{"wash flagged", func(*preflightFacts) {}, pfWashLikely, "INCONCLUSIVE"},
			{"holder concentration", func(f *preflightFacts) { f.Holders.Top1HolderPct = 30 }, pfWashOrganic, "INCONCLUSIVE"},
			{"independent sell tax", func(f *preflightFacts) { f.Tax.HiddenTaxPct = 50 }, pfWashOrganic, "INCONCLUSIVE"},
			{"scan unavailable", func(f *preflightFacts) { f.Source = "none" }, pfWashOrganic, "INCONCLUSIVE"},
			{"authorities unassessed", func(f *preflightFacts) { f.Authority = nil }, pfWashOrganic, "INCONCLUSIVE"},
		} {
			t.Run(mint+"/"+tc.name, func(t *testing.T) {
				f := cleanFacts()
				f.Authority.MintAuthority, f.Authority.FreezeAuthority = "issuer", "issuer"
				tc.mutate(&f)
				b := BuildFraudResponse(mint, f, tc.wash, fraudFunderCounts{})
				assertFraudSchema(t, b)
				if b["verdict"] != tc.want {
					t.Fatal(b)
				}
				for _, r := range fraudSignals(b["signals"]) {
					if (r.Name == "mint_authority_active" || r.Name == "freeze_authority_active") && r.Effect != effectNone {
						t.Fatalf("expected authority flagged: %+v", r)
					}
				}
				if tc.name == "independent sell tax" && !hasReason(fraudSignals(b["signals"]), "sell_simulation_hidden_tax") {
					t.Fatal("abstention hid contrary evidence")
				}
			})
		}
		f := cleanFacts()
		b := BuildFraudResponse(mint, f, pfWashOrganic, fraudFunderCounts{Total: 2, Flagged: 1})
		if b["verdict"] != "INCONCLUSIVE" || !hasReason(fraudSignals(b["signals"]), "funder_prior_rugs") {
			t.Fatal(b)
		}
		// A historical flagged answer must not be reintroduced by fallback.
		b["verdict"], b["risk_score"] = "HIGH", 0.7
		if validFraudPrior(b, mint, time.Now().Add(-time.Minute)) {
			t.Fatal("flagged LST cache accepted")
		}
	}
	// The exception is not inherited by unrelated mints or shared preflight.
	f := cleanFacts()
	f.Authority.MintAuthority, f.Authority.FreezeAuthority = "issuer", "issuer"
	if b := BuildFraudResponse(pfToken, f, pfWashOrganic, fraudFunderCounts{}); b["verdict"] != "LIKELY_FRAUD" {
		t.Fatal(b)
	}
	for mint := range fraudKnownLSTs {
		if v, _ := EvaluatePreflight(mint, f, pfWashOrganic); v != "REJECT" {
			t.Fatal("shared preflight policy changed")
		}
	}
}

func TestFraudLSTCachedFlagCannotBypassPolicy(t *testing.T) {
	installFraudStubs(t)
	for mint := range fraudKnownLSTs {
		prior := BuildFraudResponse(mint, cleanFacts(), pfWashOrganic, fraudFunderCounts{})
		prior["verdict"], prior["risk_score"] = "HIGH", 0.7
		at := time.Now().Add(-time.Minute)
		fraudGlobal.results[mint] = washResultEntry{body: prior, computedAt: at}
		fraudLoad = func(context.Context, config.Config, string) (map[string]interface{}, time.Time, error) {
			return prior, at, nil
		}
		b, _ := (&Server{}).fraudAnswer(context.Background(), mint)
		if b["verdict"] != "LOW" || b["cached"] == true {
			t.Fatal("flagged cached LST escaped:", b)
		}
	}
}

func TestFraudHTTP(t *testing.T) {
	cases := []struct {
		name, method, subject, body string
		auth                        bool
		status                      int
	}{
		{"unauthorized", "GET", pfToken, "", false, 401},
		{"get", "GET", pfToken, "", true, 200},
		{"post", "POST", "", `{"subject":"` + pfToken + `"}`, true, 200},
		{"evm", "GET", "0xdeadbeef", "", true, 400},
		{"ip", "GET", "127.0.0.1", "", true, 400},
		{"url", "GET", "https://example.com", "", true, 400},
		{"empty", "GET", "", "", true, 400},
		{"malformed", "POST", "", `{"subject":`, true, 400},
		{"trailing", "POST", "", `{"subject":"` + pfToken + `"} {}`, true, 400},
		{"oversized", "POST", "", `{"subject":"` + strings.Repeat("a", 9000) + `"}`, true, 400},
		{"method", "DELETE", pfToken, "", true, 405},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			installFraudStubs(t)
			w, b := doFraud(t, tc.method, tc.subject, tc.body, tc.auth)
			if w.Code != tc.status {
				t.Fatalf("%d %v", w.Code, b)
			}
			if tc.status == 200 {
				assertFraudSchema(t, b)
			}
		})
	}
}

func TestFraudForbiddenAndRateLimit(t *testing.T) {
	installFraudStubs(t)
	washLookupKey = func(config.Config, string) (*washDevKey, error) {
		return &washDevKey{ID: "bad", Status: "active", Scopes: []string{"other"}}, nil
	}
	w, _ := doFraud(t, "GET", pfToken, "", true)
	if w.Code != 403 {
		t.Fatal(w.Code)
	}
	washGlobal = &washState{}
	washLookupKey = func(config.Config, string) (*washDevKey, error) {
		return &washDevKey{ID: "good", Status: "active", Scopes: []string{washScope}}, nil
	}
	for i := 0; i < 3; i++ {
		w, _ = doFraud(t, "GET", pfToken, "", true)
	}
	if w.Code != 429 || w.Header().Get("Retry-After") == "" {
		t.Fatal(w.Code)
	}
}

func TestFraudRejectsWalletAndUnknownRPC(t *testing.T) {
	for _, fail := range []bool{false, true} {
		t.Run(fmt.Sprint(fail), func(t *testing.T) {
			installFraudStubs(t)
			fraudMint = func(context.Context, config.Config, string) (bool, error) {
				if fail {
					return false, errors.New("unavailable")
				}
				return false, nil
			}
			w, b := doFraud(t, "GET", pfToken, "", true)
			if fail {
				if w.Code != 200 || b["verdict"] != "INCONCLUSIVE" {
					t.Fatal(b)
				}
			} else if w.Code != 400 {
				t.Fatal(w.Code)
			}
		})
	}
}

func TestFraudCacheAndSingleFlight(t *testing.T) {
	installFraudStubs(t)
	var calls atomic.Int32
	fraudFacts = func(*Server, context.Context, string) preflightFacts {
		calls.Add(1)
		time.Sleep(10 * time.Millisecond)
		return cleanFacts()
	}
	var wg sync.WaitGroup
	for i := 0; i < 15; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			b, _ := (&Server{}).fraudAnswer(context.Background(), pfToken)
			if b["verdict"] != "LOW" {
				t.Error(b)
			}
		}()
	}
	wg.Wait()
	if calls.Load() != 1 {
		t.Fatal(calls.Load())
	}
	b, _ := (&Server{}).fraudAnswer(context.Background(), pfToken)
	if b["cached"] != true || b["cost_units"] != 0 {
		t.Fatal(b)
	}
}

func TestFraudBudgetAndStale(t *testing.T) {
	for _, from := range []string{"none", "memory", "persisted"} {
		t.Run(from, func(t *testing.T) {
			installFraudStubs(t)
			at := time.Now().Add(-time.Hour)
			prior := BuildFraudResponse(pfToken, cleanFacts(), pfWashOrganic, fraudFunderCounts{})
			prior["as_of"] = at.UTC().Format(time.RFC3339)
			switch from {
			case "memory":
				fraudGlobal.results[pfToken] = washResultEntry{prior, at}
			case "persisted":
				fraudLoad = func(context.Context, config.Config, string) (map[string]interface{}, time.Time, error) {
					return prior, at, nil
				}
			}
			fraudBudget = func(config.Config, int) bool { return false }
			b, _ := (&Server{}).fraudAnswer(context.Background(), pfToken)
			assertFraudSchema(t, b)
			if from == "none" {
				if b["verdict"] != "INCONCLUSIVE" {
					t.Fatal(b)
				}
			} else {
				if b["stale"] != true || b["as_of"] != prior["as_of"] || len(fraudSignals(b["signals"])) <= len(fraudSignals(prior["signals"])) {
					t.Fatal(b)
				}
				if prior["stale"] == true {
					t.Fatal("cache mutated")
				}
			}
		})
	}
}

func TestFraudFreshPersistenceAndDailyCap(t *testing.T) {
	installFraudStubs(t)
	t.Setenv("TELEGRAPH_FRAUD_MAX_FETCHES_PER_DAY", "0")
	prior := BuildFraudResponse(pfToken, cleanFacts(), pfWashOrganic, fraudFunderCounts{})
	fraudLoad = func(context.Context, config.Config, string) (map[string]interface{}, time.Time, error) {
		return prior, time.Now().Add(-time.Minute), nil
	}
	b, _ := (&Server{}).fraudAnswer(context.Background(), pfToken)
	if b["cached"] != true || b["verdict"] != "LOW" {
		t.Fatal(b)
	}
	fraudLoad = func(context.Context, config.Config, string) (map[string]interface{}, time.Time, error) {
		return nil, time.Time{}, nil
	}
	b, _ = (&Server{}).fraudAnswer(context.Background(), pfUSDC)
	if b["verdict"] != "INCONCLUSIVE" {
		t.Fatal(b)
	}
}

func TestFraudDeadline(t *testing.T) {
	installFraudStubs(t)
	done := make(chan struct{})
	fraudFacts = func(_ *Server, ctx context.Context, _ string) preflightFacts {
		<-ctx.Done()
		close(done)
		return preflightFacts{Source: "none"}
	}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Millisecond)
	defer cancel()
	start := time.Now()
	b, _ := (&Server{}).fraudAnswer(ctx, pfToken)
	if time.Since(start) > time.Second || b["verdict"] != "INCONCLUSIVE" {
		t.Fatal(b)
	}
	<-done
	// Join the worker before restoring global test seams.
	for {
		fraudGlobal.mu.Lock()
		ch, busy := fraudGlobal.inflight[pfToken]
		fraudGlobal.mu.Unlock()
		if !busy {
			break
		}
		<-ch
	}
}

func TestFraudMintAccountType(t *testing.T) {
	for _, tc := range []struct {
		name, body string
		want       bool
		err        bool
	}{
		{"spl", `{"result":{"value":{"owner":"TokenkegQfeZyiNwAJbNbGKPFXCWuBvf9Ss623VQ5DA","data":{"parsed":{"type":"mint"}}}}}`, true, false},
		{"2022", `{"result":{"value":{"owner":"TokenzQdBNbLqP5VEhdkAS6EPFLC1PHnBqCXEpPxuEb","data":{"parsed":{"type":"mint"}}}}}`, true, false},
		{"wallet", `{"result":{"value":{"owner":"11111111111111111111111111111111","data":{}}}}`, false, false},
		{"token account", `{"result":{"value":{"owner":"TokenkegQfeZyiNwAJbNbGKPFXCWuBvf9Ss623VQ5DA","data":{"parsed":{"type":"account"}}}}}`, false, false},
		{"missing", `{"result":{"value":null}}`, false, false},
		{"rpc error", `{"error":{"code":-1}}`, false, true},
		{"bad JSON", `no`, false, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { fmt.Fprint(w, tc.body) }))
			defer srv.Close()
			ok, err := validateFraudMint(context.Background(), config.Config{AlchemyRPCURL: srv.URL}, pfToken)
			if ok != tc.want || (err != nil) != tc.err {
				t.Fatalf("%v %v", ok, err)
			}
		})
	}
}

func TestFraudDeployerFreshAndStored(t *testing.T) {
	for _, history := range []interface{}{scanner.DeployerHistory{Known: true, Risk: 60, WeakScans: 2}, map[string]interface{}{"known": true, "risk": 60, "weak_scans": 2}} {
		f := cleanFacts()
		readDeployerIntel(&f, map[string]interface{}{"address": pfToken, "history": history})
		if !f.DeployerHistory.Known || f.DeployerHistory.Risk != 60 || f.DeployerHistory.WeakScans != 2 {
			t.Fatal(f)
		}
	}
}

func TestFraudScanBudgetIsSeparate(t *testing.T) {
	installPreflightStubs(t, &washStubs{})
	washBudgetAllowed = func(config.Config, int) (bool, string) {
		t.Error("fraud scan consulted wash budget")
		return false, ""
	}
	allowedCalls, recorded := 0, 0
	f := (&Server{config: config.Config{HeliusFullScanEstimatedCost: 12}}).preflightScanFactsFor(
		context.Background(), pfToken,
		func(_ config.Config, units int) (bool, string) {
			allowedCalls++
			if units != 12 {
				t.Errorf("units=%d", units)
			}
			return true, ""
		},
		func(_ config.Config, method string, units int, _ map[string]interface{}) {
			if method != "scan" || units != 12 {
				t.Errorf("method=%s units=%d", method, units)
			}
			recorded++
		})
	if f.Source != "fresh_scan" || allowedCalls != 1 || recorded != 1 {
		t.Fatalf("source=%s allowed=%d recorded=%d", f.Source, allowedCalls, recorded)
	}
}

func TestFraudReservationsAreAtomicAndResetUTC(t *testing.T) {
	installFraudStubs(t)
	t.Setenv("PROVIDER_HELIUS_TELEGRAPH_FRAUD_DAILY_LIMIT_UNITS", "3000")
	var admitted atomic.Int32
	var wg sync.WaitGroup
	for i := 0; i < 20; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if ok, _ := fraudReserveUnits(config.Config{}, 1000); ok {
				admitted.Add(1)
			}
		}()
	}
	wg.Wait()
	if admitted.Load() != 3 {
		t.Fatal(admitted.Load())
	}
	tomorrow := time.Now().UTC().Add(24 * time.Hour)
	washNow = func() time.Time { return tomorrow }
	if ok, _ := fraudReserveUnits(config.Config{}, 1000); !ok {
		t.Fatal("UTC day did not reset")
	}
}

func TestFraudScoreSaturatesAndRejectsInvalidPrior(t *testing.T) {
	f := cleanFacts()
	f.Authority.MintAuthority, f.Authority.FreezeAuthority = "a", "b"
	f.Tax = &scanner.TaxResult{
		HasTransferFee: true, TransferFeeBps: 1000, IsNonTransferable: true,
		IsPausable: true, IsPaused: true, HasPermanentDelegate: true,
		DefaultAccountFrozen: true, SimulationWorked: true, HiddenTaxPct: 50,
	}
	b := BuildFraudResponse(pfToken, f, pfWashLikely, fraudFunderCounts{Flagged: 5})
	if b["risk_score"] != float64(1) || b["verdict"] != "LIKELY_FRAUD" {
		t.Fatal(b)
	}
	at := time.Now().Add(-time.Minute)
	if !validFraudPrior(b, pfToken, at) {
		t.Fatal("valid answer rejected")
	}
	if validFraudPrior(b, pfUSDC, at) || validFraudPrior(b, pfToken, time.Now().Add(time.Hour)) {
		t.Fatal("foreign or future answer accepted")
	}
	b["risk_score"] = 1.01
	if validFraudPrior(b, pfToken, at) {
		t.Fatal("invalid score accepted")
	}
}

// Synthetic rule fixtures are NOT empirical mainnet labels or eval-pool rows.
func TestFraudFixtures(t *testing.T) {
	data, err := os.ReadFile("testdata/fraud_cases.json")
	if err != nil {
		t.Fatal(err)
	}
	var fixture struct {
		Kind  string `json:"source_kind"`
		Cases []struct {
			Mint string `json:"mint"`
			Rule string `json:"rule"`
			Want string `json:"expected"`
		} `json:"cases"`
	}
	if json.Unmarshal(data, &fixture) != nil || fixture.Kind != "synthetic_unit_fixture" || len(fixture.Cases) < 20 {
		t.Fatal("invalid fixtures")
	}
	for _, c := range fixture.Cases {
		t.Run(c.Rule+"/"+c.Mint, func(t *testing.T) {
			if _, err := ValidateWashSubject(c.Mint); err != nil {
				t.Fatal(err)
			}
			f := cleanFacts()
			switch c.Rule {
			case "clean":
			case "mint":
				f.Authority.MintAuthority = "synthetic"
			case "freeze":
				f.Authority.FreezeAuthority = "synthetic"
			case "both":
				f.Authority.MintAuthority = "synthetic"
				f.Authority.FreezeAuthority = "synthetic"
			case "tax":
				f.Tax.HiddenTaxPct = 50
				f.IsHoneypot = true
			case "fee":
				f.Tax.HasTransferFee = true
				f.Tax.TransferFeeBps = 1000
			case "lp":
				f.LP = &scanner.LPLockResult{Method: "unlocked", UnlockedPercent: 99, Details: []scanner.LPHolder{{Type: "unlocked", Percent: 90}}}
			case "nontransferable":
				f.Tax.IsNonTransferable = true
			case "paused":
				f.Tax.IsPausable = true
				f.Tax.IsPaused = true
			case "review":
				f.LiquidityUSD = 100
			default:
				t.Fatalf("unknown fixture rule %s", c.Rule)
			}
			b := BuildFraudResponse(c.Mint, f, pfWashOrganic, fraudFunderCounts{})
			if b["verdict"] != c.Want {
				t.Fatalf("want %s got %v", c.Want, b)
			}
		})
	}
}

// A throttled first provider must fail over to the next pool provider instead
// of returning INCONCLUSIVE; Helius is not on the validation path at all.
func TestFraudMintFailsOverAcrossPool(t *testing.T) {
	var heliusHits, throttledHits, goodHits int32
	helius := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		atomic.AddInt32(&heliusHits, 1)
		w.WriteHeader(http.StatusTooManyRequests)
	}))
	defer helius.Close()
	throttled := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		atomic.AddInt32(&throttledHits, 1)
		w.WriteHeader(http.StatusTooManyRequests)
	}))
	defer throttled.Close()
	good := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		atomic.AddInt32(&goodHits, 1)
		fmt.Fprint(w, `{"jsonrpc":"2.0","id":1,"result":{"value":{"owner":"TokenkegQfeZyiNwAJbNbGKPFXCWuBvf9Ss623VQ5DA","data":{"parsed":{"type":"mint"}}}}}`)
	}))
	defer good.Close()
	cfg := config.Config{HeliusRPCURL: helius.URL, AlchemyRPCURL: throttled.URL, ChainstackRPCURL: good.URL}
	// The pool round-robins its start provider, so two calls guarantee one
	// starts on the throttled provider and must fail over.
	for i := 0; i < 2; i++ {
		ok, err := validateFraudMint(context.Background(), cfg, pfToken)
		if !ok || err != nil {
			t.Fatalf("call %d: want mint via fallback, got %v %v", i, ok, err)
		}
	}
	if atomic.LoadInt32(&goodHits) == 0 || atomic.LoadInt32(&throttledHits) == 0 {
		t.Fatalf("expected failover: throttled=%d good=%d", throttledHits, goodHits)
	}
	if atomic.LoadInt32(&heliusHits) != 0 {
		t.Fatalf("helius should not be used for mint validation, hits=%d", heliusHits)
	}
}

func TestTelegraphFraudUsageLogsActualUnitsThenZeroWhenCached(t *testing.T) {
	installFraudStubs(t)
	fraudFacts = func(*Server, context.Context, string) preflightFacts {
		f := cleanFacts()
		f.ScanCostUnits = 12
		return f
	}
	fraudWash = func(*Server, context.Context, string) map[string]interface{} {
		return map[string]interface{}{"verdict": "organic", "wash_volume_pct": 3.1, "cost": map[string]interface{}{"budget_units": 50}}
	}
	logged := make(chan int, 4)
	fraudLogUsage = func(_ config.Config, _ *washDevKey, _ *http.Request, _ int, _ time.Duration, _ string, units int) {
		logged <- units
	}
	rec, body := doFraud(t, http.MethodGet, pfToken, "", true)
	if rec.Code != http.StatusOK {
		t.Fatalf("status %d: %s", rec.Code, rec.Body.String())
	}
	want, ok := asCostUnits(body["cost_units"])
	if !ok || want != 63 {
		t.Fatalf("fresh cost_units=%v want 12+50+1", body["cost_units"])
	}
	if u := waitLoggedUnits(t, logged); u != want {
		t.Fatalf("fresh usage %d, want %d", u, want)
	}
	rec, body = doFraud(t, http.MethodGet, pfToken, "", true)
	if rec.Code != http.StatusOK || body["cached"] != true {
		t.Fatalf("expected cached: %s", rec.Body.String())
	}
	if u := waitLoggedUnits(t, logged); u != 0 {
		t.Fatalf("cached usage %d, want 0", u)
	}
}

func TestTelegraphFraudUsageLogsZeroBeforeProviderCall(t *testing.T) {
	installFraudStubs(t)
	logged := make(chan int, 2)
	fraudLogUsage = func(_ config.Config, _ *washDevKey, _ *http.Request, status int, _ time.Duration, code string, units int) {
		if status != 400 || code != "unsupported_subject" {
			t.Errorf("status=%d code=%s", status, code)
		}
		logged <- units
	}
	rec, _ := doFraud(t, http.MethodGet, "0xabc", "", true)
	if rec.Code != 400 {
		t.Fatalf("status %d", rec.Code)
	}
	if u := waitLoggedUnits(t, logged); u != 0 {
		t.Fatalf("error usage %d, want 0", u)
	}
}

func TestFraudAfterWashUsesTheControlScanWashAlreadyRan(t *testing.T) {
	// Reproduces the live #56 pattern: wash then fraud on the same mint, with
	// the async token_scans persist not yet visible. After wash, ScanWithDedup
	// reports ErrScanTooFresh for 15 minutes, so fraud must reuse the control
	// facts from the scan wash already ran, not return INCONCLUSIVE.
	st := &washStubs{swaps: washCleanSwaps()}
	installWashStubs(t, st)
	oldFacts, oldWash, oldMint, oldFunders := fraudFacts, fraudWash, fraudMint, fraudFunders
	oldLoad, oldSave, oldBudget, oldState := fraudLoad, fraudSave, fraudBudget, fraudGlobal
	oldLatest := preflightLatestFacts
	fraudGlobal = &fraudState{results: map[string]washResultEntry{}, inflight: map[string]chan struct{}{}}
	fraudFacts = func(s *Server, ctx context.Context, mint string) preflightFacts {
		return s.preflightScanFactsFor(ctx, mint, fraudReserveUnits, fraudRecordUsage)
	}
	fraudWash = func(*Server, context.Context, string) map[string]interface{} { return pfWashOrganic }
	fraudMint = func(context.Context, config.Config, string) (bool, error) { return true, nil }
	fraudFunders = func(context.Context, config.Config, string) (fraudFunderCounts, error) {
		return fraudFunderCounts{}, nil
	}
	fraudLoad = func(context.Context, config.Config, string) (map[string]interface{}, time.Time, error) {
		return nil, time.Time{}, nil
	}
	fraudSave = func(config.Config, string, map[string]interface{}, time.Time) {}
	fraudBudget = func(config.Config, int) bool { return true }
	preflightLatestFacts = func(config.Config, string) (*preflightFacts, error) { return nil, nil }
	preflightCache.Lock()
	preflightCache.facts = map[string]preflightFacts{}
	preflightCache.Unlock()
	t.Cleanup(func() {
		fraudFacts, fraudWash, fraudMint, fraudFunders = oldFacts, oldWash, oldMint, oldFunders
		fraudLoad, fraudSave, fraudBudget, fraudGlobal = oldLoad, oldSave, oldBudget, oldState
		preflightLatestFacts = oldLatest
		preflightCache.Lock()
		preflightCache.facts = map[string]preflightFacts{}
		preflightCache.Unlock()
	})

	full := &scanner.TokenResult{
		Address:         pfToken,
		PoolAddress:     "PoolFresh",
		LiquidityUSD:    250000,
		AuthorityStatus: &scanner.AuthorityResult{IsMintRenounced: true, IsFreezeRenounced: true},
		TaxAnalysis:     &scanner.TaxResult{SimulationWorked: true, HiddenTaxPct: 0.4},
		LPLockStatus:    &scanner.LPLockResult{Method: "burned", BurnedPercent: 100},
		HolderAnalysis:  &scanner.HolderAnalysis{ScoredHolderRecords: 20, Top1HolderPct: 4, Top10HolderPct: 22},
	}
	var scans int32
	washRunScan = func(cfg config.Config, mint string) (*scanner.TokenResult, error) {
		if atomic.AddInt32(&scans, 1) > 1 {
			return nil, scanner.ErrScanTooFresh
		}
		return full, nil
	}

	srv := &Server{config: config.Config{HeliusFullScanEstimatedCost: 12}}
	rec, _ := doWash(t, srv, http.MethodGet, pfToken, true)
	if rec.Code != http.StatusOK {
		t.Fatalf("wash status %d: %s", rec.Code, rec.Body.String())
	}
	if scans != 1 {
		t.Fatalf("wash should have run one scan, got %d", scans)
	}

	rec, body := doFraud(t, http.MethodGet, pfToken, "", true)
	if rec.Code != http.StatusOK {
		t.Fatalf("fraud status %d: %s", rec.Code, rec.Body.String())
	}
	if body["verdict"] == "INCONCLUSIVE" {
		t.Fatalf("wash-then-fraud returned INCONCLUSIVE (%v) after a usable control scan; scans=%d", body["inconclusive_reason"], scans)
	}
	if scans != 1 {
		t.Fatalf("fraud should reuse wash's scan, not start another (scans=%d)", scans)
	}
}
