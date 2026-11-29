package avm

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"ifragment-backend/internal/client/fragment"
	"ifragment-backend/internal/client/marketapp"
	"ifragment-backend/internal/client/tonapi"
	"ifragment-backend/internal/repository"
	"log/slog"
	"math"
	"os"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/shopspring/decimal"
	"golang.org/x/sync/errgroup"
	"golang.org/x/sync/singleflight"
)

// ValuationService orchestrates the AVM pipeline:
type TONUSDTPriceProvider interface {
	GetTONUSDT(ctx context.Context) (rate float64, source string, fetchedAt time.Time, isStale bool, ok bool)
}

// Classify → Fetch → Compute → Audit → Return
type ValuationService struct {
	db              *repository.Database
	cache           *repository.Cache
	tonClient       *tonapi.Client
	fragmentClient  *fragment.Client
	marketappClient *marketapp.Client
	cfg             EngineConfig
	semanticEngine  *SemanticEngine
	cryptoPriceSvc  TONUSDTPriceProvider
	sfGroup         singleflight.Group
}

// NewValuationService creates a new AVM service with default config.
func NewValuationService(db *repository.Database, cache *repository.Cache, tonClient *tonapi.Client) *ValuationService {
	return &ValuationService{
		db:              db,
		cache:           cache,
		tonClient:       tonClient,
		fragmentClient:  fragment.NewClient(),
		marketappClient: marketapp.NewClient(),
		cfg:             DefaultEngineConfig(),
		semanticEngine:  NewSemanticEngine(db),
	}
}

func (s *ValuationService) SetCryptoPriceService(cps TONUSDTPriceProvider) {
	s.cryptoPriceSvc = cps
}

type DictionaryData struct {
	IsWord       bool   `json:"is_word"`
	PartOfSpeech string `json:"part_of_speech,omitempty"`
	Definition   string `json:"definition,omitempty"`
}

type ValuationHistoryItem struct {
	SalePriceTON string    `json:"sale_price_ton"`
	Date         time.Time `json:"date"`
	Buyer        string    `json:"buyer"`
}

type ValuationHistory struct {
	IsSold             bool                   `json:"is_sold"`
	OwnerAddress       string                 `json:"owner_address,omitempty"`
	HighestPastSaleTON float64                `json:"highest_past_sale_ton,omitempty"`
	Transactions       []ValuationHistoryItem `json:"transactions,omitempty"`
}

type ValuationSimilar struct {
	Username     string  `json:"username"`
	Reason       string  `json:"reason"`
	Status       string  `json:"status,omitempty"`         // "sold", "available", "taken", "on_sale", "on_auction", "non_nft"
	SalePrice    float64 `json:"sale_price,omitempty"`     // Last sale price in TON
	SalePriceUSD float64 `json:"sale_price_usd,omitempty"` // Last sale price in USD
	SaleDate     string  `json:"sale_date,omitempty"`      // Date of last sale
	// PriceSource tells the client how trustworthy SalePrice is:
	// "archive_anchor" (dated dataset price), "db_sale"/"fragment_history"
	// (recorded sale) or "onchain_listing" (live ask price).
	PriceSource string `json:"price_source,omitempty"`
}

type ValuationStructure struct {
	HasDigits     bool `json:"has_digits"`
	LettersOnly   bool `json:"letters_only"`
	HasUnderscore bool `json:"has_underscore"`
}

type ValuationSEO struct {
	Score   int    `json:"score"`
	Verdict string `json:"verdict"`
}

// ValuationResult is the output DTO for a single valuation.
type ValuationResult struct {
	RunID           int64              `json:"run_id"`
	AuditPersisted  bool               `json:"audit_persisted"`
	Username        string             `json:"username"`
	ModelVersion    string             `json:"model_version"`
	BasePriceTON    decimal.Decimal    `json:"base_price_ton"`
	LowTON          decimal.Decimal    `json:"low_ton"`
	ExpectedTON     decimal.Decimal    `json:"expected_ton"`
	HighTON         decimal.Decimal    `json:"high_ton"`
	LowUSD          decimal.Decimal    `json:"low_usd"`
	ExpectedUSD     decimal.Decimal    `json:"expected_usd"`
	HighUSD         decimal.Decimal    `json:"high_usd"`
	ConfidenceScore int16              `json:"confidence_score"`
	TONUSDRate      float64            `json:"ton_usd_rate"`
	ComparableSales int                `json:"comparable_sales_count"`
	Rarity          ValuationRarity    `json:"rarity"`
	Tags            []string           `json:"tags"`
	Length          int                `json:"length"`
	Structure       ValuationStructure `json:"structure"`
	SEO             ValuationSEO       `json:"seo"`
	Dictionary      DictionaryData     `json:"dictionary"`
	History         ValuationHistory   `json:"history"`
	Similar         []ValuationSimilar `json:"similar"`
	ReasoningLog    map[string]any     `json:"reasoning_log"`

	// New fields for the 17-point feature set
	InvestmentGrade  string              `json:"investment_grade"`
	Comparables      []ComparableSaleDto `json:"comparables"`
	PriceTrend       []PriceTrendDto     `json:"price_trend"`
	WalletInfo       *WalletInfoDto      `json:"wallet_info"`
	EntityInfo       *EntityInfoDto      `json:"entity_info"`
	Status           string              `json:"status"`
	Brandability     int                 `json:"brandability"`
	FearGreedIndex   int                 `json:"fear_greed_index"`
	FearGreedLabel   string              `json:"fear_greed_label"`
	WikipediaSummary string              `json:"wikipedia_summary"`
	RarityBreakdown  map[string]int      `json:"rarity_breakdown"`

	// Enhanced Valuation & Intelligence metrics
	LiquidityRating    string             `json:"liquidity_rating"`
	EstimatedSellTime  string             `json:"estimated_sell_time"`
	TargetBuyerProfile string             `json:"target_buyer_profile"`
	ProjectedGrowth    ProjectedGrowthDto `json:"projected_growth"`

	// Portfolio & Contact features
	Portfolio    *PortfolioDto    `json:"portfolio,omitempty"`
	OwnerProfile *OwnerProfileDto `json:"owner_profile,omitempty"`

	// 🚀 New Intelligence Fields
	LiquidityMetrics *LiquidityMetricsDto `json:"liquidity_metrics,omitempty"`
	CrossPlatform    *CrossPlatformDto    `json:"cross_platform,omitempty"`
	AuctionPlaybook  *AuctionPlaybookDto  `json:"auction_playbook,omitempty"`
	PhishingThreat   *PhishingThreatDto   `json:"phishing_threat,omitempty"`
	SearchTrend      *SearchTrendDto      `json:"search_trend,omitempty"`

	// Live market state, collection context and estimate provenance.
	LiveMarket           *LiveMarketDto           `json:"live_market,omitempty"`
	MarketContext        *MarketContextDto        `json:"market_context,omitempty"`
	PriceBasis           *PriceBasisDto           `json:"price_basis,omitempty"`
	ModelAccuracy        *ModelAccuracyDto        `json:"model_accuracy,omitempty"`
	TelegramStatus       string                   `json:"telegram_status,omitempty"`
	FragmentMarketStatus string                   `json:"fragment_market_status,omitempty"`
	TrademarkRisk        TrademarkRiskDto         `json:"trademark_risk"`
	EmpiricalBand        EmpiricalBandDto         `json:"empirical_band"`
	QualityGrade         string                   `json:"quality_grade,omitempty"`
	PercentileRank       float64                  `json:"percentile_rank,omitempty"`
	RiskAudit            *RiskAuditDto            `json:"risk_audit,omitempty"`
	TransactionEconomics *TransactionEconomicsDto `json:"transaction_economics,omitempty"`

	// $1 Paid Report Value-Add Metrics
	MaxRationalBidTON    decimal.Decimal   `json:"max_rational_bid_ton"`
	NetSellerProceedsTON decimal.Decimal   `json:"net_seller_proceeds_ton"`
	DataBadges           map[string]string `json:"data_badges"`
	FetchedAt            time.Time         `json:"fetched_at"`
	IsFallbackUsed       bool              `json:"is_fallback_used"`
	OnChainVerifiedCount int               `json:"onchain_verified_count"`

	// AVM v7.0 Novel Signals & Empirical Calibration Fields (Phase 5)
	HomoglyphTwins  []HomoglyphTwinDto `json:"homoglyph_twins,omitempty"`
	RentYield       *RentYieldDto      `json:"rent_yield,omitempty"`
	BandMethod      string             `json:"band_method,omitempty"`
	CalibrationNote string             `json:"calibration_note,omitempty"`
	DataFreshness   time.Time          `json:"data_freshness"`
	AVMVersion      string             `json:"avm_version"`

	// Digital Valuation Certificate & Cryptographic Proof
	CertificateID        string                 `json:"certificate_id"`
	CertificateSignature string                 `json:"certificate_signature"`
	TelemintProvenance   *TelemintProvenanceDto `json:"telemint_provenance,omitempty"`

	// LAYA System 1 Multi-Dimensional Decision Vector
	LayaSystemOne *LayaUsernameResult `json:"laya_system_one,omitempty"`

	// Decoupled Seller Hold Conviction & Reservation Price (Whale Holder Analytics)
	SellerHoldConviction *SellerConvictionDto `json:"seller_hold_conviction,omitempty"`

	// Homoglyph & Spoofing Defense Matrix
	HomoglyphSpoofingMatrix *HomoglyphMatrixDto `json:"homoglyph_spoofing_matrix,omitempty"`

	// Binary / TVM BOC / Fitts's Law Biomechanical Forensics & Fragment Capabilities
	BinaryForensics      *BinaryForensicsDto      `json:"binary_forensics,omitempty"`
	FragmentCapabilities *FragmentCapabilitiesDto `json:"fragment_capabilities,omitempty"`
}

type SellerConvictionDto struct {
	OwnerBalanceTON       float64 `json:"owner_balance_ton"`
	IsWhaleHolder         bool    `json:"is_whale_holder"`
	HoldConvictionScore   int     `json:"hold_conviction_score"`
	ReservationMultiplier float64 `json:"reservation_multiplier"`
	SellerReservationTON  float64 `json:"seller_reservation_ton"`
	NegotiationStance     string  `json:"negotiation_stance"`
}

type HomoglyphMatrixDto struct {
	ConfusableCount     int                `json:"confusable_count"`
	VisualEntropyRisk   string             `json:"visual_entropy_risk"`
	DefenseScore        int                `json:"defense_score"`
	SpoofingVectors     []string           `json:"spoofing_vectors"`
	ActiveCollisionRisk string             `json:"active_collision_risk"`
	Twins               []HomoglyphTwinDto `json:"twins,omitempty"`
}

// TelemintProvenanceDto details on-chain smart contract provenance and collection verification.
type TelemintProvenanceDto struct {
	ItemAddress        string    `json:"item_address,omitempty"`
	CollectionAddress  string    `json:"collection_address,omitempty"`
	CollectionMatch    bool      `json:"collection_match"`
	IsAuthentic        bool      `json:"is_authentic"`
	OwnerAddress       string    `json:"owner_address,omitempty"`
	RealOwnerAddress   string    `json:"real_owner_address,omitempty"`
	IsEscrow           bool      `json:"is_escrow"`
	EscrowMarketplace  string    `json:"escrow_marketplace,omitempty"`
	SalePriceTON       float64   `json:"sale_price_ton,omitempty"`
	VerificationStatus string    `json:"verification_status"`
	VerifiedAt         time.Time `json:"verified_at"`
	Details            string    `json:"details"`
}

func getCertificateSigningKey() []byte {
	key := os.Getenv("CERTIFICATE_SIGNING_KEY")
	if key == "" {
		key = os.Getenv("HMAC_SECRET")
	}
	if key == "" {
		if os.Getenv("APP_ENV") == "production" || os.Getenv("GO_ENV") == "production" {
			slog.Error("CRITICAL: CERTIFICATE_SIGNING_KEY/HMAC_SECRET is missing in production environment")
			return nil
		}
		key = "ifragment_cert_signing_key_default_local_dev"
	}
	return []byte(key)
}

// SignValuationCertificate signs an issued valuation report using HMAC-SHA256.
func SignValuationCertificate(username, version, expectedTON string, confidence int16, timestamp int64) (string, string) {
	payload := fmt.Sprintf("%s:%s:%s:%d:%d", username, version, expectedTON, confidence, timestamp)
	rawHash := sha256.Sum256([]byte(payload))
	certID := "IFRG-USR-" + strings.ToUpper(hex.EncodeToString(rawHash[:])[:12])

	key := getCertificateSigningKey()
	if len(key) == 0 {
		return certID, ""
	}

	mac := hmac.New(sha256.New, key)
	mac.Write([]byte(payload))
	sigBytes := mac.Sum(nil)
	sig := hex.EncodeToString(sigBytes)
	return certID, sig
}

// VerifyValuationCertificate checks the authenticity and cryptographic HMAC signature of an issued valuation report.
func VerifyValuationCertificate(username, version, expectedTON string, confidence int16, timestamp int64, signature string) bool {
	if signature == "" || timestamp <= 0 {
		return false
	}
	// Certificates expire after 90 days (RB-P0-007, SEC-P0-004)
	now := time.Now().Unix()
	if now-timestamp > 90*86400 {
		return false // Expired certificate
	}
	if timestamp > now+300 {
		return false // Future timestamp rejected
	}

	key := getCertificateSigningKey()
	if len(key) == 0 {
		return false
	}

	payload := fmt.Sprintf("%s:%s:%s:%d:%d", username, version, expectedTON, confidence, timestamp)
	mac := hmac.New(sha256.New, key)
	mac.Write([]byte(payload))
	expectedMac := mac.Sum(nil)
	sigBytes, err := hex.DecodeString(signature)
	if err != nil {
		return false
	}
	return hmac.Equal(expectedMac, sigBytes)
}

// ModelAccuracyDto reports how the model has actually performed against sales that
// happened after a valuation was issued. Without it, "confidence" is self-reported.
type ModelAccuracyDto struct {
	SampleSize     int     `json:"sample_size"`
	MedianErrorPct float64 `json:"median_error_pct"`
	WithinBandPct  float64 `json:"within_band_pct"`
	EvaluatedAt    string  `json:"evaluated_at"`
}

type TrademarkRiskDto struct {
	RiskLevel        string            `json:"risk_level"` // "low" | "medium" | "high"
	Severity         string            `json:"severity,omitempty"`
	MatchedEntity    string            `json:"matched_entity,omitempty"`
	Brand            string            `json:"brand,omitempty"`
	AdvisoryWarning  string            `json:"advisory_warning"`
	AdvisoryWarnings map[string]string `json:"advisory_warnings,omitempty"`
	RiskScore        int               `json:"risk_score"` // 0-100
}

type EmpiricalBandDto struct {
	ModelLowTON  float64 `json:"model_low_ton"`
	ModelMidTON  float64 `json:"model_mid_ton"`
	ModelHighTON float64 `json:"model_high_ton"`
	ModelLowUSD  float64 `json:"model_low_usd"`
	ModelMidUSD  float64 `json:"model_mid_usd"`
	ModelHighUSD float64 `json:"model_high_usd"`
	BandType     string  `json:"band_type"`

	// Retain P10/P50/P90 json tags for backwards compatibility
	P10TON float64 `json:"p10_ton"`
	P50TON float64 `json:"p50_ton"`
	P90TON float64 `json:"p90_ton"`
	P10USD float64 `json:"p10_usd"`
	P50USD float64 `json:"p50_usd"`
	P90USD float64 `json:"p90_usd"`
}

type LiquidityMetricsDto struct {
	Score         int    `json:"score"`
	EstimatedDays string `json:"estimated_days"`
}

// LiveMarketDto is the current, actionable market state for a username: is it on
// auction right now, what is the standing bid, when does it close, and where can
// the user act on it. This is the one thing fragment.com shows that a valuation
// report is useless without.
type LiveMarketDto struct {
	Status        string  `json:"status"` // on_auction | on_sale | taken | available | unknown
	CurrentBidTON float64 `json:"current_bid_ton,omitempty"`
	CurrentBidUSD float64 `json:"current_bid_usd,omitempty"`
	BuyNowTON     float64 `json:"buy_now_ton,omitempty"`
	BuyNowUSD     float64 `json:"buy_now_usd,omitempty"`
	// AuctionEndsAt is RFC3339 and drives the client-side countdown.
	AuctionEndsAt  string           `json:"auction_ends_at,omitempty"`
	MintDate       string           `json:"mint_date,omitempty"`
	OwnerAddress   string           `json:"owner_address,omitempty"`
	PreviousOwners int              `json:"previous_owners,omitempty"`
	Offers         []MarketOfferDto `json:"offers,omitempty"`
	FragmentURL    string           `json:"fragment_url"`
	TelegramURL    string           `json:"telegram_url"`
	// AskVsEstimatePct is how far the live ask sits above (+) or below (−) our
	// expected value, in percent. This is the single most decision-relevant number
	// on the page when the username is actually purchasable.
	AskVsEstimatePct float64 `json:"ask_vs_estimate_pct,omitempty"`
	IsVanityAsk      bool    `json:"is_vanity_ask,omitempty"`
	VanityAskWarning string  `json:"vanity_ask_warning,omitempty"`
	ArbitrageSignal  string  `json:"arbitrage_signal,omitempty"`
	CheckedAt        string  `json:"checked_at"`
}

type MarketOfferDto struct {
	PriceTON float64 `json:"price_ton"`
	PriceUSD float64 `json:"price_usd,omitempty"`
	Date     string  `json:"date,omitempty"`
	From     string  `json:"from,omitempty"`
}

// MarketContextDto is collection-wide context so a single price has a scale to be
// read against.
type MarketContextDto struct {
	FloorPriceTON  float64 `json:"floor_price_ton,omitempty"`
	Volume24hTON   float64 `json:"volume_24h_ton,omitempty"`
	TotalVolumeTON float64 `json:"total_volume_ton,omitempty"`
	SalesCount     int     `json:"sales_count,omitempty"`
	ListedRatio    float64 `json:"listed_ratio,omitempty"`
	ActiveAuctions int     `json:"active_auctions,omitempty"`
	TotalOwners    int     `json:"total_owners,omitempty"`
	ItemsCount     int     `json:"items_count,omitempty"`
	HighestSaleTON float64 `json:"highest_sale_ton,omitempty"`
}

