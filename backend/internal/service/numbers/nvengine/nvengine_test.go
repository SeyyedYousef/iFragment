package nvengine

import (
	"context"
	"fmt"
	"math/rand"
	"sync"
	"testing"

	"ifragment-backend/internal/service/numbers/features"
)

func TestValuationEngine_CuriosityGate_NoLeak(t *testing.T) {
	engine := NewValuationEngine(nil, nil, nil)
	ctx := context.Background()

	rawNum := "+888 8888 8888"
	gate, err := engine.GenerateCuriosityGate(ctx, rawNum)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	if gate.SignalsAnalyzed <= 0 {
		t.Errorf("expected positive signals analyzed, got %d", gate.SignalsAnalyzed)
	}
	if gate.DataSourcesCount <= 0 {
		t.Errorf("expected positive data sources count, got %d", gate.DataSourcesCount)
	}
}

func TestValuationEngine_ValuationInvariants(t *testing.T) {
	engine := NewValuationEngine(nil, nil, nil)
	ctx := context.Background()
	r := rand.New(rand.NewSource(99))

	testNumbers := []string{
		"+888 8888 8888", // Diamond
		"+888 8888 0000", // Platinum Plus
		"+888 8080 8080", // Platinum Binary
		"+888 1234 1234", // Gold Quad
		"+888 1234 5678", // Silver Ladder
		"+888 1234 4321", // Silver Palindrome
		"+888 0000 0001", // Quad Zero
	}

	// Add 50 randomized numbers
	for i := 0; i < 50; i++ {
		testNumbers = append(testNumbers, fmt.Sprintf("+888%08d", r.Intn(100000000)))
	}

	for _, num := range testNumbers {
		val, err := engine.Valuate(ctx, num)
		if err != nil {
			t.Fatalf("valuation failed for %s: %v", num, err)
		}

		low, _ := val.LowTON.Float64()
		exp, _ := val.ExpectedTON.Float64()
		high, _ := val.HighTON.Float64()

		// Invariant 1: Low <= Expected <= High
		if low > exp || exp > high {
			t.Errorf("invariant violated: Low (%.2f) <= Expected (%.2f) <= High (%.2f) failed for %s", low, exp, high, num)
		}

		// Invariant 2: Confidence score in [0, 100]
		if val.ConfidenceScore < 0 || val.ConfidenceScore > 100 {
			t.Errorf("invalid confidence score: %d for %s", val.ConfidenceScore, num)
		}

		// Invariant 3: Net payout must be less than Expected TON (due to 5% fee)
		if val.Economics.NetPayoutTON > exp {
			t.Errorf("net payout %.2f cannot exceed expected TON %.2f for %s", val.Economics.NetPayoutTON, exp, num)
		}

		// Invariant 4: Rarity DNA must contain at least 5 bars
		if len(val.RarityDNA) < 5 {
			t.Errorf("insufficient rarity DNA bars: %d for %s", len(val.RarityDNA), num)
		}

		// Invariant 5: Cultural radar must have all 3 regions
		if len(val.CulturalRadar) != 3 {
			t.Errorf("cultural radar must contain 3 regions, got %d for %s", len(val.CulturalRadar), num)
		}

		// Invariant 6: Financial Rental Metrics must be populated
		if val.RentalMetrics.MonthlyRentalGrossTON <= 0 {
			t.Errorf("expected positive monthly rental TON for %s", num)
		}

		// Invariant 7: DeFi Collateral LTV must be between 50% and 65%
		if val.CollateralMetrics.MaxSafeLTVPercent < 50.0 || val.CollateralMetrics.MaxSafeLTVPercent > 65.0 {
			t.Errorf("invalid collateral LTV %.1f for %s", val.CollateralMetrics.MaxSafeLTVPercent, num)
		}
	}
}

