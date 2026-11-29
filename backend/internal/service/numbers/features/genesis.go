package features

// GenesisMeta holds the exact micro-segment pricing metadata for a 4-digit Genesis number
type GenesisMeta struct {
	IsGenesis         bool    `json:"is_genesis"`
	TierKey           string  `json:"tier_key"`
	TitleEn           string  `json:"title_en"`
	TitleFa           string  `json:"title_fa"`
	Description       string  `json:"description"`
	BetaGenesis       float64 `json:"beta_genesis"`
	EstimatedFloorTON float64 `json:"estimated_floor_ton"`
}

// ClassifyGenesis evaluates a 4-digit suffix (+888 8000 .. +888 8999)
// Calibrated to real 2026 Fragment clearing sales over GenesisInitialFloorTON = 158,000 TON (ln ≈ 11.97035):
// Verified 2026 sales: +888 8800 = 440,000, +888 8899 = 461,538, +888 8222 = 520,000, +888 8588 = 589,552, +888 8777 = 651,358, +888 8666 = 666,666.
func ClassifyGenesis(suffix string) (GenesisMeta, bool) {
	if len(suffix) != 4 || suffix[0] != '8' {
		return GenesisMeta{}, false
	}

	// 1. Tier 0: Godhead Genesis (+888 8888 - Historical ATH #1 of all numbers, 7 consecutive eights)
	if suffix == "8888" {
		return GenesisMeta{
			IsGenesis:         true,
			TierKey:           "GENESIS_GODHEAD_8888",
			TitleEn:           "Genesis Supreme Godhead (#1 ATH)",
			TitleFa:           "شماره جنسیس سرور شماره‌های جهان (+888 8888)",
			Description:       "Absolute #1 highest recorded valuation in Telegram history with 7 consecutive 8s",
			BetaGenesis:       1.98, // exp(11.97035 + 1.98) ≈ ~1,144,000 TON
			EstimatedFloorTON: 1050000.0,
		}, true
	}

	// 2. Tier 1A: Supreme Triple/Pristine Kings (+888 8777=651k, 8666=666k, 8999, 8000, 8880..8889)
	supremeKings := map[string]bool{
		"8777": true, "8666": true, "8999": true, "8000": true,
		"8880": true, "8889": true, "8887": true, "8881": true,
		"8886": true, "8885": true, "8883": true, "8882": true,
	}
	if supremeKings[suffix] {
		return GenesisMeta{
			IsGenesis:         true,
			TierKey:           "GENESIS_SUPREME_KING",
			TitleEn:           "Genesis Supreme Anchor King",
			TitleFa:           "پادشاه لنگرگاه جنسیس (رده شاهکار)",
			Description:       "Top-tier Genesis holy artifact with 6 consecutive eights, sacred triple repetition, or origin milestone",
			BetaGenesis:       1.45, // exp(11.97035 + 1.45) ≈ ~673,600 TON
			EstimatedFloorTON: 620000.0,
		}, true
	}

	// 3. Tier 1B: Anchor Kings (+888 8800=440k, 8899=461k, 8222=520k, 8588=589k, 8008, 8080, 8111, 8333, 8555)
	anchorKings := map[string]bool{
		"8008": true, "8800": true, "8080": true, "8588": true,
		"8111": true, "8222": true, "8333": true, "8555": true,
		"8899": true, "8877": true, "8866": true, "8811": true, "8822": true, "8833": true, "8855": true,
	}
	if anchorKings[suffix] {
		return GenesisMeta{
			IsGenesis:         true,
			TierKey:           "GENESIS_ANCHOR_KING",
			TitleEn:           "Genesis Anchor King",
			TitleFa:           "پادشاه لنگرگاه جنسیس",
			Description:       "Top-tier Genesis holy milestone with pristine zeroes, triple digits, or double-pair bookends",
			BetaGenesis:       1.15, // exp(11.97035 + 1.15) ≈ ~499,000 TON
			EstimatedFloorTON: 450000.0,
		}, true
	}

	// 4. Tier 2: Symmetric & Inversion Pairs (+888 8118, 8228, 8338, 8778, 8998, 8181, 8787, 8989, 8444)
	symmetricPairs := map[string]bool{
		"8118": true, "8228": true, "8338": true, "8448": true, "8558": true,
		"8668": true, "8778": true, "8998": true, "8181": true, "8282": true,
		"8383": true, "8484": true, "8585": true, "8686": true, "8787": true, "8989": true,
		"8444": true, "8844": true,
	}
	if symmetricPairs[suffix] {
		return GenesisMeta{
			IsGenesis:         true,
			TierKey:           "GENESIS_SYMMETRIC_PAIR",
			TitleEn:           "Genesis Symmetric Pair",
			TitleFa:           "جنسیس متقارن و جفت‌های آینه‌ای",
			Description:       "Flawless 2-digit mirror or alternating symmetry inside 4-digit Genesis space",
			BetaGenesis:       0.92, // exp(11.97035 + 0.92) ≈ ~396,500 TON
			EstimatedFloorTON: 355000.0,
		}, true
	}

	// 5. Tier 3: Consecutive Ladders (+888 8123, 8765, 8901, 8012, 8567, 8678, 8456)
	ladders := map[string]bool{
		"8123": true, "8765": true, "8901": true, "8012": true,
		"8321": true, "8567": true, "8678": true, "8456": true,
	}
	if ladders[suffix] {
		return GenesisMeta{
			IsGenesis:         true,
			TierKey:           "GENESIS_LADDER_SEQUENCE",
			TitleEn:           "Genesis Ladder Sequence",
			TitleFa:           "جنسیس پله‌ای متوالی",
			Description:       "Contiguous ascending or descending ladder sequence within Genesis range",
			BetaGenesis:       0.68, // exp(11.97035 + 0.68) ≈ ~311,900 TON
			EstimatedFloorTON: 285000.0,
		}, true
	}

	// 6. Tier 4: Cultural Lucky Genesis (+888 8168, 8520, 8314, 8688, 8868, 8988, 8788, 8518, 8884)
	culturalLucky := map[string]bool{
		"8168": true, "8520": true, "8314": true, "8688": true, "8868": true,
		"8988": true, "8788": true, "8518": true, "8884": true, "8088": true, "8808": true,
	}
	if culturalLucky[suffix] {
		return GenesisMeta{
			IsGenesis:         true,
			TierKey:           "GENESIS_CULTURAL_LUCKY",
			TitleEn:           "Genesis Cultural Lucky Code",
			TitleFa:           "جنسیس نمادهای خوش‌یمن جهانی",
			Description:       "High-demand Chinese/Global cultural fortune code in Genesis format",
			BetaGenesis:       0.56, // exp(11.97035 + 0.56) ≈ ~276,600 TON
			EstimatedFloorTON: 255000.0,
		}, true
	}

	// 7. Tier 5A: Single Non-8 / Round-Hundred Genesis (+888 8001 .. 8009, 8010, 8020, 8090, 8100..8900)
	isSingleNonEight := false
	nonEightCount := 0
	for _, ch := range suffix[1:] {
		if ch != '0' && ch != '8' {
			nonEightCount++
		}
	}
	if (suffix[1] == '0' && suffix[2] == '0' && suffix[3] >= '1' && suffix[3] <= '9') ||
		(suffix[1] == '0' && suffix[3] == '0') ||
		(suffix[2] == '0' && suffix[3] == '0') ||
		nonEightCount <= 1 {
		isSingleNonEight = true
	}

	if isSingleNonEight {
		return GenesisMeta{
			IsGenesis:         true,
			TierKey:           "GENESIS_SINGLE_OFFSET",
			TitleEn:           "Genesis Single Offset Milestone",
			TitleFa:           "جنسیس تک‌رقمی و مایلستون‌های نخستین",
			Description:       "First-cohort Genesis ordinal milestone with minimum entropy (+888 8001..8009)",
			BetaGenesis:       0.46, // exp(11.97035 + 0.46) ≈ ~250,300 TON
			EstimatedFloorTON: 230000.0,
		}, true
	}

	// 8. Tier 5B: Five-Eight Prefix Crown (+888 88AB e.g. +888 8865 -> 5 consecutive eights +88888AB!)
	if suffix[1] == '8' {
		return GenesisMeta{
			IsGenesis:         true,
			TierKey:           "GENESIS_FIVE_EIGHT_CROWN",
			TitleEn:           "Genesis 5-Eight Prefix Crown",
			TitleFa:           "تاج پنج هشت متوالی جنسیس (+888 88XX)",
			Description:       "Forms 5 contiguous eights (+888 88..) across the E.164 country prefix and Genesis block",
			BetaGenesis:       0.36, // exp(11.97035 + 0.36) ≈ ~226,500 TON
			EstimatedFloorTON: 205000.0,
		}, true
	}

	// 9. Tier 5C: Trailing Double-Digit or Leading Pair Genesis (+888 8ABB or +888 8AAB, e.g. 8177, 8771)
	if suffix[2] == suffix[3] || suffix[1] == suffix[2] {
		return GenesisMeta{
			IsGenesis:         true,
			TierKey:           "GENESIS_DOUBLE_DIGIT_PAIR",
			TitleEn:           "Genesis Double-Digit Cadence",
			TitleFa:           "جنسیس دارای جفت‌رقم تکرارشونده",
			Description:       "Clean adjacent digit pair inside scarce 1,000-supply 4-digit Genesis block",
			BetaGenesis:       0.20, // exp(11.97035 + 0.20) ≈ ~193,000 TON
			EstimatedFloorTON: 180000.0,
		}, true
	}

	// 10. Tier 6: Baseline Genesis (Remaining standard 4-digit numbers, e.g. +888 8532, +888 8501)
	return GenesisMeta{
		IsGenesis:         true,
		TierKey:           "GENESIS_STANDARD_BASELINE",
		TitleEn:           "Genesis Standard Collectible",
		TitleFa:           "جنسیس استاندارد 4 رقمی",
		Description:       "Authentic 4-digit Genesis collection scarcity (1 of 1,000 ever minted)",
		BetaGenesis:       0.0, // exp(11.97035 + 0.0) ≈ ~158,000 TON (2026 Genesis floor)
		EstimatedFloorTON: 158000.0,
	}, true
}