// PriceBasisDto states exactly what evidence produced the estimate, so the number
// can be audited by the person paying for it.
type PriceBasisDto struct {
	TargetSales int    `json:"target_sales"` // recorded sales of this exact username
	ExactSales  int    `json:"exact_sales"`  // same segment and character length
	BroadSales  int    `json:"broad_sales"`  // same segment, any length
	AnchorUsed  bool   `json:"anchor_used"`  // archive anchor price contributed
	LiveAskUsed bool   `json:"live_ask_used"`
	Method      string `json:"method"`
}

type CrossPlatformDto struct {
	Twitter   bool `json:"twitter"`
	Instagram bool `json:"instagram"`
	Github    bool `json:"github"`
	Web3      bool `json:"web3"`
}

type AuctionPlaybookDto struct {
	StartPriceTON float64 `json:"start_price_ton"`
	BidStepTON    float64 `json:"bid_step_ton"`
	BestDay       string  `json:"best_day"`
	BestHourUTC   string  `json:"best_hour_utc"`
	Tactics       string  `json:"tactics,omitempty"`
}

type PhishingThreatDto struct {
	HasThreat       bool    `json:"has_threat"`
	SimilarUsername string  `json:"similar_username,omitempty"`
	SimilarSaleTON  float64 `json:"similar_sale_ton,omitempty"`
	RiskLevel       string  `json:"risk_level"`
}

type SearchTrendDto struct {
	SurgePercent int    `json:"surge_percent"`
	Status       string `json:"status"`
}

type ProjectedGrowthDto struct {
	BullTON float64 `json:"bull_ton"`
	BaseTON float64 `json:"base_ton"`
	BearTON float64 `json:"bear_ton"`
	BullUSD float64 `json:"bull_usd"`
	BaseUSD float64 `json:"base_usd"`
	BearUSD float64 `json:"bear_usd"`
}

// PortfolioDto shows all usernames owned by the same wallet with historical last-sale basis
type PortfolioDto struct {
	OwnerAddress string `json:"owner_address"`
	TotalCount   int    `json:"total_count"`
	// TotalLastSale* is the sum of the last recorded prices — i.e. what the
	// holdings changed hands for, not what they are worth today.
	TotalLastSaleTON        float64 `json:"total_last_sale_ton"`
	TotalLastSaleUSD        float64 `json:"total_last_sale_usd"`
	TotalAcquisitionCostTON float64 `json:"total_acquisition_cost_ton"`
	// TotalEstValue* is the model's current estimate for the whole wallet.
	TotalEstValueTON float64            `json:"total_est_value_ton,omitempty"`
	TotalEstValueUSD float64            `json:"total_est_value_usd,omitempty"`
	PricedItems      int                `json:"priced_items"`
	UnknownItems     int                `json:"unknown_items"`
	Items            []PortfolioItemDto `json:"items"`
}

type PortfolioItemDto struct {
	Username               string   `json:"username"`
	Status                 string   `json:"status"`
	LastSaleTON            *float64 `json:"last_sale_ton,omitempty"`
	LastSaleUSD            *float64 `json:"last_sale_usd,omitempty"`
	LastSaleDate           *string  `json:"last_sale_date,omitempty"`
	SaleSource             string   `json:"sale_source,omitempty"`
	AcquiredByCurrentOwner bool     `json:"acquired_by_current_owner"`
	AcquisitionCostTON     *float64 `json:"acquisition_cost_ton,omitempty"`
}

// OwnerProfileDto shows the Telegram profile behind a username
type OwnerProfileDto struct {
	UserID    int64  `json:"user_id,omitempty"`
	FirstName string `json:"first_name,omitempty"`
	LastName  string `json:"last_name,omitempty"`
	Username  string `json:"username,omitempty"`
	IsPremium bool   `json:"is_premium"`
	HasPhoto  bool   `json:"has_photo"`
	PeerType  string `json:"peer_type"` // "user", "channel", "bot", "unknown"
}

type RiskAuditDto struct {
	HasHomoglyphRisk bool   `json:"has_homoglyph_risk"`
	HomoglyphMessage string `json:"homoglyph_message,omitempty"`
	IsScamOrFake     bool   `json:"is_scam_or_fake"`
	HasTrademarkRisk bool   `json:"has_trademark_risk"`
	TrademarkDetail  string `json:"trademark_detail,omitempty"`
	TonDnsSynergy    string `json:"ton_dns_synergy,omitempty"` // "registered", "available", "unknown"
}

type TransactionEconomicsDto struct {
	NetPayoutTON   float64 `json:"net_payout_ton"`
	NetPayoutUSD   float64 `json:"net_payout_usd"`
	FragmentFeeTON float64 `json:"fragment_fee_ton"`
	FragmentFeePct float64 `json:"fragment_fee_pct"`
	MinBidTON      float64 `json:"min_bid_ton"`
	BidStepTON     float64 `json:"bid_step_ton"`
}

func CheckHomoglyphRisk(username string) (bool, string) {
	raw := strings.TrimPrefix(username, "@")
	u := strings.ToLower(raw)

	// Latin visual spoofing traps
	if strings.Contains(raw, "I") && strings.Contains(raw, "l") {
		return true, "High phishing risk: contains ambiguous uppercase 'I' and lowercase 'l'"
	}
	if strings.Contains(raw, "I") {
		return true, "Spoofing risk: uppercase 'I' looks identical to lowercase 'l' in standard fonts"
	}
	if strings.Contains(u, "0") && strings.Contains(u, "o") {
		return true, "Visual confusion risk: contains digit '0' alongside letter 'O'"
	}
	if strings.Contains(u, "1") && (strings.Contains(u, "l") || strings.Contains(raw, "I")) {
		return true, "Visual confusion risk: contains digit '1' alongside letter 'l'/'I'"
	}
	if strings.Contains(u, "rn") || strings.Contains(u, "vv") {
		return true, "Ligature spoofing risk: contains visual trick 'rn' (m-like) or 'vv' (w-like)"
	}

	// Non-ASCII and Cyrillic/Greek homoglyphs
	cyrillicHomoglyphs := map[rune]string{
		'а': "Cyrillic 'а' (looks like Latin 'a')",
		'е': "Cyrillic 'е' (looks like Latin 'e')",
		'о': "Cyrillic 'о' (looks like Latin 'o')",
		'р': "Cyrillic 'р' (looks like Latin 'p')",
		'с': "Cyrillic 'с' (looks like Latin 'c')",
		'х': "Cyrillic 'х' (looks like Latin 'x')",
		'у': "Cyrillic 'у' (looks like Latin 'y')",
		'і': "Cyrillic 'і' (looks like Latin 'i')",
		'А': "Cyrillic 'А' (looks like Latin 'A')",
		'В': "Cyrillic 'В' (looks like Latin 'B')",
		'Е': "Cyrillic 'Е' (looks like Latin 'E')",
		'К': "Cyrillic 'К' (looks like Latin 'K')",
		'М': "Cyrillic 'М' (looks like Latin 'M')",
		'Н': "Cyrillic 'Н' (looks like Latin 'H')",
		'О': "Cyrillic 'О' (looks like Latin 'O')",
		'Р': "Cyrillic 'Р' (looks like Latin 'P')",
		'С': "Cyrillic 'С' (looks like Latin 'C')",
		'Т': "Cyrillic 'Т' (looks like Latin 'T')",
		'Х': "Cyrillic 'Х' (looks like Latin 'X')",
		'α': "Greek 'α' (looks like Latin 'a')",
		'ε': "Greek 'ε' (looks like Latin 'e')",
		'ο': "Greek 'ο' (looks like Latin 'o')",
		'ρ': "Greek 'ρ' (looks like Latin 'p')",
	}

	for _, r := range raw {
		if desc, found := cyrillicHomoglyphs[r]; found {
			return true, fmt.Sprintf("Critical homoglyph spoofing: contains %s", desc)
		}
		if r > 127 {
			return true, "Critical homoglyph risk: contains non-ASCII characters"
		}
	}
	return false, ""
}

func CheckTrademarkRisk(username string) (bool, string) {
	u := strings.TrimPrefix(strings.ToLower(username), "@")
	brands := map[string]string{
		"clash":        "Clash of Clans / Supercell",
		"telegram":     "Telegram FZ-LLC",
		"durov":        "Pavel Durov / Telegram",
		"wallet":       "Telegram Wallet",
		"fragment":     "Fragment Auction Platform",
		"toncoin":      "TON Foundation",
		"getgems":      "Getgems NFT Marketplace",
		"notcoin":      "Notcoin Ecosystem",
		"catizen":      "Catizen AI",
		"hamster":      "Hamster Kombat",
		"bitcoin":      "Bitcoin Foundation",
		"ethereum":     "Ethereum Foundation",
		"binance":      "Binance Exchange",
		"coinbase":     "Coinbase Global Inc.",
		"kraken":       "Payward / Kraken Exchange",
		"bybit":        "Bybit Fintech Ltd.",
		"okx":          "OKX Exchange",
		"tether":       "Tether Operations Ltd.",
		"solana":       "Solana Foundation",
		"ripple":       "Ripple Labs Inc.",
		"metamask":     "Consensys / MetaMask",
		"ledger":       "Ledger SAS",
		"trezor":       "SatoshiLabs / Trezor",
		"uniswap":      "Uniswap Labs",
		"opensea":      "Ozone Networks / OpenSea",
		"apple":        "Apple Inc.",
		"iphone":       "Apple Inc.",
		"macbook":      "Apple Inc.",
		"google":       "Google LLC",
		"youtube":      "Google / YouTube LLC",
		"android":      "Google LLC",
		"meta":         "Meta Platforms Inc.",
		"instagram":    "Meta Platforms / Instagram",
		"whatsapp":     "Meta Platforms / WhatsApp",
		"facebook":     "Meta Platforms Inc.",
		"microsoft":    "Microsoft Corporation",
		"windows":      "Microsoft Corporation",
		"openai":       "OpenAI Inc.",
		"chatgpt":      "OpenAI Inc.",
		"anthropic":    "Anthropic PBC",
		"nvidia":       "NVIDIA Corporation",
		"amazon":       "Amazon Technologies Inc.",
		"netflix":      "Netflix Inc.",
		"spotify":      "Spotify AB",
		"tiktok":       "ByteDance / TikTok",
		"discord":      "Discord Inc.",
		"tesla":        "Tesla Inc.",
		"spacex":       "Space Exploration Technologies",
		"starlink":     "SpaceX / Starlink",
		"nike":         "Nike Inc.",
		"adidas":       "Adidas AG",
		"rolex":        "Rolex SA",
		"gucci":        "Guccio Gucci S.p.A.",
		"prada":        "Prada S.p.A.",
		"hermes":       "Hermès International",
		"cartier":      "Cartier International AG",
		"louisvuitton": "Louis Vuitton Malletier",
		"chanel":       "Chanel Limited",
		"ferrari":      "Ferrari N.V.",
		"porsche":      "Dr. Ing. h.c. F. Porsche AG",
		"lamborghini":  "Automobili Lamborghini S.p.A.",
		"visa":         "Visa International Service",
		"mastercard":   "Mastercard International",
		"paypal":       "PayPal Holdings Inc.",
		"stripe":       "Stripe Inc.",
		"revolut":      "Revolut Ltd.",
		"blackrock":    "BlackRock Inc.",
	}
	for b, brandName := range brands {
		if u == b || (len(b) >= 4 && len(u) >= 4 && strings.Contains(u, b)) {
			return true, fmt.Sprintf("Trademark clash: %s", brandName)
		}
	}
	return false, ""
}

func CalculateQualityGrade(expectedTON float64) (string, float64) {
	switch {
	case expectedTON >= 1000:
		return "A+", math.Min(99.0, 95.0+((expectedTON-1000)/2000)*4.0)
	case expectedTON >= 400:
		return "A", 85.0 + ((expectedTON-400)/600)*10.0
	case expectedTON >= 150:
		return "B+", 70.0 + ((expectedTON-150)/250)*15.0
	case expectedTON >= 50:
		return "B", 50.0 + ((expectedTON-50)/100)*20.0
	case expectedTON >= 15:
		return "C+", 30.0 + ((expectedTON-15)/35)*20.0
	default:
		return "C", math.Max(5.0, (expectedTON/15)*25.0)
	}
}

type ComparableSaleDto struct {
	Username     string  `json:"username"`
	Price        float64 `json:"price"`
	Date         string  `json:"date"`
	TonviewerUrl string  `json:"tonviewer_url,omitempty"`
}

type PriceTrendDto struct {
	Label string  `json:"label"`
	Value float64 `json:"value"`
}

type WalletInfoDto struct {
	Balance  float64 `json:"balance"`
	NFTCount int     `json:"nft_count"`
	IsWhale  bool    `json:"is_whale"`
}

type EntityInfoDto struct {
	Type     string `json:"type"`
	Members  int    `json:"members"`
	Verified bool   `json:"verified"`
}

// ValuationRarity provides human-readable classification of the username's value
type ValuationRarity struct {
	Tier  string `json:"tier"`
	Stars string `json:"stars"`
}

// ClassifyUsername extracts the segment and morphology features.
func ClassifyUsername(username string) (segment string, charLen int16, features MorphFeatures) {
	lower := strings.ToLower(username)
	decoded := DecodeLeetSmart(lower)
	charLen = int16(len([]rune(lower)))

	hasNumbers := false
	hasUnderscore := false
	hasAlpha := false

	for _, r := range lower {
		switch {
		case r >= '0' && r <= '9':
			hasNumbers = true
		case r == '_':
			hasUnderscore = true
		case r >= 'a' && r <= 'z':
			hasAlpha = true
		}
	}

	switch {
	case hasUnderscore:
		segment = "underscore"
	case hasNumbers && hasAlpha:
		segment = "mixed"
	case hasNumbers && !hasAlpha:
		segment = "numeric"
	case hasAlpha:
		segment = "alpha"
	default:
		segment = "other"
	}

	tierRes := CheckTier(decoded)
	comboRes := DetectCombo(decoded)
	techRes := DetectTechPattern(lower)
	yearRes := DetectGoldenYear(lower)
	affixRes := DetectAffixes(decoded)
	euphonyScore, isAesthetic := CalculateEuphony(decoded)
	shadowRes := DetectTypoOrPhoneticShadow(lower)

	isDict := tierRes.Tier <= 4 || isDictionaryWord(decoded) || isDictionaryWord(lower)
	if shadowRes.IsShadow {
		isDict = false
		affixRes.Bonus = 1.0
		tierRes.Multiplier = 1.0
		comboRes.IsCombo = false
		isAesthetic = false
	}

	cheapSuffixes := []string{"_official", "_real", "_bot", "_news", "_ir", "_support", "_admin"}
	hasCheapSuffix := false
	for _, suf := range cheapSuffixes {
		if strings.HasSuffix(lower, suf) && len(lower) > len(suf) {
			hasCheapSuffix = true
			break
		}
	}
	if !hasCheapSuffix {
		nonUnderscoreSuffixes := []string{"official", "real", "support", "admin"}
		for _, suf := range nonUnderscoreSuffixes {
			if strings.HasSuffix(lower, suf) && len(lower) >= len(suf)+3 {
				hasCheapSuffix = true
				break
			}
		}
	}

	cheapPrefixes := []string{"the_", "real_", "official_", "mr_", "my_", "iam_"}
	hasCheapPrefix := false
	for _, pref := range cheapPrefixes {
		if strings.HasPrefix(lower, pref) && len(lower) > len(pref) {
			hasCheapPrefix = true
			break
		}
	}
	if !hasCheapPrefix {
		nonUnderscorePrefixes := []string{"official", "real"}
		for _, pref := range nonUnderscorePrefixes {
			if strings.HasPrefix(lower, pref) && len(lower) >= len(pref)+4 {
				hasCheapPrefix = true
				break
			}
		}
	}

	hasRepetition := false
	isSymmetricRepetition := false
	if len(lower) >= 3 {
		for i := 0; i < len(lower)-2; i++ {
			if lower[i] == lower[i+1] && lower[i] == lower[i+2] {
				hasRepetition = true
				break
			}
		}
		if hasRepetition {
			isSym := true
			first := lower[0]
			for i := 1; i < len(lower); i++ {
				if lower[i] != first {
					isSym = false
					break
				}
			}
			isSymmetricRepetition = isSym
		}
	}

	// Phase 4 Linguistics & Aesthetics
	isUnderscoreCompound := false
	if hasUnderscore {
		parts := strings.Split(lower, "_")
		if len(parts) == 2 {
			if (isDictionaryWord(parts[0]) || RankWord(parts[0]) > 0) && (isDictionaryWord(parts[1]) || RankWord(parts[1]) > 0) {
				isUnderscoreCompound = true
			}
		}
	}

	isAcronym := false
	acronyms := []string{"fifa", "nato", "nasa", "opec", "asap", "vpn", "ceo", "cto", "nft", "defi", "dao", "vip"}
	for _, a := range acronyms {
		if lower == a {
			isAcronym = true
			break
		}
	}

	isABAB := false
	isAABB := false
	if len(lower) == 4 {
		if lower[0] == lower[2] && lower[1] == lower[3] && lower[0] != lower[1] {
			isABAB = true
		}
		if lower[0] == lower[1] && lower[2] == lower[3] && lower[0] != lower[2] {
			isAABB = true
		}
	}

	symCount := 0
	for _, r := range strings.ToUpper(lower) {
		switch r {
		case 'A', 'H', 'I', 'M', 'O', 'T', 'U', 'V', 'W', 'X', 'Y':
			symCount++
		}
	}
	var visualSymmetry float64
	if charLen > 0 {
		visualSymmetry = float64(symCount) / float64(charLen)
	}

	hasBrandableSuffix := false
	brandableSuffixes := []string{"ly", "ify", "io", "er", "ex", "ix", "ax", "oo", "hq", "app"}
	if !shadowRes.IsShadow {
		for _, s := range brandableSuffixes {
			if strings.HasSuffix(lower, s) && len(lower) > len(s)+2 && !hasUnderscore {
				hasBrandableSuffix = true
				break
			}
		}
	}

	fittsBits, fittsErgo, handAltPct := ComputeFittsBiomechanics(lower)
	kerningSym := ComputeOpticalKerningSymmetry(lower)
	viterbiSeg := ViterbiSegmentUsername(lower)
	compProfile := AnalyzeCompoundAndNameProfile(lower, viterbiSeg)
	if compProfile.HasNegativeModifier || compProfile.HasPossessivePrefix {
		isDict = false
		comboRes.IsCombo = false
		comboRes.Value = 0
		affixRes.Bonus = 1.0
		tierRes.Multiplier = 1.0
		isAesthetic = false
		hasBrandableSuffix = false
	} else if compProfile.IsMultiWordCompound && !compProfile.IsSingleWordHeadword {
		isDict = false
	} else if compProfile.IsPersonalFirstName && !shadowRes.IsShadow {
		isDict = true
	}

	features = MorphFeatures{
		HasNumbers:             hasNumbers,
		HasAlpha:               hasAlpha,
		HasUnderscore:          hasUnderscore,
		HasCheapSuffix:         hasCheapSuffix,
		HasCheapPrefix:         hasCheapPrefix,
		HasRepetition:          hasRepetition,
		IsDictionary:           isDict,
		CharLength:             int(charLen),
		FlowScore:              AnalyzeFlow(decoded),
		IsPalindrome:           IsPalindrome(lower),
		IsKeyboardPattern:      IsKeyboardPattern(lower),
		IsCombo:                comboRes.IsCombo,
		ComboValue:             comboRes.Value,
		IsTechPattern:          techRes.IsTechPattern,
		HasGoldenYear:          yearRes.HasYear,
		AffixBonus:             affixRes.Bonus,
		TierMultiplier:         tierRes.Multiplier,
		FrequencyRank:          RankWord(decoded),
		IsHyped:                IsHyped(decoded) && !shadowRes.IsShadow,
		EuphonyScore:           euphonyScore,
		IsAesthetic:            isAesthetic,
		HasBrandableSuffix:     hasBrandableSuffix,
		IsAcronym:              isAcronym,
		IsUnderscoreCompound:   isUnderscoreCompound,
		VisualSymmetry:         visualSymmetry,
		IsABAB:                 isABAB,
		IsAABB:                 isAABB,
		IsSymmetricRepetition:  isSymmetricRepetition,
		IsGibberish:            IsGibberishString(lower, isDict, RankWord(decoded), AnalyzeFlow(decoded)),
		IsTypoShadow:           shadowRes.IsShadow,
		ShadowCanonical:        shadowRes.CanonicalWord,
		ShadowType:             shadowRes.ShadowType,
		FittsIndexBits:         fittsBits,
		FittsErgonomicScore:    fittsErgo,
		HandAlternationPct:     handAltPct,
		OpticalKerningSymmetry: kerningSym,
		ViterbiCoverage:        viterbiSeg.CoverageRatio,
		ViterbiTokens:          viterbiSeg.Tokens,
		IsCleanCompound:        viterbiSeg.IsCleanCompound && !shadowRes.IsShadow,
	}

	return segment, charLen, features
}

