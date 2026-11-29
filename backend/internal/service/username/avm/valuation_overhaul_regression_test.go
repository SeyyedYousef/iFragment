package avm

import (
	"context"
	"testing"
	"time"
)

func TestOverhaul_TypoAndPhoneticShadowHierarchy(t *testing.T) {
	DisableDatamuseNetwork = true
	defer func() { DisableDatamuseNetwork = false }()

	svc := NewValuationService(nil, nil, nil)
	ctx := context.Background()

	pairs := []struct {
		canonical   string
		shadow      string
		minCanonTON float64
		maxShadow   float64
	}{
		{"miner", "mainer", 70000.0, 200.0},
		{"wallet", "walet", 500000.0, 280.0},
		{"crypto", "krypto", 150000.0, 200.0},
		{"bitcoin", "bitcon", 100000.0, 200.0},
		{"market", "markit", 50000.0, 200.0},
	}

	for _, p := range pairs {
		shadowCheck := DetectTypoOrPhoneticShadow(p.shadow)
		if !shadowCheck.IsShadow {
			t.Fatalf("expected @%s to be detected as typo/phonetic shadow of @%s, got IsShadow=false", p.shadow, p.canonical)
		}
		if DetectTypoOrPhoneticShadow(p.canonical).IsShadow {
			t.Fatalf("canonical flagship @%s must NEVER be flagged as a typo shadow", p.canonical)
		}

		resCanon, err := svc.Valuate(ctx, p.canonical, 1.0)
		if err != nil {
			t.Fatalf("Valuate(%q) failed: %v", p.canonical, err)
		}
		resShadow, err := svc.Valuate(ctx, p.shadow, 1.0)
		if err != nil {
			t.Fatalf("Valuate(%q) failed: %v", p.shadow, err)
		}

		canonTON, _ := resCanon.ExpectedTON.Float64()
		shadowTON, _ := resShadow.ExpectedTON.Float64()

		if canonTON < p.minCanonTON {
			t.Errorf("canonical @%s ExpectedTON = %.2f, want >= %.2f", p.canonical, canonTON, p.minCanonTON)
		}
		if shadowTON > p.maxShadow {
			t.Errorf("shadow @%s ExpectedTON = %.2f, want <= %.2f", p.shadow, shadowTON, p.maxShadow)
		}
		if canonTON < shadowTON*100.0 {
			t.Errorf("expected massive valuation gap between @%s (%.2f) and shadow @%s (%.2f)", p.canonical, canonTON, p.shadow, shadowTON)
		}
		if resShadow.PhishingThreat == nil || !resShadow.PhishingThreat.HasThreat {
			t.Errorf("expected PhishingThreat warning on shadow @%s", p.shadow)
		}
	}

	// Ensure clean English plurals are NOT misclassified as extra-char typos
	for _, plural := range []string{"miners", "wallets", "traders", "holders"} {
		if res := DetectTypoOrPhoneticShadow(plural); res.IsShadow {
			t.Errorf("legitimate plural @%s was falsely flagged as typo shadow (%s of @%s)", plural, res.ShadowType, res.CanonicalWord)
		}
	}
}

func TestOverhaul_TetherAnchorAndMADConeBound(t *testing.T) {
	DisableDatamuseNetwork = true
	defer func() { DisableDatamuseNetwork = false }()

	svc := NewValuationService(nil, nil, nil)
	ctx := context.Background()

	// 1. @tether must reflect flagship Web3 anchor (>= 180,000 TON)
	resTether, err := svc.Valuate(ctx, "tether", 1.0)
	if err != nil {
		t.Fatalf("Valuate('tether') failed: %v", err)
	}
	tetherTON, _ := resTether.ExpectedTON.Float64()
	if tetherTON < 180000.0 {
		t.Errorf("expected @tether >= 180,000 TON, got %.2f", tetherTON)
	}

	// 2. Extreme MAD dispersion (e.g. mad=3.0 on @smart) must never explode HighTON > 2.2x ExpectedTON
	cfg := DefaultEngineConfig()
	now := time.Now()
	_, charLen, feat := ClassifyUsername("smart")
	baseLog, _, _, _ := CalcBaseLog(nil, nil, nil, cfg, feat, now)
	exp, low, high := CalcRangeLog(baseLog, 0, 0, 0, 3.0, int(charLen), cfg)
	if high > exp*2.0 || low < exp*0.45 {
		t.Errorf("MAD cone bound failed for mad=3.0: low=%.2f exp=%.2f high=%.2f", low, exp, high)
	}
}

func TestOverhaul_4CharQuantilesAndNegativeCompounds(t *testing.T) {
	DisableDatamuseNetwork = true
	defer func() { DisableDatamuseNetwork = false }()

	svc := NewValuationService(nil, nil, nil)
	ctx := context.Background()

	evalTON := func(handle string) float64 {
		res, err := svc.Valuate(ctx, handle, 1.0)
		if err != nil {
			t.Fatalf("Valuate(%q) failed: %v", handle, err)
		}
		v, _ := res.ExpectedTON.Float64()
		return v
	}

	// 1. @ddzz (4-char AABB consonant twin — sold on Fragment for 6,074 TON; protocol floor 5,050 TON, NEVER 25 TON!)
	ddzz := evalTON("ddzz")
	if ddzz < 5050.0 || ddzz > 8500.0 {
		t.Errorf("@ddzz ExpectedTON = %.2f, want in [5050, 8500] TON", ddzz)
	}

	// 2. @aaac (4-char asymmetric 3-repeat AAAB) vs @aaaa (4-char pure quad AAAA)
	aaac := evalTON("aaac")
	aaaa := evalTON("aaaa")
	if aaac < 5050.0 || aaac > 7000.0 {
		t.Errorf("@aaac ExpectedTON = %.2f, want in [5050, 7000] TON", aaac)
	}
	if aaaa < 35000.0 || aaaa <= aaac*4.0 {
		t.Errorf("@aaaa (%.2f) must vastly exceed @aaac (%.2f)", aaaa, aaac)
	}

	// 3. Negative & Possessive Compounds (@lowtrust sold 111 TON, @myboy auction 179 TON — NEVER 5,000+ TON!)
	lowtrust := evalTON("lowtrust")
	myboy := evalTON("myboy")
	if lowtrust > 250.0 {
		t.Errorf("@lowtrust ExpectedTON = %.2f, want <= 250 TON", lowtrust)
	}
	if myboy > 260.0 {
		t.Errorf("@myboy ExpectedTON = %.2f, want <= 260 TON", myboy)
	}

	// 4. Ordinary 2-word compounds (@bitnews=160.65 TON, @cashrain=100 TON) vs Canonical @notcoin
	bitnews := evalTON("bitnews")
	if bitnews > 650.0 {
		t.Errorf("@bitnews ExpectedTON = %.2f, want <= 650 TON", bitnews)
	}
	notcoin := evalTON("notcoin")
	if notcoin < 100000.0 {
		t.Errorf("@notcoin ExpectedTON = %.2f, want >= 100,000 TON (canonical Web3 entity must not be split as 'not'+'coin')", notcoin)
	}
}