func TestValuationEngine_Genesis7TierHierarchy(t *testing.T) {
	engine := NewValuationEngine(nil, nil, nil)
	ctx := context.Background()

	// 1. Tier 0: Godhead (+888 8888)
	val8888, err := engine.Valuate(ctx, "+888 8888")
	if err != nil {
		t.Fatalf("failed: %v", err)
	}
	exp8888, _ := val8888.ExpectedTON.Float64()
	if exp8888 < 400000.0 {
		t.Errorf("expected +888 8888 >= 400,000 TON, got %.2f", exp8888)
	}
	if val8888.GlobalRank != 1 {
		t.Errorf("expected +888 8888 GlobalRank == 1, got %d", val8888.GlobalRank)
	}
	if val8888.Features.Genesis.TierKey != "GENESIS_GODHEAD_8888" {
		t.Errorf("expected GENESIS_GODHEAD_8888, got %s", val8888.Features.Genesis.TierKey)
	}

	// 2. Tier 1: Anchor King (+888 8000)
	val8000, _ := engine.Valuate(ctx, "+888 8000")
	exp8000, _ := val8000.ExpectedTON.Float64()
	if exp8000 < 100000.0 {
		t.Errorf("expected +888 8000 >= 100,000 TON, got %.2f", exp8000)
	}
	if exp8000 >= exp8888 {
		t.Errorf("expected +888 8888 > +888 8000")
	}

	// 3. Tier 2: Symmetric Pair (+888 8118)
	val8118, _ := engine.Valuate(ctx, "+888 8118")
	exp8118, _ := val8118.ExpectedTON.Float64()
	if exp8118 < 60000.0 {
		t.Errorf("expected +888 8118 >= 60,000 TON, got %.2f", exp8118)
	}
	if exp8118 >= exp8000 {
		t.Errorf("expected +888 8000 > +888 8118")
	}

	// 4. Tier 3: Ladder Sequence (+888 8123)
	val8123, _ := engine.Valuate(ctx, "+888 8123")
	exp8123, _ := val8123.ExpectedTON.Float64()
	if exp8123 < 50000.0 {
		t.Errorf("expected +888 8123 >= 50,000 TON, got %.2f", exp8123)
	}

	// 5. Tier 5: Single Offset (+888 8001)
	val8001, _ := engine.Valuate(ctx, "+888 8001")
	exp8001, _ := val8001.ExpectedTON.Float64()
	if exp8001 < 44000.0 {
		t.Errorf("expected +888 8001 >= 44,000 TON, got %.2f", exp8001)
	}
}

func TestValuationEngine_Standard8DigitRealism(t *testing.T) {
	engine := NewValuationEngine(nil, nil, nil)
	ctx := context.Background()

	// 1. +888 0000 0000 (Pristine Octa Zero Monodigit)
	val0000, err := engine.Valuate(ctx, "+888 0000 0000")
	if err != nil {
		t.Fatalf("failed: %v", err)
	}
	exp0000, _ := val0000.ExpectedTON.Float64()
	if exp0000 < 150000.0 || exp0000 > 350000.0 {
		t.Errorf("expected +888 0000 0000 in [150,000, 350,000] TON, got %.2f", exp0000)
	}

	// 2. +888 8888 8888 (11 eights, King of 8-digits)
	val8888, _ := engine.Valuate(ctx, "+888 8888 8888")
	exp8888, _ := val8888.ExpectedTON.Float64()
	if exp8888 < 300000.0 || exp8888 > 500000.0 {
		t.Errorf("expected +888 8888 8888 in [300,000, 500,000] TON, got %.2f", exp8888)
	}

	// 3. +888 1234 5678 (Ascending Ladder)
	valLadder, _ := engine.Valuate(ctx, "+888 1234 5678")
	expLadder, _ := valLadder.ExpectedTON.Float64()
	if expLadder < 15000.0 || expLadder > 55000.0 {
		t.Errorf("expected +888 1234 5678 in [15,000, 55,000] TON, got %.2f", expLadder)
	}

	// 4. +888 0139 7412 (Standard Baseline Random Number)
	valBase, _ := engine.Valuate(ctx, "+888 0139 7412")
	expBase, _ := valBase.ExpectedTON.Float64()
	if expBase < 2400.0 || expBase > 4000.0 {
		t.Errorf("expected random baseline +888 0139 7412 in [2,400, 4,000] TON, got %.2f", expBase)
	}
}