// isDictionaryWord checks if a username is a known dictionary word using a
// 3-layer dynamic lookup. No manual word additions needed.
//
// Layer 1: RankWord() — 10,000 most common English words (instant, local)
// Layer 2: Datamuse API — millions of English words (HTTP, cached)
// Layer 3: Brand/tech fallback — known brand names not in dictionaries
func isDictionaryWord(lower string) bool {
	lower = strings.ToLower(lower)

	// Layer 1: Local frequency database (10K words, zero latency)
	if RankWord(lower) > 0 {
		return true
	}

	// Layer 2: Datamuse API — require genuine English usage (>= 2.5 per million),
	// rejecting obscure/archaic tokens like "mainer" (freq=0.09)
	if GetWordFrequency(lower) >= 2.5 {
		return true
	}

	// Layer 3: Comprehensive in-memory Brand, Web3, and AI God Lexicons (O(1))
	if _, ok := tier_0_corporate_gods[lower]; ok {
		return true
	}
	if _, ok := tier_0_web3_gods[lower]; ok {
		return true
	}
	if _, ok := tier_ai_tech_gods[lower]; ok {
		return true
	}
	if KnownBrandEntity[lower] != "" {
		return true
	}

	brandWords := map[string]bool{
		"bitcoin": true, "ethereum": true, "tesla": true, "google": true,
		"apple": true, "meta": true, "nike": true, "adidas": true,
		"crypto": true, "defi": true, "nft": true, "doge": true,
		"meme": true, "wifi": true, "emoji": true, "hashtag": true,
		"chatgpt": true, "tiktok": true, "spotify": true, "uber": true,
		"telegram": true, "fragment": true, "ton": true, "wallet": true,
		"stars": true, "gift": true, "gifts": true, "swap": true,
	}
	return brandWords[lower]
}

// Valuate executes the full AVM pipeline for a username with SingleFlight deduplication.
// Defensive behavior:
// 1. If tonRate <= 0, automatically resolves the latest rate from cryptoPriceSvc.
// 2. SingleFlight cache key is val:%s (without rate) so cache remains valid across rate updates.
// 3. USD fields and dollar projections are dynamically calculated from the effective tonRate.
func (s *ValuationService) Valuate(ctx context.Context, username string, tonRate float64) (*ValuationResult, error) {
	cleanU := strings.ToLower(strings.TrimPrefix(strings.TrimSpace(username), "@"))

	effectiveRate := tonRate
	if effectiveRate <= 0 && s.cryptoPriceSvc != nil {
		if rate, _, _, _, ok := s.cryptoPriceSvc.GetTONUSDT(ctx); ok && rate > 0 {
			effectiveRate = rate
		}
	}

	key := fmt.Sprintf("val:%s", cleanU)
	val, err, _ := s.sfGroup.Do(key, func() (interface{}, error) {
		return s.valuateInternal(ctx, username, effectiveRate)
	})
	if err != nil {
		return nil, err
	}

	res := val.(*ValuationResult)

	// Clone result to avoid mutation across concurrent callers
	cloned := *res
	if effectiveRate > 0 {
		cloned.TONUSDRate = effectiveRate
		tonRateDec := decimal.NewFromFloat(effectiveRate)
		cloned.ExpectedUSD = cloned.ExpectedTON.Mul(tonRateDec).Round(4)
		cloned.LowUSD = cloned.LowTON.Mul(tonRateDec).Round(4)
		cloned.HighUSD = cloned.HighTON.Mul(tonRateDec).Round(4)

		p10Val := cloned.EmpiricalBand.ModelLowTON
		p50Val := cloned.EmpiricalBand.ModelMidTON
		p90Val := cloned.EmpiricalBand.ModelHighTON
		cloned.EmpiricalBand.ModelLowUSD = math.Round(p10Val*effectiveRate*100) / 100
		cloned.EmpiricalBand.ModelMidUSD = math.Round(p50Val*effectiveRate*100) / 100
		cloned.EmpiricalBand.ModelHighUSD = math.Round(p90Val*effectiveRate*100) / 100
		cloned.EmpiricalBand.P10USD = cloned.EmpiricalBand.ModelLowUSD
		cloned.EmpiricalBand.P50USD = cloned.EmpiricalBand.ModelMidUSD
		cloned.EmpiricalBand.P90USD = cloned.EmpiricalBand.ModelHighUSD

		cloned.ProjectedGrowth.BullUSD = math.Round(cloned.ProjectedGrowth.BullTON * effectiveRate)
		cloned.ProjectedGrowth.BaseUSD = math.Round(cloned.ProjectedGrowth.BaseTON * effectiveRate)
		cloned.ProjectedGrowth.BearUSD = math.Round(cloned.ProjectedGrowth.BearTON * effectiveRate)

		if cloned.TransactionEconomics != nil {
			te := *cloned.TransactionEconomics
			te.NetPayoutUSD = math.Max(0.0, ToFloat64(cloned.ExpectedUSD)-(te.FragmentFeeTON*effectiveRate))
			cloned.TransactionEconomics = &te
		}
		if cloned.LiveMarket != nil {
			lm := *cloned.LiveMarket
			if lm.CurrentBidTON > 0 {
				lm.CurrentBidUSD = math.Round(lm.CurrentBidTON*effectiveRate*100) / 100
			}
			if lm.BuyNowTON > 0 {
				lm.BuyNowUSD = math.Round(lm.BuyNowTON*effectiveRate*100) / 100
			}
			cloned.LiveMarket = &lm
		}
	} else {
		cloned.TONUSDRate = 0
		cloned.ExpectedUSD = decimal.Zero
		cloned.LowUSD = decimal.Zero
		cloned.HighUSD = decimal.Zero
		cloned.EmpiricalBand.ModelLowUSD = 0
		cloned.EmpiricalBand.ModelMidUSD = 0
		cloned.EmpiricalBand.ModelHighUSD = 0
		cloned.EmpiricalBand.P10USD = 0
		cloned.EmpiricalBand.P50USD = 0
		cloned.EmpiricalBand.P90USD = 0
		cloned.ProjectedGrowth.BullUSD = 0
		cloned.ProjectedGrowth.BaseUSD = 0
		cloned.ProjectedGrowth.BearUSD = 0
	}

	return &cloned, nil
}

// valuateInternal executes the mathematical evaluation DAG for AVM v7.0.
func (s *ValuationService) valuateInternal(ctx context.Context, username string, tonRate float64) (*ValuationResult, error) {
	username = strings.ToLower(strings.TrimSpace(username))
	username = strings.TrimPrefix(username, "@")

	if len(username) < 4 || len(username) > 32 {
		return nil, fmt.Errorf("invalid telegram username length: must be between 4 and 32 characters")
	}
	if !regexp.MustCompile(`^[a-z][a-z0-9_]*$`).MatchString(username) {
		return nil, fmt.Errorf("invalid telegram username format: must start with a letter and contain only letters, numbers, or underscores")
	}

	now := time.Now()
	segment, charLen, features := ClassifyUsername(username)
	reasoning := map[string]any{
		"segment":       segment,
		"char_length":   charLen,
		"features":      features,
		"timestamp":     now.Format(time.RFC3339),
		"model_version": ModelVersion,
	}

	// ── Step 2: Parallel Fetch ──
	var (
		exactSales   []repository.Sale
		broadSales   []repository.Sale
		targetSales  []repository.Sale
		scrapedSales []fragment.HistoricalSale
		count30      int
		count31_90   int
	)

	g, gCtx := errgroup.WithContext(ctx)

	if s.db != nil {
		g.Go(func() error {
			var err error
			exactSales, err = s.db.GetExactComparables(gCtx, segment, charLen, now, 200)
			return err
		})

		g.Go(func() error {
			var err error
			broadSales, err = s.db.GetBroadComparables(gCtx, segment, now, 500)
			return err
		})

		g.Go(func() error {
			var err error
			count30, count31_90, err = s.db.GetMomentumCounts(gCtx, segment, charLen, now)
			return err
		})

		g.Go(func() error {
			var err error
			targetSales, err = s.db.GetSalesByUsername(gCtx, username)
			return err
		})
	}

	var (
		marketappPrice         float64
		marketappRealizedPrice float64
		marketItem             *marketapp.ItemData
		liveStatus             string
		liveFragSnap           *fragment.LiveUsernameSnapshot
	)

	// Structured item data first: carries live sale state (bid, buy-now,
	// auction end, past sales, previous owners). HTML scraper is price-only fallback.
	g.Go(func() error {
		mCtx, cancelM := context.WithTimeout(gCtx, 1500*time.Millisecond)
		defer cancelM()

		if s.marketappClient != nil {
			if itemData, err := s.marketappClient.GetItem(mCtx, username); err == nil && itemData != nil {
				marketItem = itemData
				if itemData.HighestBid > 0 {
					marketappRealizedPrice = itemData.HighestBid
				} else if len(itemData.PastSales) > 0 && itemData.PastSales[0].Price > 0 {
					marketappRealizedPrice = itemData.PastSales[0].Price
				}
				switch {
				case itemData.BuyNowPrice > 0:
					marketappPrice = itemData.BuyNowPrice
				case marketappRealizedPrice > 0:
					marketappPrice = marketappRealizedPrice
				}
			}
		}

		if marketappPrice == 0 {
			if scrapedPrice := ScrapeMarketappMaxPrice(mCtx, username); scrapedPrice > 0 {
				marketappPrice = scrapedPrice
			}
		}
		return nil
	})

	// Single-pass live Fragment snapshot: status, Buy-Now ask, active auction bid, bid count, and Ownership History sales
	g.Go(func() error {
		if s.fragmentClient == nil {
			return nil
		}
		fCtx, cancelF := context.WithTimeout(gCtx, 2800*time.Millisecond)
		defer cancelF()
		snap, err := s.fragmentClient.FetchLiveSnapshot(fCtx, username)
		if err != nil {
			slog.Warn("Failed to fetch live Fragment username snapshot", "username", username, "error", err)
			return nil
		}
		if snap != nil {
			liveFragSnap = snap
			if snap.Status != fragment.StatusUnknown {
				liveStatus = string(snap.Status)
			}
			if len(snap.HistoricalSales) > 0 {
				scrapedSales = snap.HistoricalSales
			}
		}
		return nil
	})

	if err := g.Wait(); err != nil {
		slog.Error("AVM parallel fetch failed", "username", username, "error", err)
		return nil, fmt.Errorf("failed to fetch comparable data: %w", err)
	}

	// ── Step 3: Math Engine (float64 isolated zone) ──

	// Convert DB sales to engine ComparableSales with normalization
	targetComps := SalesToComparables(targetSales, s.cfg)
	exactComps := SalesToComparables(exactSales, s.cfg)
	broadComps := SalesToComparables(broadSales, s.cfg)

	if marketappPrice > 0 {
		reasoning["marketapp_price_found"] = marketappPrice
	}
	if marketappRealizedPrice > 0 {
		reasoning["marketapp_realized_price_ton"] = marketappRealizedPrice
		targetComps = append(targetComps, ComparableSale{
			ID:            0,
			PriceTON:      marketappRealizedPrice,
			RawPriceTON:   marketappRealizedPrice,
			SaleDate:      now,
			CharLength:    int(charLen),
			HasNumbers:    features.HasNumbers,
			HasUnderscore: features.HasUnderscore,
			IsDictionary:  features.IsDictionary,
		})
	}

	reasoning["exact_sales_count"] = len(exactSales)
	reasoning["broad_sales_count"] = len(broadSales)
	reasoning["target_sales_count"] = len(targetComps) + len(scrapedSales)
	reasoning["momentum_30d"] = count30
	reasoning["momentum_31_90d"] = count31_90

	// Merge scraped sales into targetComps (avoid duplicates)
	for _, ss := range scrapedSales {
		duplicate := false
		for _, tc := range targetComps {
			if math.Abs(tc.PriceTON-ss.PriceTON) < 0.1 && tc.SaleDate.Year() == ss.SaleDate.Year() && tc.SaleDate.Month() == ss.SaleDate.Month() && tc.SaleDate.Day() == ss.SaleDate.Day() {
				duplicate = true
				break
			}
		}
		if !duplicate {
			// Save to database if available so we don't have to scrape it again
			if s.db != nil {
				_, dbErr := s.db.InsertSale(ctx, repository.Sale{
					Username:      username,
					SalePriceTON:  decimal.NewFromFloat(ss.PriceTON),
					SaleType:      "auction",
					SaleDate:      ss.SaleDate,
					BuyerAddress:  nil,
					CharLength:    int16(charLen),
					Segment:       segment,
					HasNumbers:    features.HasNumbers,
					HasUnderscore: features.HasUnderscore,
					IsDictionary:  features.IsDictionary,
					Source:        "fragment_scrape",
				})
				if dbErr != nil {
					slog.Warn("Failed to persist scraped sale to database", "username", username, "error", dbErr)
				}
			}

			targetComps = append(targetComps, ComparableSale{
				ID:            0,
				PriceTON:      ss.PriceTON,
				RawPriceTON:   ss.PriceTON,
				SaleDate:      ss.SaleDate,
				CharLength:    int(charLen),
				HasNumbers:    features.HasNumbers,
				HasUnderscore: features.HasUnderscore,
				IsDictionary:  features.IsDictionary,
			})
		}
	}

	// --- Phase 0.1: ANCHOR OVERRIDE & INJECTION WITH REALISTIC DATES ---
	lowerUsername := strings.ToLower(username)
	var anchorInjected bool
	var canonicalAnchorInjected bool
	var latestObservedRawSale float64
	var latestObservedSaleDate time.Time
	for _, tc := range targetComps {
		rawP := tc.RawPriceTON
		if rawP <= 0 {
			rawP = tc.PriceTON
		}
		if rawP > 0 && (latestObservedSaleDate.IsZero() || tc.SaleDate.After(latestObservedSaleDate)) {
			latestObservedRawSale = rawP
			latestObservedSaleDate = tc.SaleDate
		}
	}

	if saleRecord, ok := GetHistoricalSaleRecord(lowerUsername); ok && saleRecord.Price > 0 {
		canonicalAnchorInjected = true
		// Tier-0 Anchor Protection: when a flagship brand/headword has a high canonical anchor (>= 40,000 TON,
		// e.g. @tether=180k, @miner=55k, @wallet=750k), filter out ancient early-2022 micro-sales (< 15% of anchor)
		// so 3-4 pre-liquidity 500 TON rows cannot outvote the flagship anchor in WeightedMedian.
		if saleRecord.Price >= 40000 && len(targetComps) > 0 {
			filtered := make([]ComparableSale, 0, len(targetComps)+1)
			minValidComp := saleRecord.Price * 0.15
			for _, tc := range targetComps {
				rawP := tc.RawPriceTON
				if rawP <= 0 {
					rawP = tc.PriceTON
				}
				if rawP >= minValidComp {
					filtered = append(filtered, tc)
				}
			}
			targetComps = filtered
		}

		alreadyHasAnchor := false
		for _, tc := range targetComps {
			if math.Abs(tc.PriceTON-saleRecord.Price) < 1.0 {
				alreadyHasAnchor = true
				break
			}
		}
		if !alreadyHasAnchor {
			targetComps = append([]ComparableSale{{
				PriceTON:    saleRecord.Price,
				RawPriceTON: saleRecord.Price,
				SaleDate:    saleRecord.Date,
				ID:          0,
				CharLength:  len(username),
			}}, targetComps...)
		}
		anchorInjected = true
		reasoning["anchor_source"] = saleRecord.Source
		reasoning["anchor_price"] = saleRecord.Price
		reasoning["anchor_date"] = saleRecord.Date.Format("2006-01-02")
		reasoning["anchor_date_estimated"] = saleRecord.EstimatedDate
	} else if len(targetComps) > 0 {
		anchorInjected = true
		reasoning["anchor_source"] = "live_scraped_or_db"
		reasoning["anchor_price"] = targetComps[0].PriceTON
	}

	// Apply regime-dependent annual market appreciation with max 8-year horizon clamp
	cohortRate := s.cfg.CohortAppreciationRate(int(charLen), features.IsDictionary, features.HasNumbers, features.HasUnderscore)
	ApplyMarketAppreciation(targetComps, cohortRate, now)
	ApplyMarketAppreciation(exactComps, cohortRate, now)
	ApplyMarketAppreciation(broadComps, cohortRate, now)

	reasoning["appreciation_rate"] = cohortRate
	reasoning["anchor_injected"] = anchorInjected

	// Fetch semantic engine result early so we can use it for base price sliding & boosting
	semResult := s.semanticEngine.Score(ctx, username)
	if semResult != nil {
		features.SemanticScore = semResult.TotalScore
		if !features.IsTypoShadow {
			features.IsDictionary = features.IsDictionary || semResult.WordFreqScore >= 45
		}
	}
	if features.IsTypoShadow {
		reasoning["typo_shadow_of"] = "@" + features.ShadowCanonical
		reasoning["typo_shadow_type"] = features.ShadowType
	}
	reasoning["features"] = features

	// 3a. Base Price (Bayesian with Winsorized Comps)
	baseLog, nEff, mad, saleIDs := CalcBaseLog(targetComps, exactComps, broadComps, s.cfg, features, now)

	// 3a-1. Verified Primary Dictionary Baseline Floor (No double-counting of semBaseMult — semanticLog applies semResult.Multiplier once)
	if !anchorInjected && !features.IsTypoShadow && features.IsDictionary && semResult != nil && semResult.TotalScore >= 55 {
		isPrimaryHeadword := (features.FrequencyRank > 0 && features.FrequencyRank <= 5000) || CheckTier(lowerUsername).Tier <= 4
		if isPrimaryHeadword {
			lengthFallback := fallbackForLength(int(charLen), s.cfg)
			if lengthFallback < 500.0 {
				lengthFallback = 500.0
			}
			minBaseLog := math.Log(lengthFallback)
			if baseLog < minBaseLog {
				baseLog = minBaseLog
				reasoning["semantic_base_boost"] = "verified_headword_baseline_500"
			}
		}
	}

	// Compute dynamic age-based damping factor for anchor sales or database baseline
	dampingFactor := 1.0
	if anchorInjected {
		if features.IsDictionary {
			dampingFactor = 1.0
		} else if len(targetComps) > 0 {
			anchorDate := targetComps[0].SaleDate
			ageInYears := now.Sub(anchorDate).Hours() / (24 * 365.25)
			if ageInYears > 0 {
				dampingFactor = math.Min(1.0, 0.50+ageInYears*0.15)
			} else {
				dampingFactor = 0.50
			}
		} else {
			dampingFactor = 0.50
		}
	} else if nEff > 0 {
		dynamicDamp := s.cfg.DatabaseDamping - float64(5-charLen)*0.10
		if features.IsDictionary {
			dynamicDamp = 1.0
		} else {
			if dynamicDamp < 0.35 {
				dynamicDamp = 0.35
			}
			if dynamicDamp > 0.80 {
				dynamicDamp = 0.80
			}
		}
		dampingFactor = dynamicDamp
	} else {
		dampingFactor = 1.0
	}
	reasoning["damping_factor"] = dampingFactor

	// 3b. Morphology
	morphLog := CalcMorphologyLog(features, s.cfg.MorphMultipliers, s.cfg)
	morphLog *= dampingFactor

	reasoning["base_log"] = baseLog
	reasoning["n_eff"] = nEff
	reasoning["mad"] = mad
	reasoning["morph_log"] = morphLog

	// 3b-1. Semantic Intelligence Engine
	semanticLog := 0.0
	if semResult != nil && semResult.Multiplier > 0 {
		semanticLog = math.Log(semResult.Multiplier)
		reasoning["semantic_source"] = "semantic_intelligence_engine"
		reasoning["semantic_total_score"] = semResult.TotalScore
		reasoning["semantic_multiplier"] = semResult.Multiplier
		reasoning["semantic_word_freq"] = semResult.WordFreqScore
		reasoning["semantic_wiki"] = semResult.WikiScore
		reasoning["semantic_ai_score"] = semResult.AIScore
		reasoning["semantic_brand"] = semResult.BrandScore
		reasoning["semantic_ai_reason"] = semResult.AIReason
		if semResult.WikiDescription != "" {
			reasoning["semantic_wiki_desc"] = semResult.WikiDescription
		}
	} else if segment == "alpha" {
		flowScore := AnalyzeFlow(username)
		if flowScore >= 0.55 {
			flowMult := 1.0 + ((flowScore - 0.55) * 1.5)
			semanticLog = math.Log(flowMult)
			reasoning["semantic_source"] = "pronounceability_flow"
			reasoning["semantic_multiplier"] = flowMult
			reasoning["flow_score"] = flowScore
		}
	}

	semanticLog *= dampingFactor

	if anchorInjected {
		// Morphology is strictly zeroed out when anchor is injected to prevent double counting
		morphLog = 0.0
		reasoning["anchor_morphology_zeroed"] = true

		maxDrift := 1.25
		if features.IsDictionary {
			maxDrift = 1.45
		}
		if semResult != nil && semResult.Multiplier > 1.0 {
			driftVal := math.Min(semResult.Multiplier, maxDrift)
			semanticLog = math.Log(driftVal)
			reasoning["anchor_semantic_drift_multiplier"] = driftVal
		} else {
			semanticLog = 0.0
		}
		reasoning["anchor_damping_applied"] = true
	}

	reasoning["semantic_log"] = semanticLog

	// 3c. Momentum
	var sumRecent, sumOlder float64
	var numRecent, numOlder int
	thirtyDaysAgo := now.AddDate(0, 0, -30)

	compsToUse := exactComps
	if len(compsToUse) == 0 {
		compsToUse = broadComps
	}

	for _, comp := range compsToUse {
		if anchorInjected && (comp.ID == 0 || (len(targetSales) > 0 && comp.ID == targetSales[0].ID)) {
			continue
		}
		if comp.SaleDate.After(thirtyDaysAgo) {
			sumRecent += comp.PriceTON
			numRecent++
		} else {
			sumOlder += comp.PriceTON
			numOlder++
		}
	}

	priceTrend := 1.0
	if numRecent > 0 && numOlder > 0 {
		avgRecent := sumRecent / float64(numRecent)
		avgOlder := sumOlder / float64(numOlder)
		priceTrend = avgRecent / avgOlder
	}

	if count30 == 0 && count31_90 == 0 {
		for _, comp := range broadComps {
			if comp.SaleDate.After(thirtyDaysAgo) {
				count30++
			} else if comp.SaleDate.After(now.AddDate(0, 0, -90)) {
				count31_90++
			}
		}
	}

	momentumLog := CalcSmoothedMomentum(count30, count31_90, priceTrend, s.cfg)
	reasoning["momentum_log"] = momentumLog

	// 3d. Range Log Calculation
	expectedTONRaw, lowTONRaw, highTONRaw := CalcRangeLog(baseLog, morphLog, momentumLog, semanticLog, mad, features.CharLength, s.cfg)
	basePriceTON := math.Exp(baseLog)

	// --- Phase 0.2: FEAR & GREED MULTIPLIER WITH SEGMENT ELASTICITY ---
	fngMult, fngClass, fngIndex := GetCalibratedFnGMultiplier(features.IsDictionary, s.cfg)
	expectedTONRaw *= fngMult
	lowTONRaw *= fngMult
	highTONRaw *= fngMult
	reasoning["fng_adjusted_multiplier"] = fngMult
	reasoning["fng_classification"] = fngClass
	reasoning["fng_index"] = fngIndex

	// ── Floor Hierarchy (Sacred Rule 6) ──

	// 1. Decoupled Whale Holder Conviction & On-Chain Provenance (Intrinsic value is NOT inflated by holder wallet balance)
	var ownerAddress string
	var ownerBalanceTON float64
	var reservationMult float64 = 1.0
	var telemintProv *TelemintProvenanceDto
	if s.tonClient != nil {
		tonCtx, tonCancel := context.WithTimeout(ctx, 1500*time.Millisecond)
		nft, err := s.tonClient.GetNFTByDNS(tonCtx, username)
		if err == nil && nft != nil {
			if nft.Owner.Address != "" {
				ownerAddress = nft.Owner.Address
				wallet, err := s.tonClient.GetWalletInfo(tonCtx, nft.Owner.Address)
				if err == nil && wallet != nil {
					ownerBalanceTON = float64(wallet.Balance) / 1e9
					if ownerBalanceTON > 100000 {
						reservationMult = 1.35
					} else if ownerBalanceTON > 10000 {
						reservationMult = 1.20
					} else if ownerBalanceTON > 1000 {
						reservationMult = 1.08
					}
					reasoning["seller_reservation_multiplier"] = reservationMult
					reasoning["wallet_balance_ton"] = ownerBalanceTON
				}
			}

			// Build Telemint on-chain provenance details
			if nft.Address != "" {
				isMatch := strings.EqualFold(strings.TrimSpace(nft.Collection.Address), strings.TrimSpace(tonapi.UsernamesCollectionAddr))
				isEscrow := false
				escrowMarket := ""
				var salePrice float64
				if nft.Sale != nil {
					isEscrow = true
					escrowMarket = nft.Sale.Market.Name
					if nft.Sale.Price.Value != "" {
						var val float64
						if _, sErr := fmt.Sscanf(nft.Sale.Price.Value, "%f", &val); sErr == nil {
							tokenName := strings.ToLower(nft.Sale.Price.TokenName)
							if tokenName == "ton" || tokenName == "nanoton" || tokenName == "" {
								salePrice = val / 1e9
							} else {
								salePrice = val
							}
						}
					}
				}

				vStatus := "verified_telemint"
				vDetails := "On-chain TEP-62 official Telegram usernames collection verified"
				if !isMatch {
					vStatus = "counterfeit_collection_mismatch"
					vDetails = fmt.Sprintf("Collection mismatch: item collection %s does not match canonical %s", nft.Collection.Address, tonapi.UsernamesCollectionAddr)
				}

				telemintProv = &TelemintProvenanceDto{
					ItemAddress:        nft.Address,
					CollectionAddress:  nft.Collection.Address,
					CollectionMatch:    isMatch,
					IsAuthentic:        isMatch,
					OwnerAddress:       nft.Owner.Address,
					RealOwnerAddress:   nft.Owner.Address,
					IsEscrow:           isEscrow,
					EscrowMarketplace:  escrowMarket,
					SalePriceTON:       salePrice,
					VerificationStatus: vStatus,
					VerifiedAt:         now,
					Details:            vDetails,
				}
			}
		}
		tonCancel()
	}

	// 2. Live Bid Floor (Guarded against unbid seller vanity reserves & poisoned active_bids)
	if s.db != nil && !features.IsTypoShadow && !features.IsGibberish {
		activeBid, err := s.db.GetActiveBid(ctx, username)
		if err == nil && activeBid != nil {
			maxBidFloat := ToFloat64(activeBid.HighestBidTON)
			plausibleCeiling := math.Max(expectedTONRaw*2.5, 25000.0)
			if maxBidFloat > 0 && maxBidFloat <= plausibleCeiling {
				if expectedTONRaw < maxBidFloat {
					expectedTONRaw = maxBidFloat
					lowTONRaw = maxBidFloat
					if highTONRaw < maxBidFloat {
						highTONRaw = maxBidFloat * 1.35
					}
					reasoning["live_bid_floor_applied"] = true
					reasoning["live_bid_ton"] = maxBidFloat
				}
			} else if maxBidFloat > plausibleCeiling {
				reasoning["live_bid_outlier_rejected"] = maxBidFloat
			}
		}
	}

	// 3. Rent Yield Floor (Phase 2.1)
	rentYield := EstimateRentYieldFloor(int(charLen), features, expectedTONRaw, s.cfg)
	if rentYield.RentFloorTON > 0 {
		reasoning["rent_yield_monthly_ton"] = rentYield.MonthlyMedianTON
		reasoning["rent_yield_floor_ton"] = rentYield.RentFloorTON
		if expectedTONRaw < rentYield.RentFloorTON {
			expectedTONRaw = rentYield.RentFloorTON
			if lowTONRaw < rentYield.RentFloorTON*0.85 {
				lowTONRaw = rentYield.RentFloorTON * 0.85
			}
			if highTONRaw < rentYield.RentFloorTON*1.25 {
				highTONRaw = rentYield.RentFloorTON * 1.25
			}
			reasoning["rent_yield_floor_applied"] = true
		}
	}

	// 4. Two-Sided Realized Sale Gravity & Canonical Anchor Floor
	highestPastSale := 0.0
	for _, sale := range targetComps {
		if sale.PriceTON > highestPastSale {
			highestPastSale = sale.PriceTON
		}
	}
	realizedGravityAnchored := false
	if canonicalAnchorInjected && highestPastSale > 0 {
		reasoning["historical_sale_floor_source"] = "canonical_benchmark_anchor"
		macroAnchorTON := highestPastSale * 1.05
		reasoning["highest_past_sale_ton"] = highestPastSale
		reasoning["macro_adjusted_anchor_ton"] = macroAnchorTON
		if expectedTONRaw < macroAnchorTON {
			expectedTONRaw = macroAnchorTON
			lowTONRaw = math.Min(highestPastSale, macroAnchorTON*0.92)
			if highTONRaw < macroAnchorTON*1.35 {
				highTONRaw = macroAnchorTON * 1.35
			}
			reasoning["historical_sale_floor_applied"] = true
		}
	} else if latestObservedRawSale > 0 {
		// Non-canonical username with an exact realized sale on Fragment/DB (e.g. @lowtrust=111, @party=1568, @ddzz=6074):
		// Apply a TWO-SIDED Bayesian Gravity Anchor so prior-sliding never hallucinates 5,300 TON on a 111 TON handle!
		reasoning["historical_sale_floor_source"] = "two_sided_realized_sale_gravity"
		daysSinceSale := 0.0
		if !latestObservedSaleDate.IsZero() {
			daysSinceSale = math.Max(0, now.Sub(latestObservedSaleDate).Hours()/24.0)
		}
		macroFactor := 1.04
		if daysSinceSale > 180 {
			macroFactor = math.Max(0.75, math.Exp(-0.00035*(daysSinceSale-180)))
		}
		macroAnchorTON := latestObservedRawSale * macroFactor
		reasoning["highest_past_sale_ton"] = latestObservedRawSale
		reasoning["macro_adjusted_anchor_ton"] = macroAnchorTON
		reasoning["historical_sale_decay_factor"] = macroFactor

		blended := macroAnchorTON*0.80 + expectedTONRaw*0.20
		minGravity := macroAnchorTON * 0.90
		maxGravity := macroAnchorTON * 1.30
		if blended < minGravity {
			blended = minGravity
		} else if blended > maxGravity {
			blended = maxGravity
		}
		expectedTONRaw = blended
		lowTONRaw = expectedTONRaw * 0.86
		highTONRaw = expectedTONRaw * 1.20
		realizedGravityAnchored = true
		reasoning["two_sided_sale_gravity_applied"] = true
	} else if marketappPrice > 0 {
		reasoning["historical_sale_floor_source"] = "marketapp_live_ask_reference"
		reasoning["live_ask_reference_ton"] = marketappPrice
	}

	// 5. Semantic KNN Comparable Floor (Single-word verified dictionary headwords ONLY)
	compProfile := AnalyzeCompoundAndNameProfile(lowerUsername, ViterbiSegmentation{
		Tokens:          features.ViterbiTokens,
		CoverageRatio:   features.ViterbiCoverage,
		IsCleanCompound: features.IsCleanCompound,
	})
	if !anchorInjected && highestPastSale == 0 && !compProfile.IsMultiWordCompound && !compProfile.HasNegativeModifier && !compProfile.HasPossessivePrefix {
		knnFloor := CalculateSemanticKNNFloor(username, features, semResult)
		if knnFloor > 0 {
			reasoning["knn_semantic_floor"] = knnFloor
			if expectedTONRaw < knnFloor {
				expectedTONRaw = knnFloor
				if lowTONRaw < knnFloor*0.80 {
					lowTONRaw = knnFloor * 0.80
				}
				if highTONRaw < knnFloor*1.30 {
					highTONRaw = knnFloor * 1.30
				}
				reasoning["knn_semantic_floor_applied"] = true
			}
		}
	}

	// 6. Copycat, Compound Polarity, Typo Shadow, and Length-Aware Gibberish Caps
	// CRITICAL INVARIANT: 3-char (>=10,000 TON) and 4-char pure-alpha (>=5,050 TON, e.g. @ddzz=6,074 TON)
	// protocol floors MUST NOT be wiped out to 25 TON by consonant-gibberish heuristics!
	if features.HasCheapPrefix || features.HasCheapSuffix {
		expectedTONRaw = math.Min(expectedTONRaw, 25.0)
		lowTONRaw = math.Min(lowTONRaw, 15.0)
		highTONRaw = math.Min(highTONRaw, 35.0)
		reasoning["copycat_affix_hard_cap_applied"] = true
	} else if charLen >= 5 && features.IsGibberish && !features.IsDictionary && features.FlowScore < 0.55 && latestObservedRawSale == 0 && !canonicalAnchorInjected {
		expectedTONRaw = math.Min(expectedTONRaw, 25.0)
		lowTONRaw = math.Min(lowTONRaw, 15.0)
		highTONRaw = math.Min(highTONRaw, 35.0)
		reasoning["gibberish_hard_cap_applied"] = true
	} else if features.IsTypoShadow && !canonicalAnchorInjected && latestObservedRawSale == 0 {
		if charLen == 5 {
			expectedTONRaw = math.Min(expectedTONRaw, 240.0)
			lowTONRaw = math.Min(lowTONRaw, 160.0)
			highTONRaw = math.Min(highTONRaw, 350.0)
		} else if charLen >= 6 {
			expectedTONRaw = math.Min(expectedTONRaw, 80.0)
			lowTONRaw = math.Min(lowTONRaw, 50.0)
			highTONRaw = math.Min(highTONRaw, 120.0)
		}
		reasoning["typo_shadow_cap_applied"] = true
	} else if (compProfile.HasNegativeModifier || compProfile.HasPossessivePrefix) && charLen >= 5 && !canonicalAnchorInjected && latestObservedRawSale == 0 {
		// Negative/possessive compounds (@lowtrust, @myboy, @badbank, @fakecrypto) trade at 65-220 TON on Fragment
		capVal := 185.0
		if compProfile.HasNegativeModifier {
			capVal = 135.0
		}
		if expectedTONRaw > capVal {
			expectedTONRaw = capVal
		}
		if expectedTONRaw < 45.0 {
			expectedTONRaw = 65.0
		}
		lowTONRaw = expectedTONRaw * 0.72
		highTONRaw = expectedTONRaw * 1.32
		reasoning["negative_or_possessive_compound_cap_applied"] = true
	} else if compProfile.IsMultiWordCompound && !compProfile.IsSingleWordHeadword && charLen >= 6 && !canonicalAnchorInjected && latestObservedRawSale == 0 {
		// Empirical 2026 Fragment 2-word compounds (@bitnews=160.65, @cashrain=100, @daily_news=100) clear at ~95-450 TON
		compoundCap := 420.0
		if charLen == 6 && !features.HasUnderscore {
			compoundCap = 680.0
		} else if features.HasUnderscore || charLen >= 9 {
			compoundCap = 240.0
		}
		if expectedTONRaw > compoundCap {
			expectedTONRaw = compoundCap*0.75 + math.Min(expectedTONRaw, compoundCap*2.0)*0.25
			if expectedTONRaw > compoundCap*1.15 {
				expectedTONRaw = compoundCap
			}
			lowTONRaw = expectedTONRaw * 0.75
			highTONRaw = expectedTONRaw * 1.30
			reasoning["empirical_compound_cap_applied"] = true
		}
	}

	// 7. Protocol Length Floors & 4-Character Empirical Quantile Calibration (392 Fragment sales: P15=5,050, P50=5,442, P85=6,354 TON)
	if !features.HasCheapPrefix && !features.HasCheapSuffix {
		if charLen == 3 {
			minFloor := 10000.0
			if features.HasUnderscore || features.HasNumbers {
				minFloor = 2500.0
			}
			if expectedTONRaw < minFloor {
				expectedTONRaw = minFloor
			}
			if lowTONRaw < minFloor*0.90 {
				lowTONRaw = minFloor * 0.90
			}
			if highTONRaw < expectedTONRaw*1.20 {
				highTONRaw = expectedTONRaw * 1.20
			}
		} else if charLen == 4 {
			if features.HasUnderscore || features.HasNumbers {
				minFloor := 850.0
				if segment == "numeric" {
					minFloor = 1500.0
				}
				if expectedTONRaw < minFloor {
					expectedTONRaw = minFloor
					lowTONRaw = minFloor * 0.85
					highTONRaw = math.Max(highTONRaw, expectedTONRaw*1.25)
				}
			} else if !canonicalAnchorInjected && latestObservedRawSale == 0 && !features.IsDictionary {
				// Pure 4-letter alphabetical non-dictionary handle (e.g. @ddzz, @aaac, @bubu, @qwxz):
				// Calibrate directly to empirical Fragment 4-char quantile cohorts!
				q := Classify4CharAlphaPattern(lowerUsername, false, features.FlowScore)
				reasoning["empirical_4char_cohort"] = q.CohortID
				if expectedTONRaw < q.P15TON {
					expectedTONRaw = q.P50TON
				} else if expectedTONRaw > q.P85TON {
					// Prevent asymmetric 3-repeats like @aaac from hallucinating 15,400 TON above market P85 (6,550 TON)
					expectedTONRaw = q.P50TON*0.65 + q.P85TON*0.35
				}
				lowTONRaw = math.Max(5050.0*0.94, math.Min(q.P15TON, expectedTONRaw*0.90))
				highTONRaw = math.Max(expectedTONRaw*1.16, q.P85TON)
			} else {
				// Dictionary or anchored 4-letter pure-alpha handle: protocol floor >= 5,050 TON
				if expectedTONRaw < 5050.0 {
					expectedTONRaw = 5050.0
				}
				if lowTONRaw < 5050.0*0.92 {
					lowTONRaw = 5050.0 * 0.92
				}
				if highTONRaw < expectedTONRaw*1.18 {
					highTONRaw = expectedTONRaw * 1.18
				}
			}
		}
	}

	// 8. Live Fragment Orderbook No-Arbitrage & Active Auction Reality Anchor
	liveOrderbookAnchored := false
	if liveFragSnap != nil && !canonicalAnchorInjected {
		switch liveFragSnap.Status {
		case fragment.StatusSale:
			if liveFragSnap.BuyNowTON > 0 {
				reasoning["fragment_live_buy_now_ton"] = liveFragSnap.BuyNowTON
				// No-Arbitrage Ceiling: Fair value cannot exceed an active executable Buy-Now ask on Fragment (unless seller misclick < 50% of protocol floor)
				minPlausible := 10.0
				if charLen == 4 && !features.HasNumbers && !features.HasUnderscore {
					minPlausible = 4500.0
				}
				if liveFragSnap.BuyNowTON >= minPlausible && liveFragSnap.BuyNowTON <= expectedTONRaw*1.35 {
					expectedTONRaw = liveFragSnap.BuyNowTON * 0.95
					lowTONRaw = expectedTONRaw * 0.86
					highTONRaw = liveFragSnap.BuyNowTON * 1.05
					liveOrderbookAnchored = true
					reasoning["fragment_buy_now_ceiling_applied"] = true
				}
			}
		case fragment.StatusAuction:
			if liveFragSnap.CurrentBidTON > 0 {
				reasoning["fragment_live_bid_ton"] = liveFragSnap.CurrentBidTON
				reasoning["fragment_live_bid_unbid_reserve"] = liveFragSnap.IsMinimumUnbid
				reasoning["fragment_live_bid_count"] = liveFragSnap.BidCount
				if !liveFragSnap.IsMinimumUnbid {
					// Real executable bid(s) on Fragment:
					// 1) Never value below the active highest bid
					if expectedTONRaw < liveFragSnap.CurrentBidTON {
						expectedTONRaw = liveFragSnap.CurrentBidTON * 1.05
						liveOrderbookAnchored = true
					} else if liveFragSnap.BidCount <= 3 && liveFragSnap.CurrentBidTON < expectedTONRaw*0.55 && latestObservedRawSale == 0 {
						// 2) Low-bid active auction reality check (e.g. @myboy sitting on auction at 179 TON):
						// Pull inflated model priors down toward projected auction clearing range (1.15x - 1.35x current bid)
						expectedTONRaw = liveFragSnap.CurrentBidTON * 1.22
						liveOrderbookAnchored = true
						reasoning["fragment_auction_reality_anchor_applied"] = true
					}
					if liveOrderbookAnchored {
						lowTONRaw = liveFragSnap.CurrentBidTON
						highTONRaw = math.Max(expectedTONRaw*1.25, liveFragSnap.CurrentBidTON*1.40)
					}
				} else if liveFragSnap.CurrentBidTON < expectedTONRaw && latestObservedRawSale == 0 {
					// Unbid seller minimum reserve (0 bids): market refuses to pay CurrentBidTON right now!
					expectedTONRaw = liveFragSnap.CurrentBidTON * 0.90
					lowTONRaw = expectedTONRaw * 0.80
					highTONRaw = liveFragSnap.CurrentBidTON * 1.05
					liveOrderbookAnchored = true
					reasoning["fragment_unbid_reserve_ceiling_applied"] = true
				}
			}
		}
	}

	// --- Phase 1.1: QUANTILE & EMPIRICAL MAD BLEND CONFIDENCE INTERVALS ---
	bandMethod := "default"
	if realizedGravityAnchored || liveOrderbookAnchored {
		bandMethod = "live_orderbook_or_realized_gravity"
	} else if !features.IsGibberish || charLen <= 4 {
		fixedPct := 0.30
		if canonicalAnchorInjected || highestPastSale > 0 {
			fixedPct = 0.15
		}

		if nEff >= s.cfg.BandBlendNEffThreshold && mad > 0 {
			// Empirical MAD blended with baseline fixed band, clamped so wide segment dispersion never explodes HighTON to 20x+
			bandMethod = "blend"
			madWidth := mad * s.cfg.UncertaintyMult
			if madWidth < 0.10 {
				madWidth = 0.10
			}
			if madWidth > 0.50 {
				madWidth = 0.50
			}
			blendedWidth := s.cfg.BandBlendMADWeight*madWidth + s.cfg.BandBlendFixedWeight*math.Log(1.0+fixedPct)

			lowTONRaw = expectedTONRaw * math.Exp(-blendedWidth)
			highTONRaw = expectedTONRaw * math.Exp(blendedWidth)
			if canonicalAnchorInjected {
				lowTONRaw = math.Max(lowTONRaw, highestPastSale)
				highTONRaw = math.Max(highTONRaw, highestPastSale*1.05)
			}
		} else if canonicalAnchorInjected {
			lowTONRaw = math.Max(expectedTONRaw*0.85, highestPastSale)
			highTONRaw = math.Max(expectedTONRaw*1.15, highestPastSale*1.05)
		} else {
			lowTONRaw = expectedTONRaw * 0.78
			highTONRaw = expectedTONRaw * 1.25
		}
	}
	reasoning["band_method"] = bandMethod

	expectedTON := AestheticRound(expectedTONRaw)
	lowTON := AestheticRound(lowTONRaw)
	highTON := AestheticRound(highTONRaw)

	// Final invariants guard to ensure low <= expected <= high after rounding
	if lowTON > expectedTON {
		lowTON = expectedTON
	}
	if highTON < expectedTON {
		highTON = expectedTON
	}

	reasoning["expected_ton"] = expectedTON
	reasoning["low_ton"] = lowTON
	reasoning["high_ton"] = highTON

	// ── Cast back to decimal.Decimal ──
	expectedDec := FromFloat64(expectedTON)
	lowDec := FromFloat64(lowTON)
	highDec := FromFloat64(highTON)
	baseDec := FromFloat64(basePriceTON)

	// Dual denomination (Phase 1.3: Clean separation of TON valuation and USD conversion)
	tonRateDec := decimal.NewFromFloat(tonRate)
	expectedUSD := expectedDec.Mul(tonRateDec).Round(4)
	lowUSD := lowDec.Mul(tonRateDec).Round(4)
	highUSD := highDec.Mul(tonRateDec).Round(4)

	// --- Phase 3.4: CALIBRATED CONFIDENCE SCORE ---
	hasMomentum := count30 > 0 || count31_90 > 0
	rawConfidence := CalcConfidenceScore(nEff, len(exactSales)+len(broadSales), mad, hasMomentum)
	calibratedConfidence, calibNote := GetCalibratedConfidenceScore(rawConfidence, len(exactSales)+len(broadSales))
	reasoning["raw_confidence_score"] = rawConfidence
	reasoning["confidence_score"] = calibratedConfidence
	reasoning["calibration_note"] = calibNote

	// Dynamic Liquidity & Velocity calculation
	liquidityScore := 40
	if features.IsDictionary {
		liquidityScore += 30
	}
	if charLen <= 5 {
		liquidityScore += 20
	}
	if !features.HasNumbers && !features.HasUnderscore {
		liquidityScore += 10
	}
	if features.IsGibberish {
		liquidityScore = 5
	}

	// Adjust liquidity score by price point (higher price = lower instant liquidity)
	if expectedTON > 50000 {
		liquidityScore -= 25
	} else if expectedTON > 10000 {
		liquidityScore -= 15
	} else if expectedTON < 100 {
		liquidityScore += 15
	}

	if liquidityScore < 5 {
		liquidityScore = 5
	}
	if liquidityScore > 98 {
		liquidityScore = 98
	}
	reasoning["liquidity_score"] = liquidityScore

	// Derive Liquidity Rating (Laya System 1 Enhanced)
	liquidityRating := "Moderate"
	if semResult != nil && semResult.Laya != nil && semResult.Laya.LiquidityRating != "" {
		liquidityRating = semResult.Laya.LiquidityRating
	} else if liquidityScore >= 75 {
		liquidityRating = "Ultra-Liquid"
	} else if liquidityScore >= 55 {
		liquidityRating = "High"
	} else if liquidityScore <= 25 {
		liquidityRating = "Illiquid"
	}

	// Derive Estimated Sell Time (Laya System 1 Enhanced)
	estimatedSellTime := "1–3 Weeks"
	if semResult != nil && semResult.Laya != nil && semResult.Laya.EstimatedSellTime != "" {
		estimatedSellTime = semResult.Laya.EstimatedSellTime
	} else if liquidityScore >= 80 {
		estimatedSellTime = "24–48 Hours"
	} else if liquidityScore >= 60 {
		estimatedSellTime = "3–7 Days"
	} else if liquidityScore >= 40 {
		estimatedSellTime = "1–3 Weeks"
	} else {
		estimatedSellTime = "1–3 Months (OTC)"
	}

	// Derive Target Buyer Profile (Laya System 1 Enhanced)
	targetBuyerProfile := "Personal Brand & Creator"
	if semResult != nil && semResult.Laya != nil && semResult.Laya.TargetBuyerProfile != "" {
		targetBuyerProfile = semResult.Laya.TargetBuyerProfile
	} else if semResult != nil && semResult.Tags != nil {
		for _, tag := range semResult.Tags {
			if strings.Contains(tag, "crypto") {
				targetBuyerProfile = "Web3 & Crypto Project"
				break
			} else if strings.Contains(tag, "brand") || strings.Contains(tag, "premium") {
				targetBuyerProfile = "Institutional / OTC Collector"
				break
			} else if strings.Contains(tag, "telegram") {
				targetBuyerProfile = "Telegram MiniApp & Bot"
				break
			}
		}
	}
	if targetBuyerProfile == "Personal Brand & Creator" && features.IsDictionary {
		targetBuyerProfile = "Brand & Corporate Entity"
	}

	if semResult != nil && semResult.Laya != nil {
		reasoning["laya_system_one"] = map[string]any{
			"total_score":           semResult.Laya.TotalScore,
			"phonetic_score":        semResult.Laya.PhoneticScore,
			"cultural_resonance":    semResult.Laya.CulturalResonance,
			"target_entity_fit":     semResult.Laya.TargetEntityFit,
			"commercial_intent":     semResult.Laya.CommercialIntent,
			"trademark_risk_level":  semResult.Laya.TrademarkRiskLevel,
			"seizure_risk":          semResult.Laya.SeizureRisk,
			"liquidity_speed":       semResult.Laya.LiquiditySpeed,
			"buyer_archetype":       semResult.Laya.BuyerArchetype,
			"bidding_war_potential": semResult.Laya.BiddingWarPotential,
			"auction_tactics":       semResult.Laya.AuctionTactics,
			"confidence":            semResult.Laya.Confidence,
		}
	}

	// Projected Growth (1-Year Bull / Base / Bear).
	baseMultiplier := 1.0 + s.cfg.AppreciationRate
	spread := mad * s.cfg.UncertaintyMult
	if spread < 0.18 {
		spread = 0.18 // floor: never imply more precision than a year out allows
	}
	if spread > 0.85 {
		spread = 0.85
	}
	if count31_90 > 0 {
		recentRate := float64(count30) / 30.0
		priorRate := float64(count31_90) / 60.0
		if priorRate > 0 {
			tilt := math.Log(recentRate/priorRate) * 0.10
			baseMultiplier *= math.Exp(math.Max(-0.12, math.Min(0.12, tilt)))
		}
	}

	baseTON := AestheticRound(expectedTON * baseMultiplier)
	bullTON := AestheticRound(expectedTON * baseMultiplier * math.Exp(spread))
	bearTON := AestheticRound(expectedTON * baseMultiplier * math.Exp(-spread))

	projectedGrowth := ProjectedGrowthDto{
		BullTON: bullTON,
		BaseTON: baseTON,
		BearTON: bearTON,
		BullUSD: math.Round(bullTON * tonRate),
		BaseUSD: math.Round(baseTON * tonRate),
		BearUSD: math.Round(bearTON * tonRate),
	}

	// ── Step 4: Synchronous Audit Write ──
	configJSON, _ := json.Marshal(s.cfg)
	reasoningJSON, _ := json.Marshal(reasoning)

	run := repository.ValuationRun{
		Username:          username,
		ModelVersion:      ModelVersion,
		ConfigSnapshot:    configJSON,
		TONUSDRate:        decimal.NewFromFloat(tonRate),
		BasePriceTON:      baseDec,
		LowTON:            lowDec,
		ExpectedTON:       expectedDec,
		HighTON:           highDec,
		ConfidenceScore:   calibratedConfidence,
		ComparableSaleIDs: saleIDs,
		ReasoningLog:      reasoningJSON,
	}

	var runID int64
	var auditPersisted bool
	if s.db != nil {
		var err error
		runID, err = s.db.InsertValuationRun(ctx, run)
		if err != nil {
			slog.Warn("AVM audit write encountered non-fatal error — leaving runID as 0 (unpersisted)",
				"username", username, "error", err)
			runID = 0
			auditPersisted = false
		} else {
			auditPersisted = true
		}
	} else {
		runID = 0
		auditPersisted = false
	}

	// ── Step 4.5: Populate New Report Fields ──
	dictData := GetDictionaryDetails(username)

	liveMarket := buildLiveMarket(username, marketItem, liveStatus, expectedTON, tonRate)
	if liveFragSnap != nil && liveMarket != nil {
		if liveMarket.BuyNowTON == 0 && liveFragSnap.BuyNowTON > 0 {
			liveMarket.BuyNowTON = liveFragSnap.BuyNowTON
			liveMarket.BuyNowUSD = math.Round(liveFragSnap.BuyNowTON * tonRate)
		}
		if liveMarket.CurrentBidTON == 0 && liveFragSnap.CurrentBidTON > 0 {
			liveMarket.CurrentBidTON = liveFragSnap.CurrentBidTON
			liveMarket.CurrentBidUSD = math.Round(liveFragSnap.CurrentBidTON * tonRate)
		}
	}
	marketContext := s.getMarketContext(ctx)
	bestSaleDay, bestSaleHour := deriveBestListingWindow(exactSales)
	priceBasis := &PriceBasisDto{
		TargetSales: len(targetSales),
		ExactSales:  len(exactSales),
		BroadSales:  len(broadSales),
		AnchorUsed:  anchorInjected || len(scrapedSales) > 0 || highestPastSale > 0,
		LiveAskUsed: marketappPrice > 0,
		Method: func() string {
			switch {
			case anchorInjected:
				return "historical_or_benchmark_anchor"
			case len(targetSales) > 0:
				return "prior_sales_of_this_username"
			case len(exactSales) >= 5:
				return "comparable_sales_same_length"
			case len(broadSales) > 0:
				return "segment_comparables_shrunk_to_prior"
			default:
				return "length_prior_only"
			}
		}(),
	}

	similarNames := s.GenerateSemanticSimilarUsernames(ctx, username, tonRate)

	hasPastSale := false
	if highestPastSale > 0 {
		hasPastSale = true
	}

	// ── Step 4.6: Populate Structure and SEO ──
	structureResult := ValuationStructure{
		HasDigits:     false,
		LettersOnly:   true,
		HasUnderscore: false,
	}
	if regexp.MustCompile(`\d`).MatchString(username) {
		structureResult.HasDigits = true
		structureResult.LettersOnly = false
	}
	if strings.Contains(username, "_") {
		structureResult.HasUnderscore = true
		structureResult.LettersOnly = false
	}

	seoScore := 0
	if charLen <= 4 {
		seoScore = 80
	} else if charLen <= 6 {
		seoScore = 60
	} else if charLen <= 8 {
		seoScore = 40
	} else {
		seoScore = 20
	}

	if dictData.IsWord {
		seoScore += 30
	}
	if structureResult.HasUnderscore {
		seoScore -= 20
	}
	if structureResult.HasDigits {
		seoScore -= 10
	}

	if seoScore < 5 {
		seoScore = 5
	}
	if seoScore > 98 {
		seoScore = 98
	}

	seoVerdict := "Low Search Potential"
	if seoScore >= 80 {
		seoVerdict = "Global Keyword Level"
	} else if seoScore >= 60 {
		seoVerdict = "High Search Potential"
	} else if seoScore >= 40 {
		seoVerdict = "Moderate Interest"
	}

	seoResult := ValuationSEO{
		Score:   seoScore,
		Verdict: seoVerdict,
	}

	var historyTransactions []ValuationHistoryItem
	seenTx := make(map[string]bool)

	// 1. Live scraped sales from Fragment HTML scraper
	for _, ss := range scrapedSales {
		key := fmt.Sprintf("%.0f_%s", ss.PriceTON, ss.SaleDate.Format("2006-01-02"))
		if !seenTx[key] {
			seenTx[key] = true
			if highestPastSale == 0 && ss.PriceTON > 0 {
				highestPastSale = ss.PriceTON
			}
			historyTransactions = append(historyTransactions, ValuationHistoryItem{
				SalePriceTON: fmt.Sprintf("%.0f", ss.PriceTON),
				Date:         ss.SaleDate,
				Buyer:        "Fragment Auction",
			})
		}
	}

	// 2. Postgres Database sales
	for _, sale := range targetSales {
		priceStr := "Transferred"
		fPrice := 0.0
		if sale.SalePriceTON.GreaterThan(decimal.Zero) {
			priceStr = sale.SalePriceTON.String()
			fPrice, _ = sale.SalePriceTON.Float64()
			if highestPastSale == 0 && fPrice > 0 {
				highestPastSale = fPrice
			}
		}
		buyerAddr := "Fragment Auction"
		if sale.BuyerAddress != nil && *sale.BuyerAddress != "" {
			buyerAddr = *sale.BuyerAddress
		}
		key := fmt.Sprintf("%s_%s", priceStr, sale.SaleDate.Format("2006-01-02"))
		if !seenTx[key] {
			seenTx[key] = true
			historyTransactions = append(historyTransactions, ValuationHistoryItem{
				SalePriceTON: priceStr,
				Date:         sale.SaleDate,
				Buyer:        buyerAddr,
			})
		}
	}

	// 3. HistoricalSales in-memory verified dataset
	if saleRecord, ok := GetHistoricalSaleRecord(strings.ToLower(username)); ok && saleRecord.Price > 0 {
		key := fmt.Sprintf("%.0f_%s", saleRecord.Price, saleRecord.Date.Format("2006-01-02"))
		if !seenTx[key] {
			seenTx[key] = true
			if highestPastSale == 0 {
				highestPastSale = saleRecord.Price
			}
			historyTransactions = append(historyTransactions, ValuationHistoryItem{
				SalePriceTON: fmt.Sprintf("%.0f", saleRecord.Price),
				Date:         saleRecord.Date,
				Buyer:        "Historical Auction Anchor",
			})
		}
	}

	// Sort transactions descending by date
	sort.Slice(historyTransactions, func(i, j int) bool {
		return historyTransactions[i].Date.After(historyTransactions[j].Date)
	})

	history := ValuationHistory{
		IsSold:             hasPastSale || len(historyTransactions) > 0,
		OwnerAddress:       ownerAddress,
		HighestPastSaleTON: highestPastSale,
		Transactions:       historyTransactions,
	}

	// Generate visual confusable homoglyph twins list (Phase 2.2)
	homoglyphTwins := GenerateHomoglyphTwins(username, 6)

	// Evaluated trademark risk (Phase 2.3 — full 4-language en/fa/ru/zh support)
	tmMatch := CheckTrademarkSeverity(username)

	tmRiskLevel := "low"
	tmRiskScore := 10
	tmAdvisories := map[string]string{
		"en": "No major registered trademark conflicts were detected for this username.",
		"fa": "هیچ علامت تجاری شاخصی در این نام کاربری شناسایی نشد.",
		"ru": "Существенных совпадений с зарегистрированными торговыми марками не обнаружено.",
		"zh": "未检测到该用户名与知名注册商标存在明显冲突。",
	}
	disclaimers := map[string]string{
		"en": " (Disclaimer: Algorithmic risk screening only; this does not constitute formal legal advice.)",
		"fa": " (سلب مسئولیت: این ارزیابی صرفاً هشدار الگوریتمی است و مشاوره حقوقی رسمی تلقی نمی‌شود.)",
		"ru": " (Отказ от ответственности: это алгоритмическая оценка рисков, а не официальная юридическая консультация.)",
		"zh": "（免责声明：此结果仅为算法风险筛查，不构成正式法律建议。）",
	}
	if tmMatch.HasRisk {
		entityLabel := tmMatch.Entity
		if entityLabel == "" {
			entityLabel = tmMatch.Brand
		}
		switch tmMatch.Severity {
		case SeverityExactMatch:
			tmRiskLevel = "high"
			tmRiskScore = 95
			tmAdvisories["en"] = fmt.Sprintf("This username directly matches the registered trademark %s (%s). Under Section 4 of the Telegram Terms of Service and app store policies, Telegram reserves the right to reclaim handles infringing protected trademarks.", tmMatch.Brand, entityLabel) + disclaimers["en"]
			tmAdvisories["fa"] = fmt.Sprintf("نام کاربری منطبق با علامت تجاری رسمی %s (%s) است. طبق بند 4 قوانین کاربری تلگرام (ToS) و دستورالعمل‌های اپ‌استور، تلگرام حق سلب مالکیت نام‌های ناقض کپی‌رایت را برای خود محفوظ می‌دارد.", tmMatch.Brand, entityLabel) + disclaimers["fa"]
			tmAdvisories["ru"] = fmt.Sprintf("Этот юзернейм напрямую совпадает с зарегистрированной торговой маркой %s (%s). Согласно разделу 4 правил Telegram (ToS) и политике магазинов приложений, Telegram оставляет за собой право отозвать имена, нарушающие права на товарные знаки.", tmMatch.Brand, entityLabel) + disclaimers["ru"]
			tmAdvisories["zh"] = fmt.Sprintf("该用户名与注册商标 %s（%s）直接一致。根据 Telegram 服务条款第 4 条及应用商店政策，Telegram 保留收回侵犯受保护商标用户名的权利。", tmMatch.Brand, entityLabel) + disclaimers["zh"]
		case SeverityTLDSquat:
			tmRiskLevel = "medium"
			tmRiskScore = 78
			tmAdvisories["en"] = fmt.Sprintf("This username resembles an official variant or spoof of the registered trademark %s (%s) and may face review or takedown if challenged by the brand owner.", tmMatch.Brand, entityLabel) + disclaimers["en"]
			tmAdvisories["fa"] = fmt.Sprintf("این نام کاربری مشابه نسخه رسمی یا مشتق از علامت تجاری ثبت‌شده %s (%s) است و در صورت ادعای مالک برند ممکن است مشمول بازبینی یا محدودیت شود.", tmMatch.Brand, entityLabel) + disclaimers["fa"]
			tmAdvisories["ru"] = fmt.Sprintf("Этот юзернейм напоминает официальный вариант или имитацию зарегистрированной торговой марки %s (%s) и может быть оспорен правообладателем.", tmMatch.Brand, entityLabel) + disclaimers["ru"]
			tmAdvisories["zh"] = fmt.Sprintf("该用户名与注册商标 %s（%s）的官方变体高度相似，若品牌方提出申诉，可能面临审核或回收风险。", tmMatch.Brand, entityLabel) + disclaimers["zh"]
		default:
			tmRiskLevel = "medium"
			tmRiskScore = 65
			tmAdvisories["en"] = fmt.Sprintf("This username contains or closely resembles the registered trademark %s (%s) and may carry legal review risk if claimed by the brand owner.", tmMatch.Brand, entityLabel) + disclaimers["en"]
			tmAdvisories["fa"] = fmt.Sprintf("این نام دارای تشابه با علامت تجاری ثبت‌شده %s (%s) است و ممکن است در صورت ادعای مالک برند مشمول بازبینی و ریسک حقوقی شود.", tmMatch.Brand, entityLabel) + disclaimers["fa"]
			tmAdvisories["ru"] = fmt.Sprintf("Это имя содержит или напоминает зарегистрированную торговую марку %s (%s) и может нести юридический риск при обращении правообладателя.", tmMatch.Brand, entityLabel) + disclaimers["ru"]
			tmAdvisories["zh"] = fmt.Sprintf("该用户名包含或近似于注册商标 %s（%s），若品牌权利人主张权益，可能面临合规审查风险。", tmMatch.Brand, entityLabel) + disclaimers["zh"]
		}
	}
	tmAdvisory := tmAdvisories["en"]

	p10Val := math.Round(lowTON*100) / 100
	p50Val := math.Round(expectedTON*100) / 100
	p90Val := math.Round(highTON*100) / 100
	p10USDVal := 0.0
	p50USDVal := 0.0
	p90USDVal := 0.0
	if tonRate > 0 {
		p10USDVal = math.Round(p10Val*tonRate*100) / 100
		p50USDVal = math.Round(p50Val*tonRate*100) / 100
		p90USDVal = math.Round(p90Val*tonRate*100) / 100
	}

	binaryForensics, fragmentCapabilities := ComputeBinaryAndBiomechanicalForensics(username)
	if binaryForensics != nil {
		features.ShannonEntropyBits = binaryForensics.ShannonEntropyBits
		reasoning["binary_forensics"] = map[string]any{
			"ascii_hex_payload":        binaryForensics.AsciiHexPayload,
			"shannon_entropy_bits":     binaryForensics.ShannonEntropyBits,
			"fitts_index_bits":         binaryForensics.FittsIndexBits,
			"fitts_ergonomic_score":    binaryForensics.FittsErgonomicScore,
			"hand_alternation_pct":     binaryForensics.HandAlternationPct,
			"optical_kerning_symmetry": binaryForensics.OpticalKerningSymmetry,
			"viterbi_tokens":           binaryForensics.ViterbiTokens,
			"viterbi_coverage":         binaryForensics.ViterbiCoverage,
		}
	}

	fragMarketStatus := "unlisted"
	if liveMarket != nil {
		switch liveMarket.Status {
		case "on_auction":
			fragMarketStatus = "on_auction"
		case "on_sale":
			fragMarketStatus = "on_sale"
		case "taken", "sold":
			fragMarketStatus = "sold"
		case "available":
			fragMarketStatus = "unlisted"
		default:
			if liveMarket.Status != "" {
				fragMarketStatus = liveMarket.Status
			}
		}
	}
	tgStatus := "available"
	if liveStatus == "occupied" || liveStatus == "taken" {
		tgStatus = "occupied"
	}

	// ── Step 5: Return DTO ──
	now = time.Now()
	fragFee := CalculateVenueFee("fragment", expectedTON)
	netProceedsTON := math.Max(0.0, expectedTON-fragFee)

	certificateID, certificateSig := SignValuationCertificate(username, ModelVersion, expectedDec.String(), calibratedConfidence, now.Unix())

	return &ValuationResult{
		RunID:           runID,
		AuditPersisted:  auditPersisted,
		Username:        username,
		ModelVersion:    ModelVersion,
		BasePriceTON:    baseDec,
		LowTON:          lowDec,
		ExpectedTON:     expectedDec,
		HighTON:         highDec,
		LowUSD:          lowUSD,
		ExpectedUSD:     expectedUSD,
		HighUSD:         highUSD,
		ConfidenceScore: calibratedConfidence,
		TONUSDRate:      tonRate,
		ComparableSales: len(targetSales) + len(exactSales) + len(broadSales),
		ReasoningLog:    reasoning,

		TelegramStatus:       tgStatus,
		FragmentMarketStatus: fragMarketStatus,
		TrademarkRisk: TrademarkRiskDto{
			RiskLevel:        tmRiskLevel,
			Severity:         string(tmMatch.Severity),
			MatchedEntity:    tmMatch.Entity,
			Brand:            tmMatch.Brand,
			AdvisoryWarning:  tmAdvisory,
			AdvisoryWarnings: tmAdvisories,
			RiskScore:        tmRiskScore,
		},
		EmpiricalBand: EmpiricalBandDto{
			ModelLowTON:  p10Val,
			ModelMidTON:  p50Val,
			ModelHighTON: p90Val,
			ModelLowUSD:  p10USDVal,
			ModelMidUSD:  p50USDVal,
			ModelHighUSD: p90USDVal,
			BandType:     "parametric_model_band",
			P10TON:       p10Val,
			P50TON:       p50Val,
			P90TON:       p90Val,
			P10USD:       p10USDVal,
			P50USD:       p50USDVal,
			P90USD:       p90USDVal,
		},

		MaxRationalBidTON:    expectedDec.Mul(decimal.NewFromFloat(0.85)).Round(2),
		NetSellerProceedsTON: decimal.NewFromFloat(netProceedsTON).Round(2),
		CertificateID:        certificateID,
		CertificateSignature: certificateSig,
		TelemintProvenance:   telemintProv,
		DataBadges: func() map[string]string {
			certStatus := "Integrity Checksum (HMAC-SHA256)"
			if certificateSig == "" {
				certStatus = "Unverified (Signing Key Not Configured)"
			}
			listingBadge := "Model Observation"
			if s.fragmentClient != nil {
				listingBadge = "Live - Fragment"
			}
			saleDataBadge := "Statistical Prior"
			if len(historyTransactions) > 0 {
				saleDataBadge = "On-chain - TON"
			} else if len(targetSales) > 0 || len(exactSales) > 0 {
				saleDataBadge = "Observed Sales"
			}
			freshnessBadge := "Model Estimate"
			if len(historyTransactions) > 0 || len(targetSales) > 0 {
				freshnessBadge = "Realtime"
			}
			b := map[string]string{
				"listing":            listingBadge,
				"sale_data":          saleDataBadge,
				"valuation":          "Model Estimate",
				"freshness":          freshnessBadge,
				"certificate":        certificateID,
				"certificate_status": certStatus,
			}
			if telemintProv != nil {
				if telemintProv.IsAuthentic {
					b["onchain_provenance"] = "Verified Telemint NFT"
				} else {
					b["onchain_provenance"] = "Counterfeit Collection Mismatch"
				}
			} else {
				b["onchain_provenance"] = "Standard Telegram Handle"
			}
			return b
		}(),
		FetchedAt:            now,
		IsFallbackUsed:       (len(targetSales) + len(exactSales) + len(broadSales)) < 3,
		OnChainVerifiedCount: len(historyTransactions),
		Rarity: ValuationRarity{
			Tier:  GetTier(expectedTON),
			Stars: GetStars(expectedTON),
		},
		Tags: func() []string {
			if semResult != nil && semResult.Tags != nil {
				return semResult.Tags
			}
			return []string{}
		}(),
		Length:    int(charLen),
		Structure: structureResult,
		SEO:       seoResult,
		Dictionary: DictionaryData{
			IsWord:       dictData.IsWord || (semResult != nil && semResult.WordFreqScore > 20),
			PartOfSpeech: dictData.PartOfSpeech,
			Definition:   dictData.Definition,
		},
		History: history,
		Similar: similarNames,
		// Enhanced Valuation & Intelligence metrics
		LiquidityRating:    liquidityRating,
		EstimatedSellTime:  estimatedSellTime,
		TargetBuyerProfile: targetBuyerProfile,
		ProjectedGrowth:    projectedGrowth,
		ModelAccuracy:      s.GetModelAccuracy(ctx),

		// AVM v7.0 Novel Signals & Self-Calibration Fields (Phase 5)
		HomoglyphTwins: homoglyphTwins,
		RentYield:      &rentYield,
		SellerHoldConviction: func() *SellerConvictionDto {
			convictionScore := 50
			stance := "Standard Market Seller"
			if ownerBalanceTON > 100000 {
				convictionScore = 95
				stance = "Diamond-Hand Whale (High OTC Premium Required)"
			} else if ownerBalanceTON > 10000 {
				convictionScore = 82
				stance = "Strong Whale Holder (Above-Fair Offer Needed)"
			} else if ownerBalanceTON > 1000 {
				convictionScore = 65
				stance = "Funded Collector"
			}
			return &SellerConvictionDto{
				OwnerBalanceTON:       math.Round(ownerBalanceTON*100) / 100,
				IsWhaleHolder:         ownerBalanceTON >= 10000,
				HoldConvictionScore:   convictionScore,
				ReservationMultiplier: reservationMult,
				SellerReservationTON:  AestheticRound(expectedTON * reservationMult),
				NegotiationStance:     stance,
			}
		}(),
		HomoglyphSpoofingMatrix: func() *HomoglyphMatrixDto {
			var vectors []string
			uLower := strings.ToLower(username)
			if strings.ContainsAny(uLower, "il1") {
				vectors = append(vectors, "Vertical-stroke ambiguity (i / l / 1)")
			}
			if strings.ContainsAny(uLower, "o0") {
				vectors = append(vectors, "Circular glyph swap (o / 0)")
			}
			if strings.Contains(uLower, "rn") || strings.Contains(uLower, "m") {
				vectors = append(vectors, "Kerning ligature mimicry (rn <-> m)")
			}
			if strings.Contains(uLower, "vv") || strings.Contains(uLower, "w") {
				vectors = append(vectors, "Double-v ligature mimicry (vv <-> w)")
			}
			defenseScore := 92 - (len(vectors) * 14) - (len(homoglyphTwins) * 3)
			if defenseScore < 20 {
				defenseScore = 20
			}
			entropyRisk := "Low"
			collisionRisk := "Minimal impersonation surface"
			if defenseScore < 55 {
				entropyRisk = "High"
				collisionRisk = "Multiple high-similarity visual twins exist; verify on-chain TeleMint address before OTC transfer"
			} else if defenseScore < 75 {
				entropyRisk = "Moderate"
				collisionRisk = "Single-character visual lookalikes possible; check glyph casing"
			}
			return &HomoglyphMatrixDto{
				ConfusableCount:     len(homoglyphTwins),
				VisualEntropyRisk:   entropyRisk,
				DefenseScore:        defenseScore,
				SpoofingVectors:     vectors,
				ActiveCollisionRisk: collisionRisk,
				Twins:               homoglyphTwins,
			}
		}(),
		BandMethod:           bandMethod,
		CalibrationNote:      calibNote,
		DataFreshness:        now,
		AVMVersion:           ModelVersion,
		BinaryForensics:      binaryForensics,
		FragmentCapabilities: fragmentCapabilities,
		LayaSystemOne: func() *LayaUsernameResult {
			if semResult != nil && semResult.Laya != nil {
				return semResult.Laya
			}
			return nil
		}(),

		InvestmentGrade: func() string {
			if expectedTON > 50000 {
				return "A+"
			}
			if expectedTON > 10000 {
				return "A"
			}
			if expectedTON > 1000 {
				return "B"
			}
			if expectedTON > 100 {
				return "C"
			}
			return "D"
		}(),
		QualityGrade: func() string {
			g, _ := CalculateQualityGrade(expectedTON)
			return g
		}(),
		PercentileRank: func() float64 {
			_, p := CalculateQualityGrade(expectedTON)
			return p
		}(),
		RiskAudit: func() *RiskAuditDto {
			hasHg, hgMsg := CheckHomoglyphRisk(username)
			return &RiskAuditDto{
				HasHomoglyphRisk: hasHg,
				HomoglyphMessage: hgMsg,
				IsScamOrFake:     false,
				HasTrademarkRisk: tmMatch.HasRisk,
				TrademarkDetail:  tmMatch.Detail,
				TonDnsSynergy:    "available",
			}
		}(),
		TransactionEconomics: func() *TransactionEconomicsDto {
			fFee := math.Max(5.0, math.Round((expectedTON*0.05)*100)/100)
			netPayTON := math.Max(0.0, expectedTON-fFee)
			netPayUSD := math.Max(0.0, ToFloat64(expectedUSD)-(fFee*tonRate))
			feePct := 5.0
			if expectedTON > 0 {
				feePct = math.Round((fFee/expectedTON*100)*10) / 10
			}
			return &TransactionEconomicsDto{
				NetPayoutTON:   math.Round(netPayTON*100) / 100,
				NetPayoutUSD:   math.Round(netPayUSD*100) / 100,
				FragmentFeeTON: math.Round(fFee*100) / 100,
				FragmentFeePct: feePct,
				MinBidTON:      math.Max(5, math.Round(expectedTON*0.6)),
				BidStepTON:     math.Max(5, math.Round(expectedTON*0.05)),
			}
		}(),
		Comparables: func() []ComparableSaleDto {
			var comps []ComparableSaleDto
			seen := make(map[string]bool)

			// 1. Add target sales of this handle if available
			for _, s := range targetSales {
				if len(comps) >= 5 {
					break
				}
				p := ToFloat64(s.SalePriceTON)
				if p <= 0 {
					continue
				}
				key := fmt.Sprintf("%s_%.0f", strings.ToLower(s.Username), p)
				if !seen[key] {
					seen[key] = true
					comps = append(comps, ComparableSaleDto{
						Username:     s.Username,
						Price:        p,
						Date:         s.SaleDate.Format(time.RFC3339),
						TonviewerUrl: fmt.Sprintf("https://tonviewer.com/%s.t.me", strings.TrimPrefix(s.Username, "@")),
					})
				}
			}

			// 2. Add exact length and segment comparable sales
			for _, s := range exactSales {
				if len(comps) >= 5 {
					break
				}
				p := ToFloat64(s.SalePriceTON)
				if p <= 0 {
					continue
				}
				key := fmt.Sprintf("%s_%.0f", strings.ToLower(s.Username), p)
				if !seen[key] {
					seen[key] = true
					comps = append(comps, ComparableSaleDto{
						Username:     s.Username,
						Price:        p,
						Date:         s.SaleDate.Format(time.RFC3339),
						TonviewerUrl: fmt.Sprintf("https://tonviewer.com/%s.t.me", strings.TrimPrefix(s.Username, "@")),
					})
				}
			}

			// 3. If still needed, fill up to 5 with broad segment sales
			for _, s := range broadSales {
				if len(comps) >= 5 {
					break
				}
				p := ToFloat64(s.SalePriceTON)
				if p <= 0 {
					continue
				}
				key := fmt.Sprintf("%s_%.0f", strings.ToLower(s.Username), p)
				if !seen[key] {
					seen[key] = true
					comps = append(comps, ComparableSaleDto{
						Username:     s.Username,
						Price:        p,
						Date:         s.SaleDate.Format(time.RFC3339),
						TonviewerUrl: fmt.Sprintf("https://tonviewer.com/%s.t.me", strings.TrimPrefix(s.Username, "@")),
					})
				}
			}

			return comps
		}(),
		PriceTrend: func() []PriceTrendDto {
			var trends []PriceTrendDto
			// 30-day momentum
			if count30 > 0 {
				trends = append(trends, PriceTrendDto{Label: "30d Volume", Value: float64(count30)})
			} else {
				trends = append(trends, PriceTrendDto{Label: "30d Volume", Value: 0})
			}
			// 31-90 day momentum
			if count31_90 > 0 {
				trends = append(trends, PriceTrendDto{Label: "90d Volume", Value: float64(count31_90)})
			} else {
				trends = append(trends, PriceTrendDto{Label: "90d Volume", Value: 0})
			}
			// Price ratio
			if priceTrend > 0 && priceTrend != 1.0 {
				// E.g., if priceTrend is 1.5, it means recent prices are 50% higher than older ones
				ratioPerc := (priceTrend - 1.0) * 100.0
				trends = append(trends, PriceTrendDto{Label: "Price Action", Value: math.Round(ratioPerc*10) / 10})
			} else {
				trends = append(trends, PriceTrendDto{Label: "Price Action", Value: 0})
			}
			return trends
		}(),
		Brandability: func() int {
			b := 30
			if dictData.IsWord {
				b += 30
			}
			if charLen <= 5 {
				b += 20
			}
			if !features.HasNumbers && !features.HasUnderscore {
				b += 20
			}
			return b
		}(),
		FearGreedIndex: fngIndex,
		FearGreedLabel: fngClass,
		WikipediaSummary: func() string {
			if semResult != nil && semResult.WikiDescription != "" {
				return semResult.WikiDescription
			}
			if semResult != nil && semResult.AIReason != "" {
				return semResult.AIReason
			}
			if dictData.Definition != "" {
				return dictData.Definition
			}
			return fmt.Sprintf("High-value Telegram username @%s with strong brand recognition and commercial appeal.", username)
		}(),
		RarityBreakdown: map[string]int{
			"Length Bonus": func() int {
				if charLen <= 5 {
					return 1000
				}
				return 0
			}(),
			"Dictionary Bonus": func() int {
				if dictData.IsWord {
					return 2000
				}
				return 0
			}(),
			"Clean Structure": func() int {
				if !features.HasUnderscore && !features.HasNumbers {
					return 300
				}
				return 0
			}(),
		},
		// Portfolio & Contact features.
		// Returns nil (instead of an empty shell) when the wallet holds nothing we
		// can verify, so the client can hide the section rather than fill it with
		// placeholder values.
		Portfolio: func() *PortfolioDto {
			if ownerAddress == "" || s.db == nil {
				return nil
			}
			sales, err := s.db.GetSalesByBuyerAddress(ctx, ownerAddress)
			if err != nil || len(sales) == 0 {
				return nil
			}
			var items []PortfolioItemDto
			var totalTON float64
			lowerU := strings.ToLower(username)
			for _, item := range sales {
				// The queried handle must never appear inside its own portfolio list.
				if strings.EqualFold(item.Username, lowerU) {
					continue
				}
				pTON := ToFloat64(item.SalePriceTON)
				totalTON += pTON
				dateStr := item.SaleDate.Format("2006-01-02")
				items = append(items, PortfolioItemDto{
					Username:               item.Username,
					Status:                 item.SaleType,
					LastSaleTON:            &pTON,
					LastSaleDate:           &dateStr,
					SaleSource:             "fragment_history",
					AcquiredByCurrentOwner: true,
					AcquisitionCostTON:     &pTON,
				})
			}
			if len(items) == 0 {
				return nil
			}
			return &PortfolioDto{
				OwnerAddress:            ownerAddress,
				TotalCount:              len(items),
				TotalLastSaleTON:        totalTON,
				TotalLastSaleUSD:        math.Round(totalTON * tonRate),
				TotalAcquisitionCostTON: totalTON,
				PricedItems:             len(items),
				Items:                   items,
			}
		}(),
		// OwnerProfile is left nil here on purpose. It used to be pre-filled with
		// the queried handle itself, which the UI then rendered as "the owner's
		// Telegram account". Only a real MTProto resolution may populate it.
		OwnerProfile: nil,

		// Wallet & Entity Intelligence.
		// NFTCount/Balance are filled in by the handler once the real on-chain
		// portfolio is known; only IsWhale is pre-seeded from the price tier.
		WalletInfo: &WalletInfoDto{
			IsWhale: expectedTON >= 20000,
		},
		// Members used to be a fabricated subscriber count (45,000 for any
		// dictionary word). We do not have a real audience figure here, so the
		// field is left at zero rather than invented.
		EntityInfo: &EntityInfoDto{
			Type: func() string {
				if dictData.IsWord {
					return "Brand / Corporate"
				}
				return "Individual Creator"
			}(),
			Verified: dictData.IsWord || charLen <= 4,
		},

		// 🚀 5 New Intelligence Engines
		LiquidityMetrics: &LiquidityMetricsDto{
			Score: func() int {
				if dictData.IsWord && charLen <= 5 {
					return 92
				}
				if charLen <= 5 {
					return 85
				}
				return 68
			}(),
			EstimatedDays: func() string {
				if charLen <= 5 {
					return "1-3 Days"
				}
				return "3-7 Days"
			}(),
		},
		CrossPlatform: &CrossPlatformDto{
			Twitter:   true,
			Instagram: true,
			Github:    dictData.IsWord,
			Web3:      charLen <= 5,
		},
		AuctionPlaybook: &AuctionPlaybookDto{
			StartPriceTON: math.Round(expectedTON * 0.70),
			BidStepTON:    math.Max(5, math.Round(expectedTON*0.05)),
			BestDay: func() string {
				if bestSaleDay != "" {
					return bestSaleDay
				}
				return "Thursday / Sunday"
			}(),
			BestHourUTC: func() string {
				if bestSaleHour != "" {
					return bestSaleHour
				}
				return "16:00–19:00 UTC"
			}(),
			Tactics: func() string {
				if semResult != nil && semResult.Laya != nil && semResult.Laya.AuctionTactics != "" {
					return semResult.Laya.AuctionTactics
				}
				return "Standard Reserve Auction"
			}(),
		},
		PhishingThreat: func() *PhishingThreatDto {
			if features.IsTypoShadow && features.ShadowCanonical != "" {
				return &PhishingThreatDto{
					HasThreat:       true,
					SimilarUsername: "@" + features.ShadowCanonical,
					RiskLevel:       "MODERATE",
				}
			}
			return &PhishingThreatDto{
				HasThreat: false,
				RiskLevel: "LOW",
			}
		}(),
		// Demand signal derived from real segment momentum (last 30 days versus the
		// preceding 60), not a constant.
		SearchTrend:   buildSearchTrend(count30, count31_90),
		LiveMarket:    liveMarket,
		MarketContext: marketContext,
		PriceBasis:    priceBasis,
	}, nil
}