func TestValuationEngine_VIPTaxonomyAndDialPad(t *testing.T) {
	engine := NewValuationEngine(nil, nil, nil)
	ctx := context.Background()

	// 1. Diamond Monodigit
	valDiamond, _ := engine.Valuate(ctx, "+888 8888 8888")
	if valDiamond.Features.VIP.Tier != features.TierDiamond {
		t.Errorf("expected TierDiamond for 88888888, got %s", valDiamond.Features.VIP.Tier)
	}
	if valDiamond.Features.DialPad.FingerTravelDistance != 0.0 {
		t.Errorf("expected FingerTravelDistance 0.0 for 88888888, got %.2f", valDiamond.Features.DialPad.FingerTravelDistance)
	}

	// 2. Platinum Plus Block
	valPlatPlus, _ := engine.Valuate(ctx, "+888 8888 0000")
	if valPlatPlus.Features.VIP.Tier != features.TierPlatinumPlus {
		t.Errorf("expected TierPlatinumPlus for 88880000, got %s", valPlatPlus.Features.VIP.Tier)
	}

	// 3. Platinum Binary Alternating
	valPlat, _ := engine.Valuate(ctx, "+888 8080 8080")
	if valPlat.Features.VIP.Tier != features.TierPlatinum {
		t.Errorf("expected TierPlatinum for 80808080, got %s", valPlat.Features.VIP.Tier)
	}
	if !valPlat.Features.BinaryVanity {
		t.Errorf("expected BinaryVanity to be true for 80808080")
	}

	// 4. Grand Ascending Ladder
	valLadder, _ := engine.Valuate(ctx, "+888 1234 5678")
	if valLadder.Features.VIP.Tier != features.TierSilver {
		t.Errorf("expected TierSilver for ladder, got %s", valLadder.Features.VIP.Tier)
	}
	if !valLadder.Features.DialPad.IsRowPattern {
		t.Errorf("expected IsRowPattern to be true for 12345678")
	}
}

func TestValuationEngine_FinancialMetricsCalculation(t *testing.T) {
	engine := NewValuationEngine(nil, nil, nil)
	ctx := context.Background()

	val, err := engine.Valuate(ctx, "+888 8888 0000")
	if err != nil {
		t.Fatalf("valuation failed: %v", err)
	}

	exp, _ := val.ExpectedTON.Float64()

	// Rental Yield tests
	if val.RentalMetrics.MonthlyRentalGrossTON <= 0 {
		t.Errorf("expected positive monthly rental TON")
	}
	if val.RentalMetrics.MonthlyRentalGrossUSD < 0 {
		t.Errorf("unexpected negative monthly rental USD")
	}
	if val.RentalMetrics.YieldPaybackYears <= 0 || val.RentalMetrics.YieldPaybackYears > 30 {
		t.Errorf("unexpected payback years: %.1f", val.RentalMetrics.YieldPaybackYears)
	}

	// DeFi Collateral tests
	if val.CollateralMetrics.MaxLoanAmountTON <= 0 || val.CollateralMetrics.MaxLoanAmountTON > exp {
		t.Errorf("invalid max loan amount TON: %.2f (expected: %.2f)", val.CollateralMetrics.MaxLoanAmountTON, exp)
	}
	if val.CollateralMetrics.LiquidationThresholdTON <= val.CollateralMetrics.MaxLoanAmountTON {
		t.Errorf("liquidation threshold must exceed max loan amount")
	}

	// Liquidity Survival tests
	if val.SurvivalMetrics.Probability30DaysPercent <= 0 || val.SurvivalMetrics.Probability30DaysPercent > 100 {
		t.Errorf("invalid 30d probability: %.1f", val.SurvivalMetrics.Probability30DaysPercent)
	}
	if val.SurvivalMetrics.EstimatedDaysToLiquidate <= 0 {
		t.Errorf("invalid estimated days to liquidate: %d", val.SurvivalMetrics.EstimatedDaysToLiquidate)
	}
}

func TestValuationEngine_ConcurrentRaceSafety(t *testing.T) {
	engine := NewValuationEngine(nil, nil, nil)
	ctx := context.Background()

	var wg sync.WaitGroup
	for i := 0; i < 20; i++ {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			num := fmt.Sprintf("+888%08d", 80000000+idx)
			_, _ = engine.Valuate(ctx, num)
			_ = engine.getCachedHistograms(ctx)
		}(i)
	}
	wg.Wait()
}