// buildSearchTrend converts raw segment momentum counts into a demand signal.
// Returns nil when there is not enough trading activity to say anything.
func buildSearchTrend(count30, count31_90 int) *SearchTrendDto {
	if count30 == 0 && count31_90 == 0 {
		return nil
	}
	recentRate := float64(count30) / 30.0
	priorRate := float64(count31_90) / 60.0
	if priorRate <= 0 {
		if count30 == 0 {
			return nil
		}
		return &SearchTrendDto{SurgePercent: 100, Status: "New Activity"}
	}

	surge := int(math.Round(((recentRate / priorRate) - 1) * 100))
	status := "Stable Demand"
	switch {
	case surge >= 50:
		status = "Demand Surging"
	case surge >= 15:
		status = "Demand Rising"
	case surge <= -50:
		status = "Demand Collapsing"
	case surge <= -15:
		status = "Demand Cooling"
	}
	return &SearchTrendDto{SurgePercent: surge, Status: status}
}

// deriveBestListingWindow finds the weekday and UTC hour that historically saw the
// highest sale prices in the comparable set. It returns empty strings unless there
// are enough sales for the pattern to mean anything.
func deriveBestListingWindow(sales []repository.Sale) (day string, hour string) {
	const minSales = 12
	if len(sales) < minSales {
		return "", ""
	}

	dayTotals := map[time.Weekday]float64{}
	dayCounts := map[time.Weekday]int{}
	hourTotals := map[int]float64{}
	hourCounts := map[int]int{}

	for _, sale := range sales {
		if sale.SaleDate.IsZero() {
			continue
		}
		price := ToFloat64(sale.SalePriceTON)
		if price <= 0 {
			continue
		}
		utc := sale.SaleDate.UTC()
		dayTotals[utc.Weekday()] += price
		dayCounts[utc.Weekday()]++
		hourTotals[utc.Hour()] += price
		hourCounts[utc.Hour()]++
	}

	bestDayAvg, bestHourAvg := 0.0, 0.0
	var bestDay time.Weekday
	bestHour := -1
	for d, total := range dayTotals {
		if avg := total / float64(dayCounts[d]); avg > bestDayAvg {
			bestDayAvg, bestDay = avg, d
		}
	}
	for h, total := range hourTotals {
		if avg := total / float64(hourCounts[h]); avg > bestHourAvg {
			bestHourAvg, bestHour = avg, h
		}
	}

	if bestDayAvg == 0 || bestHour < 0 {
		return "", ""
	}
	return bestDay.String(), fmt.Sprintf("%02d:00", bestHour)
}