func TestValuationEngine_RealizedSalePriceAnchoring(t *testing.T) {
	engine := NewValuationEngine(nil, nil, nil)
	ctx := context.Background()

	// 1. Check +888 8777 calibrated valuation without DB repo (prior should reflect Supreme King Tier)
	val8777, err := engine.Valuate(ctx, "+888 8777")
	if err != nil {
		t.Fatalf("valuation failed for +888 8777: %v", err)
	}

	exp8777, _ := val8777.ExpectedTON.Float64()
	if exp8777 < 600000.0 {
		t.Errorf("expected +888 8777 calibrated valuation >= 600,000 TON, got %.2f", exp8777)
	}

	// 2. Check Fragment direct URL generation (MUST include 888 prefix without +, e.g. /number/8888777)
	expectedURL := "https://fragment.com/number/8888777"
	if val8777.FragmentDirectURL != expectedURL {
		t.Errorf("expected FragmentDirectURL %q, got %q", expectedURL, val8777.FragmentDirectURL)
	}

	// 3. Check OnChainAudit for Genesis numbers (must be correctly flagged as Genesis)
	if val8777.OnChainAudit.RestrictionStatusEn != "Original 4-Digit Genesis — Clean & Verified" {
		t.Errorf("expected Genesis restriction status, got %q", val8777.OnChainAudit.RestrictionStatusEn)
	}

	// 4. Standard 8-digit Fragment direct URL check (+888 8888 8888 -> /number/88888888888)
	val8888, err := engine.Valuate(ctx, "+888 8888 8888")
	if err != nil {
		t.Fatalf("valuation failed: %v", err)
	}
	expected8888URL := "https://fragment.com/number/88888888888"
	if val8888.FragmentDirectURL != expected8888URL {
		t.Errorf("expected FragmentDirectURL %q, got %q", expected8888URL, val8888.FragmentDirectURL)
	}
}

func TestOverhaul_NeverBelowFloorAndGenesisSixEightHierarchy(t *testing.T) {
	engine := NewValuationEngine(nil, nil, nil)
	ctx := context.Background()

	// 1. User-reported under-floor regression: +888 0969 4205 must never fall to ~1,000 TON
	valUser, err := engine.Valuate(ctx, "+888 0969 4205")
	if err != nil {
		t.Fatalf("Valuate(+888 0969 4205) failed: %v", err)
	}
	expUser, _ := valUser.ExpectedTON.Float64()
	lowUser, _ := valUser.LowTON.Float64()
	if expUser < 3200.0 || lowUser < 3200.0 {
		t.Errorf("standard +888 0969 4205 dropped below market floor: low=%.2f exp=%.2f (expected >= 3,200 TON)", lowUser, expUser)
	}

	// 2. Genesis 6-consecutive-eight hierarchy: +888 8889 and +888 8880 must strictly outrank +888 8222
	val8889, err := engine.Valuate(ctx, "+888 8889")
	if err != nil {
		t.Fatalf("Valuate(+888 8889) failed: %v", err)
	}
	val8222, err := engine.Valuate(ctx, "+888 8222")
	if err != nil {
		t.Fatalf("Valuate(+888 8222) failed: %v", err)
	}
	exp8889, _ := val8889.ExpectedTON.Float64()
	exp8222, _ := val8222.ExpectedTON.Float64()
	if exp8889 <= exp8222 {
		t.Errorf("expected +888 8889 (%.2f TON) > +888 8222 (%.2f TON)", exp8889, exp8222)
	}
}