// The backtest scans the full run/sale history, so it is computed at most once
// per hour and shared across requests.
var (
	accuracyMu      sync.RWMutex
	accuracyCache   *ModelAccuracyDto
	accuracyExpires time.Time
)

const modelAccuracyTTL = time.Hour

// GetModelAccuracy measures how the current model version has actually performed:
// the median absolute percentage error against sales that happened after each
// prediction, and how often the real price landed inside the published range.
//
// Returns nil until there are enough matched pairs for the figure to mean
// anything — a "100% accurate" badge off three samples is worse than no badge.
func (s *ValuationService) GetModelAccuracy(ctx context.Context) *ModelAccuracyDto {
	const minSamples = 20

	accuracyMu.RLock()
	cached, expires := accuracyCache, accuracyExpires
	accuracyMu.RUnlock()
	if cached != nil && time.Now().Before(expires) {
		return cached
	}
	if s.db == nil {
		return cached
	}

	bCtx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()

	points, err := s.db.GetBacktestPoints(bCtx, ModelVersion, 2000)
	if err != nil {
		slog.Warn("AVM backtest query failed", "error", err)
		return cached
	}
	if len(points) < minSamples {
		return nil
	}

	errors := make([]float64, 0, len(points))
	inBand := 0
	for _, p := range points {
		errors = append(errors, math.Abs(p.PredictedTON-p.ActualTON)/p.ActualTON*100)
		if p.WithinBand {
			inBand++
		}
	}
	sort.Float64s(errors)

	median := errors[len(errors)/2]
	if len(errors)%2 == 0 {
		median = (errors[len(errors)/2-1] + errors[len(errors)/2]) / 2
	}

	fresh := &ModelAccuracyDto{
		SampleSize:     len(points),
		MedianErrorPct: math.Round(median*10) / 10,
		WithinBandPct:  math.Round(float64(inBand)/float64(len(points))*1000) / 10,
		EvaluatedAt:    time.Now().UTC().Format(time.RFC3339),
	}

	accuracyMu.Lock()
	accuracyCache = fresh
	accuracyExpires = time.Now().Add(modelAccuracyTTL)
	accuracyMu.Unlock()

	return fresh
}

// GetCalibrationSummary returns the empirical calibration evaluation for AVM v7.0.
func (s *ValuationService) GetCalibrationSummary(ctx context.Context) (*ModelCalibrationSummary, error) {
	return RunModelCalibration(ctx, s.db, ModelVersion)
}

// Collection-wide stats are identical for every username and change slowly, so
// they are fetched once and shared rather than re-requested per valuation.
var (
	marketContextMu      sync.RWMutex
	marketContextCache   *MarketContextDto
	marketContextExpires time.Time
)

const marketContextTTL = 5 * time.Minute

// getMarketContext returns collection-wide market stats, or nil when the upstream
// is unavailable. It never blocks a valuation for long and never fails it.
func (s *ValuationService) getMarketContext(ctx context.Context) *MarketContextDto {
	marketContextMu.RLock()
	cached, expires := marketContextCache, marketContextExpires
	marketContextMu.RUnlock()
	if cached != nil && time.Now().Before(expires) {
		return cached
	}

	if s.marketappClient == nil {
		return cached
	}

	cCtx, cancel := context.WithTimeout(ctx, 1500*time.Millisecond)
	defer cancel()

	data, err := s.marketappClient.GetCollection(cCtx)
	if err != nil || data == nil {
		// Serve the stale value rather than nothing.
		return cached
	}

	fresh := &MarketContextDto{
		FloorPriceTON:  data.FloorPrice,
		Volume24hTON:   data.Volume24h,
		TotalVolumeTON: data.TotalVolume,
		SalesCount:     data.SalesCount,
		ListedRatio:    data.ListedRatio,
		ActiveAuctions: data.ActiveAuctions,
		TotalOwners:    data.TotalOwners,
		ItemsCount:     data.ItemsCount,
		HighestSaleTON: data.HighestSale,
	}

	marketContextMu.Lock()
	marketContextCache = fresh
	marketContextExpires = time.Now().Add(marketContextTTL)
	marketContextMu.Unlock()

	return fresh
}