func TestHumanPsychology_MirrorsQuadRepeatsAndRhythm(t *testing.T) {
	engine := NewValuationEngine(nil, nil, nil)
	ctx := context.Background()

	eval := func(n string) float64 {
		v, err := engine.Valuate(ctx, n)
		if err != nil {
			t.Fatalf("Valuate(%q) failed: %v", n, err)
		}
		f, _ := v.ExpectedTON.Float64()
		return f
	}

	pRandom := eval("+888 0802 4317")
	pRhythm := eval("+888 0100 2929")       // Clean hundred + ABAB pair
	pScattered4 := eval("+888 7172 7375")   // 4 scattered 7s
	pScattered8 := eval("+888 8128 3848")   // 4 scattered 8s (7 eights with +888)
	pDualMirror := eval("+888 1221 4554")   // Both 4-digit visual blocks are mirrors
	pQuadTail := eval("+888 0419 7777")     // 4 consecutive 7s at tail
	pPureMirror := eval("+888 1937 7391")   // Pure 8-digit mirror palindrome (non-ladder)
	pFullMirror := eval("+888 1234 4321")   // Full 8-digit mirror + sequential ladder
	pWhaleTwin := eval("+888 0007 0007")    // Twin zero-padded whale block

	if pRhythm <= pRandom*1.50 {
		t.Errorf("expected +888 0100 2929 (%.2f) > 1.50x random floor (%.2f)", pRhythm, pRandom)
	}
	if pScattered4 <= pRandom*1.45 {
		t.Errorf("expected 4-scattered-digit +888 7172 7375 (%.2f) > 1.45x random floor (%.2f)", pScattered4, pRandom)
	}
	if pScattered8 <= pScattered4 {
		t.Errorf("expected 4-scattered-eights +888 8128 3848 (%.2f) > +888 7172 7375 (%.2f)", pScattered8, pScattered4)
	}
	if pDualMirror <= pRhythm {
		t.Errorf("expected dual-mirror +888 1221 4554 (%.2f) > +888 0100 2929 (%.2f)", pDualMirror, pRhythm)
	}
	if pQuadTail <= pDualMirror {
		t.Errorf("expected quad-tail +888 0419 7777 (%.2f) > dual-mirror +888 1221 4554 (%.2f)", pQuadTail, pDualMirror)
	}
	if pPureMirror <= pDualMirror {
		t.Errorf("expected pure mirror +888 1937 7391 (%.2f) > dual-mirror +888 1221 4554 (%.2f)", pPureMirror, pDualMirror)
	}
	if pWhaleTwin <= pFullMirror || pWhaleTwin <= pPureMirror*2.0 {
		t.Errorf("expected whale twin +888 0007 0007 (%.2f) > ladder-mirror (%.2f) and > 2x pure mirror (%.2f)", pWhaleTwin, pFullMirror, pPureMirror)
	}
}

func TestOverhaul_RightBlockRecencyAndGenesis2026Calibration(t *testing.T) {
	engine := NewValuationEngine(nil, nil, nil)
	ctx := context.Background()

	eval := func(n string) float64 {
		v, err := engine.Valuate(ctx, n)
		if err != nil {
			t.Fatalf("Valuate(%q) failed: %v", n, err)
		}
		f, _ := v.ExpectedTON.Float64()
		return f
	}

	// 1. Human Recency Effect: Clean 4-digit ending (+888 0379 2424) MUST beat clean opening + random ending (+888 0303 6941)
	rightClean := eval("+888 0379 2424")
	leftClean := eval("+888 0303 6941")
	if rightClean <= leftClean*1.35 {
		t.Errorf("Right-block recency violated: +888 0379 2424 (%.2f) must exceed +888 0303 6941 (%.2f) by >= 1.35x", rightClean, leftClean)
	}

	// 2. 2026 Genesis 4-Digit Scarcity & 5-Eight Prefix Crown (+888 8865 > +888 8532 >= 150,000 TON)
	genBase := eval("+888 8532")
	gen5Eight := eval("+888 8865")
	gen8800 := eval("+888 8800")
	if genBase < 150000.0 {
		t.Errorf("2026 Genesis baseline +888 8532 too low: got %.2f, want >= 150,000 TON", genBase)
	}
	if gen5Eight <= genBase*1.25 {
		t.Errorf("Genesis 5-eight crown +888 8865 (%.2f) must clearly outrank random +888 8532 (%.2f)", gen5Eight, genBase)
	}
	if gen8800 < 420000.0 || gen8800 > 580000.0 {
		t.Errorf("Genesis Anchor King +888 8800 = %.2f, want in [420,000, 580,000] TON", gen8800)
	}

	// 3. Full 136,566 Corpus Histogram sum check
	totalHist := 0
	for _, cnt := range TrainedCorpus136566Histograms["max_run"] {
		totalHist += cnt
	}
	if totalHist != 136566 {
		t.Errorf("TrainedCorpus136566Histograms['max_run'] sum = %d, want exact 136566", totalHist)
	}
}