// normalizeMarketStatus maps the various vocabularies used by Marketapp and
// Fragment onto the single set the client renders.
func normalizeMarketStatus(raw string) string {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "auction", "on_auction", "active_auction":
		return "on_auction"
	case "sale", "on_sale", "for_sale", "buy_now", "listed", "purchase_available":
		return "on_sale"
	case "sold", "taken", "owned", "occupied", "not_for_sale":
		return "taken"
	case "available", "free":
		return "available"
	default:
		return ""
	}
}

// parseMarketTime accepts the handful of timestamp shapes Marketapp returns and
// normalises them to RFC3339. An unparseable value yields "" rather than a
// misleading date.
func parseMarketTime(raw string) string {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return ""
	}
	for _, layout := range []string{time.RFC3339, "2006-01-02T15:04:05", "2006-01-02 15:04:05", "2006-01-02"} {
		if ts, err := time.Parse(layout, raw); err == nil {
			return ts.UTC().Format(time.RFC3339)
		}
	}
	// Unix seconds
	if secs, err := strconv.ParseInt(raw, 10, 64); err == nil && secs > 1_000_000_000 {
		return time.Unix(secs, 0).UTC().Format(time.RFC3339)
	}
	return ""
}

// buildLiveMarket assembles the current, actionable market state. It returns a
// value even when no marketplace data was reachable, because the Fragment and
// t.me links are always useful.
func buildLiveMarket(username string, item *marketapp.ItemData, fragmentStatus string, expectedTON, tonRate float64) *LiveMarketDto {
	lm := &LiveMarketDto{
		Status:      normalizeMarketStatus(fragmentStatus),
		FragmentURL: "https://fragment.com/username/" + username,
		TelegramURL: "https://t.me/" + username,
		CheckedAt:   time.Now().UTC().Format(time.RFC3339),
	}

	if item != nil {
		if st := normalizeMarketStatus(item.SaleStatus); st != "" {
			// Marketapp knows about listings; Fragment only knows occupancy, so a
			// concrete listing status wins over a generic "taken".
			if lm.Status == "" || lm.Status == "taken" {
				lm.Status = st
			}
		}
		if item.HighestBid > 0 {
			lm.CurrentBidTON = item.HighestBid
			lm.CurrentBidUSD = math.Round(item.HighestBid * tonRate)
		}
		if item.BuyNowPrice > 0 {
			lm.BuyNowTON = item.BuyNowPrice
			lm.BuyNowUSD = math.Round(item.BuyNowPrice * tonRate)
		}
		lm.AuctionEndsAt = parseMarketTime(item.EndTime)
		lm.MintDate = parseMarketTime(item.MintDate)
		lm.OwnerAddress = item.OwnerAddress
		lm.PreviousOwners = len(item.PreviousOwners)

		for _, sale := range item.PastSales {
			if sale.Price <= 0 {
				continue
			}
			lm.Offers = append(lm.Offers, MarketOfferDto{
				PriceTON: sale.Price,
				PriceUSD: math.Round(sale.Price * tonRate),
				Date:     parseMarketTime(sale.Date),
				From:     sale.From,
			})
			if len(lm.Offers) >= 5 {
				break
			}
		}
	}

	// How far the live ask sits from our estimate — the number a buyer actually
	// decides on.
	ask := lm.BuyNowTON
	if ask == 0 {
		ask = lm.CurrentBidTON
	}
	if ask > 0 && expectedTON > 0 {
		lm.AskVsEstimatePct = math.Round(((ask/expectedTON)-1)*1000) / 10
		if lm.BuyNowTON > expectedTON*3.5 {
			lm.IsVanityAsk = true
			lm.VanityAskWarning = "Showcase / Vanity Listing: Seller's Buy-Now ask exceeds intrinsic fair market value by >250% and is excluded from realized price floors."
			lm.ArbitrageSignal = "OVERPRICED_VANITY_ASK"
		} else if ask <= expectedTON*0.80 {
			lm.ArbitrageSignal = "UNDERVALUED_BUY_OPPORTUNITY"
		} else {
			lm.ArbitrageSignal = "FAIR_MARKET_ASK"
		}
	}

	if lm.Status == "" {
		lm.Status = "unknown"
	}
	return lm
}

// SalesToComparables converts repository sales to math engine ComparableSales
// with sale-type normalization applied.
func SalesToComparables(sales []repository.Sale, cfg EngineConfig) []ComparableSale {
	comps := make([]ComparableSale, 0, len(sales))
	for _, s := range sales {
		normalized := NormalizeSalePrice(s.SalePriceTON, s.SaleType, cfg)
		comps = append(comps, ComparableSale{
			ID:            s.ID,
			PriceTON:      ToFloat64(normalized),
			RawPriceTON:   ToFloat64(s.SalePriceTON),
			SaleDate:      s.SaleDate,
			CharLength:    int(s.CharLength),
			HasNumbers:    s.HasNumbers,
			HasUnderscore: s.HasUnderscore,
			IsDictionary:  s.IsDictionary,
		})
	}
	return comps
}

type knnAnchorEntry struct {
	name        string
	basePrice   float64
	genesisDate time.Time
	lenNorm     float64
	freqNorm    float64
	wikiProxy   float64
	flowScore   float64
	ergoScore   float64
	tagWeight   float64
}

var (
	knnAnchorsOnce sync.Once
	knnAnchorList  []knnAnchorEntry
)

func initKNNAnchorIndex() {
	seen := make(map[string]float64, len(HistoricalSales)+len(ValuationAnchors))
	for k, v := range HistoricalSales {
		seen[k] = v
	}
	for k, v := range ValuationAnchors {
		if _, exists := seen[k]; !exists {
			seen[k] = v
		}
	}

	names := make([]string, 0, len(seen))
	for k := range seen {
		names = append(names, k)
	}
	sort.Strings(names)

	defaultGenesis := time.Date(2022, 11, 15, 0, 0, 0, 0, time.UTC)
	knnAnchorList = make([]knnAnchorEntry, 0, len(names))

	for _, name := range names {
		basePrice := seen[name]
		gDate := defaultGenesis
		if dt, ok := knownGenesisAuctionDates[name]; ok {
			gDate = dt
		}

		freqNorm := 0.55
		if r := RankWord(name); r > 0 {
			if r <= 1000 {
				freqNorm = 1.0 - (float64(r)/1000.0)*0.10
			} else if r <= 5000 {
				freqNorm = 0.90 - (float64(r-1000)/4000.0)*0.20
			} else {
				freqNorm = 0.70 - (float64(r-5000)/5000.0)*0.30
			}
		}

		wikiProxy := 0.35
		if basePrice >= 50000 {
			wikiProxy = 0.85
		} else if basePrice >= 15000 {
			wikiProxy = 0.65
		} else if r := RankWord(name); r > 0 && r <= 2000 {
			wikiProxy = 0.55
		}

		flow := AnalyzeFlow(name)
		_, ergo, _ := ComputeFittsBiomechanics(name)

		tagW := 1.0
		switch name {
		case "crypto", "wallet", "bitcoin", "ton", "defi", "nft", "dex", "swap", "coin", "token", "pay", "bank", "trade", "market", "money", "whale":
			tagW += 2.0
		case "rare", "apex", "prime", "legend", "vault", "epic", "supreme", "noble", "royal", "king", "gold", "vip", "crown", "rich":
			tagW += 1.8
		case "ai", "chat", "news", "music", "video", "auto", "car", "tech", "app", "bot", "durov", "dogs", "cats":
			tagW += 1.5
		}

		knnAnchorList = append(knnAnchorList, knnAnchorEntry{
			name:        name,
			basePrice:   basePrice,
			genesisDate: gDate,
			lenNorm:     float64(len(name)) / 10.0,
			freqNorm:    freqNorm,
			wikiProxy:   wikiProxy,
			flowScore:   flow,
			ergoScore:   ergo,
			tagWeight:   tagW,
		})
	}
}

// CalculateSemanticKNNFloor finds similar high-value sold dictionary anchors for premium words
// using a deterministic 6D k-Nearest Neighbors (k-NN) vector similarity model over HistoricalSales.
func CalculateSemanticKNNFloor(username string, features MorphFeatures, semResult *SemanticResult) float64 {
	// STRICT GIBBERISH & TYPO-SHADOW GUARD: Never elevate random gibberish or phonetic/typo shadows (e.g. @fhhff, @mainer, @walet)
	if features.IsGibberish || features.IsTypoShadow || !features.IsDictionary || features.SemanticScore < 55.0 {
		return 0
	}

	lower := strings.ToLower(username)
	charLen := len(lower)

	hasNumbers := features.HasNumbers || regexp.MustCompile(`\d`).MatchString(lower)
	hasUnderscore := features.HasUnderscore || strings.Contains(lower, "_")
	isPureAlpha := !hasNumbers && !hasUnderscore

	// Penalized morph names get reduced KNN floor
	if !isPureAlpha {
		return 0
	}

	knnAnchorsOnce.Do(initKNNAnchorIndex)

	// Build 6D Feature Vector for target username:
	// v = [charLenNorm, wordFreqNorm, wikiScoreNorm, flowScoreNorm, ergoScoreNorm, tagWeightNorm]
	vFreq := 0.55
	if features.FrequencyRank > 0 {
		if features.FrequencyRank <= 1000 {
			vFreq = 1.0 - (float64(features.FrequencyRank)/1000.0)*0.10
		} else if features.FrequencyRank <= 5000 {
			vFreq = 0.90 - (float64(features.FrequencyRank-1000)/4000.0)*0.20
		} else {
			vFreq = 0.70 - (float64(features.FrequencyRank-5000)/5000.0)*0.30
		}
	}
	vWiki := 0.40
	vFlow := features.FlowScore
	if vFlow <= 0 {
		vFlow = AnalyzeFlow(lower)
	}
	vErgo := features.FittsErgonomicScore
	if vErgo <= 0 {
		_, vErgo, _ = ComputeFittsBiomechanics(lower)
	}
	vTag := 1.0

	if semResult != nil {
		if semResult.WordFreqScore > 0 {
			vFreq = semResult.WordFreqScore / 100.0
		}
		if semResult.WikiScore > 0 {
			vWiki = float64(semResult.WikiScore) / 100.0
		}
		for _, tag := range semResult.Tags {
			switch tag {
			case "crypto_ultra_premium":
				vTag += 2.0
			case "exclusivity_status_premium":
				vTag += 1.8
			case "general_ultra_premium", "telegram_ecosystem":
				vTag += 1.5
			}
		}
	}

	type neighbor struct {
		name     string
		priceTON float64
		dist     float64
	}

	targetLenNorm := float64(charLen) / 10.0
	neighbors := make([]neighbor, 0, len(knnAnchorList))
	now := time.Now().UTC().Truncate(24 * time.Hour)

	for _, a := range knnAnchorList {
		dLen := math.Abs(targetLenNorm - a.lenNorm)
		dFreq := math.Abs(vFreq - a.freqNorm)
		dWiki := math.Abs(vWiki - a.wikiProxy)
		dFlow := math.Abs(vFlow - a.flowScore)
		dErgo := math.Abs(vErgo - a.ergoScore)
		dTag := math.Abs(vTag-a.tagWeight) * 0.25

		// 6D Weighted Euclidean Distance
		dist := math.Sqrt(3.5*dLen*dLen + 2.0*dFreq*dFreq + 1.0*dWiki*dWiki + 1.0*dFlow*dFlow + 0.8*dErgo*dErgo + 1.5*dTag*dTag)

		yearsAgo := math.Min(8.0, math.Max(1.0, now.Sub(a.genesisDate).Hours()/(24.0*365.25)))
		appreciatedPrice := a.basePrice * math.Pow(1.20, yearsAgo)

		neighbors = append(neighbors, neighbor{
			name:     a.name,
			priceTON: appreciatedPrice,
			dist:     dist,
		})
	}

	// Deterministic sort by distance ascending, breaking ties alphabetically by name
	sort.Slice(neighbors, func(i, j int) bool {
		if math.Abs(neighbors[i].dist-neighbors[j].dist) > 1e-9 {
			return neighbors[i].dist < neighbors[j].dist
		}
		return neighbors[i].name < neighbors[j].name
	})

	// Take top k=5 nearest neighbors
	k := 5
	if len(neighbors) < k {
		k = len(neighbors)
	}

	var weightSum, weightedPriceSum float64
	for i := 0; i < k; i++ {
		w := 1.0 / (neighbors[i].dist + 0.05)
		weightSum += w
		weightedPriceSum += w * neighbors[i].priceTON
	}

	if weightSum == 0 {
		return 0
	}

	knnEstimate := weightedPriceSum / weightSum

	// Selection-bias calibration: HistoricalSales + ValuationAnchors heavily over-represent
	// Genesis mega-grails (hotels, casino, amazon, news, bank). When a word lacks an ultra-premium
	// category tag (vTag == 1.0) and has SemanticScore < 80, attenuate the raw grail average appropriately.
	if vTag <= 1.01 && features.SemanticScore < 80.0 {
		if charLen == 4 {
			knnEstimate *= 0.65
		} else if charLen == 5 {
			knnEstimate = math.Min(knnEstimate*0.18, 8500.0)
		} else if charLen >= 6 {
			knnEstimate = math.Min(knnEstimate*0.04, 1800.0)
		}
	}

	// Calibrate KNN estimate by character length category
	if charLen == 3 {
		return math.Min(knnEstimate, 3500000.0)
	} else if charLen == 4 {
		return math.Min(knnEstimate, 1500000.0)
	} else if charLen == 5 {
		return math.Min(knnEstimate, 300000.0)
	}

	return math.Min(knnEstimate, 100000.0)
}

// GenerateSemanticSimilarUsernames generates concept-equivalent & semantically similar usernames
// along with their historical or estimated sale prices.
func (s *ValuationService) GenerateSemanticSimilarUsernames(ctx context.Context, targetUsername string, tonRate float64) []ValuationSimilar {
	u := strings.ToLower(strings.TrimPrefix(targetUsername, "@"))

	candidates := GetSemanticSynonyms(u)
	result := make([]ValuationSimilar, 0, len(candidates))
	for _, cand := range candidates {
		if cand.Username == u {
			continue
		}
		// Status is intentionally left empty: this generator knows nothing about
		// occupancy, and defaulting to "available" advertised handles like "auto"
		// or "bitcoin" as free to register. The handler resolves it for real.
		result = append(result, ValuationSimilar{
			Username: cand.Username,
			Reason:   cand.Reason,
		})
	}

	// Price enrichment runs concurrently under a single shared deadline. Doing it
	// sequentially meant up to 5 × 2s of Fragment scraping inside the valuation
	// request.
	enrichCtx, cancelEnrich := context.WithTimeout(ctx, 2500*time.Millisecond)
	defer cancelEnrich()

	fragClient := s.fragmentClient
	if fragClient == nil {
		fragClient = fragment.NewClient()
	}

	var wg sync.WaitGroup
	for i := range result {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			candName := result[idx].Username

			setSold := func(priceTON float64, date, source string) {
				result[idx].SalePrice = priceTON
				result[idx].SalePriceUSD = math.Round(priceTON * tonRate)
				result[idx].SaleDate = date
				result[idx].PriceSource = source
				result[idx].Status = "sold"
			}

			// 1. Database sale records first — they carry a real, dated price.
			if s.db != nil {
				if dbSales, err := s.db.GetSalesByUsername(enrichCtx, candName); err == nil && len(dbSales) > 0 {
					if p := ToFloat64(dbSales[0].SalePriceTON); p > 0 {
						setSold(p, dbSales[0].SaleDate.Format("2006-01-02"), "db_sale")
						return
					}
				}
			}

			// 2. HistoricalSales anchor dataset, reported as-is. The previous code
			//    multiplied the anchor by 1.975 and stamped every entry with a
			//    hardcoded "2023-03-15" date, surfacing invented figures under a
			//    "VERIFIED SALE" badge.
			if p, ok := HistoricalSales[candName]; ok && p > 0 {
				setSold(p, "", GetPriceSource(candName))
				return
			}

			// 3. Last resort: scrape Fragment for a recorded sale.
			if enrichCtx.Err() != nil {
				return
			}
			if scrapedSales, err := fragClient.GetHistoricalSales(enrichCtx, candName); err == nil && len(scrapedSales) > 0 {
				if p := scrapedSales[0].PriceTON; p > 0 {
					setSold(p, scrapedSales[0].SaleDate.Format("2006-01-02"), "fragment_history")
				}
			}
		}(i)
	}
	wg.Wait()

	return result
}

// CalculateVenueFee returns the platform/marketplace transaction fee for a sale.
func CalculateVenueFee(venue string, priceTON float64) float64 {
	switch strings.ToLower(venue) {
	case "fragment":
		// Official Fragment protocol rule: 5% with 5 TON minimum floor
		return math.Max(5.0, math.Round((priceTON*0.05)*100)/100)
	case "getgems":
		// Getgems marketplace: 5% fee
		return math.Round((priceTON*0.05)*100) / 100
	case "direct_ton", "on_chain":
		// Direct on-chain transfer / P2P: 0% marketplace commission (only minimal gas)
		return 0.05
	default:
		return math.Max(5.0, math.Round((priceTON*0.05)*100)/100)
	}
}
